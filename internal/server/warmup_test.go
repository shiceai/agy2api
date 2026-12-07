package server

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/shiceai/agy2api/internal/pool"
	"github.com/shiceai/agy2api/internal/store"
)

// useDefaultWarmup 换回内置的养号默认参数（测试服务默认放宽了，见 newTestServiceWith）。
func useDefaultWarmup(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.SetSetting(context.Background(), warmupSetting.key, pool.DefaultWarmupParams.JSON()); err != nil {
		t.Fatal(err)
	}
}

// accountWarmup 返回账号列表里第一个账号的 ID 和养号情况。
func accountWarmup(t *testing.T, srv *httptest.Server) (int64, *warmupStateView) {
	t.Helper()
	var list struct {
		Accounts []accountView `json:"accounts"`
	}
	decode(t, doReq(t, srv, http.MethodGet, "/api/admin/accounts", nil, ""), &list)
	return list.Accounts[0].ID, list.Accounts[0].Warmup
}

// 新导入的账号自动开始养号：并发压到 1、间隔 30 秒，目标跟随账号的并发上限（Pro 档默认值）；/live 也带上。
// 重复导入同一个账号不重置进度。
func TestImportStartsWarmup(t *testing.T) {
	svc, st := newTestService(t)
	useDefaultWarmup(t, st)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()
	importAndKey(t, srv)

	id, w := accountWarmup(t, srv)
	if w == nil || w.Status != pool.WarmupWarming || w.Progress > 0.01 || w.Limit != 1 || w.IntervalMs < 29_900 ||
		w.TargetLimit != pool.DefaultConcurrency.Pro || w.TargetIntervalMs != 1000 || w.Params != pool.DefaultWarmupParams {
		t.Fatalf("新导入的账号应在养号初期：%+v", w)
	}
	var live struct {
		Warmup map[string]warmupStateView `json:"warmup"`
	}
	decode(t, doReq(t, srv, http.MethodGet, "/api/admin/live", nil, ""), &live)
	if lw, ok := live.Warmup[strconv.FormatInt(id, 10)]; !ok || lw.Limit != 1 {
		t.Fatalf("/live 应带上养号情况：%+v", live.Warmup)
	}

	// 把起点挪到一天前，再导入一次：起点不变。
	started := time.Now().Add(-24 * time.Hour).UnixMilli()
	if err := st.SetAccountWarmups(context.Background(), store.AccountWarmup{ID: id, Status: pool.WarmupWarming,
		StartedAt: started, Config: pool.DefaultWarmupParams.JSON()}); err != nil {
		t.Fatal(err)
	}
	if resp := doReq(t, srv, http.MethodPost, "/api/admin/accounts/import", nil, `{"refresh_token":"mock-refresh-token"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("重复导入应成功：%d", resp.StatusCode)
	}
	if _, w := accountWarmup(t, srv); w == nil || w.StartedAt != started {
		t.Fatalf("重复导入不应重置养号起点：%+v", w)
	}
}

// 养号操作：提前完成、取消、恢复（沿用原起点）、带参数重新开始；不合法的操作和参数返回 400；批量操作也能用。
func TestAccountWarmupActions(t *testing.T) {
	svc, st := newTestService(t)
	useDefaultWarmup(t, st)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()
	importAndKey(t, srv)
	id, first := accountWarmup(t, srv)
	path := fmt.Sprintf("/api/admin/accounts/%d/warmup", id)

	act := func(body string) *warmupStateView {
		t.Helper()
		var out struct {
			Account accountView `json:"account"`
		}
		decode(t, doReq(t, srv, http.MethodPost, path, nil, body), &out)
		return out.Account.Warmup
	}
	if w := act(`{"action":"complete"}`); w.Status != pool.WarmupCompleted || w.Limit != w.TargetLimit || w.IntervalMs != 1000 {
		t.Fatalf("提前完成应直接用目标值：%+v", w)
	}
	if w := act(`{"action":"cancel"}`); w.Status != pool.WarmupCancelled {
		t.Fatalf("应已取消：%+v", w)
	}
	if w := act(`{"action":"resume"}`); w.Status != pool.WarmupWarming || w.StartedAt != first.StartedAt {
		t.Fatalf("恢复应回到养号中、沿用原来的起点：%+v", w)
	}
	params := `{"observation_days":7,"initial_concurrency":2,"target_concurrency":4,"initial_interval_ms":10000,"target_interval_ms":500}`
	if w := act(`{"action":"start","params":` + params + `}`); w.Status != pool.WarmupWarming || w.Limit != 2 || w.TargetLimit != 4 ||
		w.Params.ObservationDays != 7 || w.StartedAt < first.StartedAt {
		t.Fatalf("重新开始应从现在起、用这次给的参数：%+v", w)
	}
	for _, bad := range []string{`{"action":"pause"}`, `{"action":"start","params":{"observation_days":0,"initial_concurrency":1}}`} {
		if resp := doReq(t, srv, http.MethodPost, path, nil, bad); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s 应返回 400，实际 %d", bad, resp.StatusCode)
		}
	}

	var res struct {
		Affected int64 `json:"affected"`
	}
	decode(t, doReq(t, srv, http.MethodPost, "/api/admin/accounts/batch", nil, fmt.Sprintf(`{"action":"warmup_cancel","ids":[%d]}`, id)), &res)
	if _, w := accountWarmup(t, srv); res.Affected != 1 || w.Status != pool.WarmupCancelled {
		t.Fatalf("批量取消应生效：affected %d %+v", res.Affected, w)
	}
	decode(t, doReq(t, srv, http.MethodPost, "/api/admin/accounts/batch", nil, fmt.Sprintf(`{"action":"warmup_complete","ids":[%d]}`, id)), &res)
	if res.Affected != 0 {
		t.Fatalf("已取消的账号不能提前完成：affected %d", res.Affected)
	}
}

// 默认参数：读写、校验；改了之后新开始养号的账号用新参数。
func TestWarmupDefaults(t *testing.T) {
	svc, st := newTestService(t)
	useDefaultWarmup(t, st)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()

	var got struct {
		Settings pool.WarmupParams `json:"settings"`
		Defaults pool.WarmupParams `json:"defaults"`
		BanAge   banAgeView        `json:"ban_age"`
	}
	decode(t, doReq(t, srv, http.MethodGet, "/api/admin/settings/warmup", nil, ""), &got)
	if got.Settings != pool.DefaultWarmupParams || got.Defaults != pool.DefaultWarmupParams || len(got.BanAge.Buckets) != len(banAgeBuckets) {
		t.Fatalf("未配置时应为默认值：%+v", got)
	}
	if resp := doReq(t, srv, http.MethodPut, "/api/admin/settings/warmup", nil, `{"target_interval_ms":60000}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("目标间隔大于初始间隔应返回 400，实际 %d", resp.StatusCode)
	}
	decode(t, doReq(t, srv, http.MethodPut, "/api/admin/settings/warmup", nil, `{"observation_days":5,"initial_interval_ms":20000}`), &got)
	want := pool.DefaultWarmupParams
	want.ObservationDays, want.InitialIntervalMs = 5, 20000
	if got.Settings != want {
		t.Fatalf("应只改给出的字段：%+v", got.Settings)
	}
	importAndKey(t, srv)
	if _, w := accountWarmup(t, srv); w.Params != want {
		t.Fatalf("新导入的账号应用新的默认参数：%+v", w.Params)
	}
}

// 封号时长分桶：按养过号、没养过号分开数，算中位存活；找不到被封时间的单独计数。
func TestBanAges(t *testing.T) {
	h := time.Hour.Milliseconds()
	v := banAges([]store.BanSample{
		{CreatedAt: 1, BannedAt: 1 + 2*h},     // 0～6 小时，没养过
		{CreatedAt: 1, BannedAt: 1 + 4*h},     // 0～6 小时，没养过
		{CreatedAt: 1, BannedAt: 1 + 10*24*h}, // 7～14 天，养过
		{CreatedAt: 1, BannedAt: 1 + 40*24*h, Warmed: true},
		{CreatedAt: 1, BannedAt: 0},  // 找不到被封时间
		{CreatedAt: 10, BannedAt: 5}, // 时钟回拨，按 0 算
	})
	v2 := v.Buckets
	if v2[0].Never != 3 || v2[4].Never != 1 || v2[6].Warmed != 1 || v.Missing != 1 {
		t.Fatalf("分桶不对：%+v", v)
	}
	if v.Never.Count != 4 || v.Never.MedianMs != 3*h || v.Warmed.Count != 1 || v.Warmed.MedianMs != 40*24*h {
		t.Fatalf("中位存活不对：%+v %+v", v.Never, v.Warmed)
	}
}
