package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shiceai/agy2api/internal/antigravity"
	"github.com/shiceai/agy2api/internal/mockupstream"
	"github.com/shiceai/agy2api/internal/relay"
	"github.com/shiceai/agy2api/internal/store"
)

// 检测封禁账号：已解封的启用并清掉原因；仍封禁的保持停用，不重复告警、不暂停号池（开着封禁保护）；上游改回需要验证的
// 保持停用、原因改成需要验证并返回验证地址，验证后再检测就启用；手动停用的不检测、不启用。
// 上游按访问令牌区分账号：令牌是 "at-"+refresh token，邮箱是 refresh token@example.com。
func TestRecheckBanned(t *testing.T) {
	mock := mockupstream.Handler()
	const verifyURL = "https://accounts.google.com/signin/continue?plt=test"
	var verified atomic.Bool
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		generate := strings.Contains(r.URL.Path, "enerateContent")
		switch {
		case r.URL.Path == "/token":
			writeJSON(w, http.StatusOK, map[string]any{"access_token": "at-" + r.PostFormValue("refresh_token"), "expires_in": 3600, "token_type": "Bearer"})
		case r.URL.Path == "/oauth2/v2/userinfo":
			rt := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer at-")
			writeJSON(w, http.StatusOK, map[string]any{"email": rt + "@example.com", "verified_email": true})
		case generate && r.Header.Get("Authorization") == "Bearer at-rt-still":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"This service has been disabled in this account for violation of Terms of Service.",`+
				`"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"TOS_VIOLATION"}]}}`)
		case generate && r.Header.Get("Authorization") == "Bearer at-rt-verify" && !verified.Load():
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Verify your account to continue.",`+
				`"details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"VALIDATION_REQUIRED","domain":"cloudcode-pa.googleapis.com",`+
				`"metadata":{"validation_url":"`+verifyURL+`","validation_url_link_text":"Verify your account"}}]}}`)
		default:
			mock.ServeHTTP(w, r)
		}
	})
	svc, st := newTestServiceWith(t, upstream)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()
	hook := &hookServer{}
	hookSrv := httptest.NewServer(hook)
	defer hookSrv.Close()
	if resp := doReq(t, srv, http.MethodPut, "/api/admin/settings/scheduling", nil, `{"tos_pause":true,"tos_pause_hours":2}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("开启封禁保护失败：%d %s", resp.StatusCode, readBody(resp))
	}
	if resp := doReq(t, srv, http.MethodPost, "/api/admin/notify/channels", nil, `{"name":"hook","type":"webhook","url":"`+hookSrv.URL+`"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("新增渠道失败：%d", resp.StatusCode)
	}

	ctx := context.Background()
	ids := map[string]int64{}
	for _, rt := range []string{"rt-free", "rt-still", "rt-verify", "rt-manual"} {
		ids[rt] = postImport(t, srv, "/api/admin/accounts/import", `{"refresh_token":"`+rt+`"}`).Account.ID
	}
	if len(map[int64]bool{ids["rt-free"]: true, ids["rt-still"]: true, ids["rt-verify"]: true, ids["rt-manual"]: true}) != 4 {
		t.Fatalf("应导入 4 个账号：%v", ids)
	}
	for rt, reason := range map[string]string{"rt-free": relay.ReasonTOSViolation, "rt-still": relay.ReasonTOSViolation,
		"rt-verify": relay.ReasonTOSViolation, "rt-manual": ""} {
		if err := st.SetAccountStatus(ctx, ids[rt], store.StatusDisabled, reason); err != nil {
			t.Fatal(err)
		}
	}

	recheck := func() map[int64]recheckResult {
		t.Helper()
		var out struct {
			Results []recheckResult `json:"results"`
		}
		decode(t, doReq(t, srv, http.MethodPost, "/api/admin/accounts/recheck-banned", nil, ""), &out)
		got := map[int64]recheckResult{}
		for _, r := range out.Results {
			got[r.ID] = r
		}
		return got
	}
	got := recheck()
	if len(got) != 3 {
		t.Fatalf("只应检测 3 个封禁账号：%+v", got)
	}
	if r := got[ids["rt-free"]]; r.Result != recheckUnbanned || r.Model != "gemini-3-flash-high" || r.Email != "rt-free@example.com" {
		t.Fatalf("rt-free 应已解封、用 Gemini Flash 检测：%+v", r)
	}
	if r := got[ids["rt-still"]]; r.Result != recheckBanned || r.Status != http.StatusForbidden {
		t.Fatalf("rt-still 应仍被封禁：%+v", r)
	}

	status := func(rt string) (string, string) {
		a, err := st.GetAccount(ctx, svc.enc, ids[rt])
		if err != nil {
			t.Fatal(err)
		}
		return a.Status, a.DisabledReason
	}
	if s, reason := status("rt-free"); s != store.StatusEnabled || reason != "" {
		t.Fatalf("rt-free 应已启用并清掉原因：%s %q", s, reason)
	}
	if s, reason := status("rt-still"); s != store.StatusDisabled || reason != relay.ReasonTOSViolation {
		t.Fatalf("rt-still 应保持封禁停用：%s %q", s, reason)
	}
	if s, _ := status("rt-manual"); s != store.StatusDisabled {
		t.Fatalf("手动停用的账号不应被启用：%s", s)
	}
	if r := got[ids["rt-verify"]]; r.Result != recheckVerify || r.Link != verifyURL {
		t.Fatalf("rt-verify 应需要验证并带验证地址：%+v", r)
	}
	if s, reason := status("rt-verify"); s != store.StatusDisabled || reason != relay.ReasonValidationRequired {
		t.Fatalf("rt-verify 应保持停用、原因改成需要验证：%s %q", s, reason)
	}

	// 仍封禁、改成需要验证的都不发封禁告警、不暂停号池。告警是异步发的，等一会儿再看。
	time.Sleep(300 * time.Millisecond)
	for _, title := range hook.titles() {
		if strings.Contains(title, "封禁") {
			t.Fatalf("再检测不应发封禁告警：%v", hook.titles())
		}
	}
	var live struct {
		PoolPause *poolPauseView `json:"pool_pause"`
	}
	decode(t, doReq(t, srv, http.MethodGet, "/api/admin/live", nil, ""), &live)
	if live.PoolPause != nil {
		t.Fatalf("仍封禁的账号不应让号池暂停：%+v", live.PoolPause)
	}

	// 完成验证后再检测：需要验证的账号在检测范围里，通过后启用。
	verified.Store(true)
	got = recheck()
	if len(got) != 2 || got[ids["rt-verify"]].Result != recheckUnbanned || got[ids["rt-still"]].Result != recheckBanned {
		t.Fatalf("验证后应检测 rt-verify 并启用、rt-still 仍封禁：%+v", got)
	}
	if s, reason := status("rt-verify"); s != store.StatusEnabled || reason != "" {
		t.Fatalf("rt-verify 验证后应启用并清掉原因：%s %q", s, reason)
	}
}

func TestRecheckModelFor(t *testing.T) {
	ids := func(list ...string) []antigravity.ModelInfo {
		out := make([]antigravity.ModelInfo, len(list))
		for i, id := range list {
			out[i] = antigravity.ModelInfo{ID: id}
		}
		return out
	}
	cases := []struct {
		catalog []antigravity.ModelInfo
		want    string
	}{
		{ids("gemini-3-pro-high", "gemini-3-flash", "gemini-3.5-flash-lite"), "gemini-3.5-flash-lite"},
		{ids("gemini-3-pro-high", "gemini-3-flash", "gemini-4-flash-lite"), "gemini-4-flash-lite"},
		{ids("gemini-3-pro-high", "gemini-3-flash-high", "gemini-3-flash"), "gemini-3-flash"},
		{ids("claude-sonnet-5-5", "gemini-3-flash-high"), "gemini-3-flash-high"},
		{ids("gemini-3.5-flash-lite-disabled", "gemini-3-pro-high"), ""},
		{nil, ""},
	}
	for _, c := range cases {
		if got := recheckModelFor(c.catalog); got != c.want {
			t.Errorf("recheckModelFor(%v) = %q, want %q", c.catalog, got, c.want)
		}
	}
}
