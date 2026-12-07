package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/shiceai/agy2api/internal/antigravity"
	"github.com/shiceai/agy2api/internal/pool"
	"github.com/shiceai/agy2api/internal/relay"
	"github.com/shiceai/agy2api/internal/store"
)

// 新号养号：默认参数的设置、账号的养号操作（开始、提前完成、取消、恢复）和封号时长统计。规则见 pool 的 warmup.go。

// warmupSetting 存在 settings 的 warmup_defaults 键：新导入的账号和开始养号时用的参数。旧版本的预热与节奏设置
// （warmup 键）不再使用，撤销在线升级后的旧版本照样能读到它。
var warmupSetting = jsonSetting[pool.WarmupParams]{
	key:      "warmup_defaults",
	name:     "养号默认参数",
	limit:    1 << 12,
	defaults: func() pool.WarmupParams { return pool.DefaultWarmupParams },
	validate: pool.WarmupParams.Validate,
}

// warmupDefaults 返回养号的默认参数，读库失败时用内置默认值（记日志，不影响导入）。
func (s *Service) warmupDefaults(ctx context.Context) pool.WarmupParams {
	v, err := warmupSetting.load(ctx, s.store)
	if err != nil {
		slog.ErrorContext(ctx, "读取养号默认参数失败，用内置默认值", "err", err)
	}
	return v
}

// warmupStateView 是账号的养号情况：账号页据此显示"养号 N%"、压低后的并发上限和请求间隔。
// 随账号视图带一份，/live 接口实时刷新。
type warmupStateView struct {
	// Status 是 warming（养号中）、completed（已完成：满观察天数或提前完成）、cancelled（已取消）。
	Status   string  `json:"status"`
	Progress float64 `json:"progress"` // 0～1，按开始以来的自然时间
	// StartedAt、FinishAt 是观察起点和进度到 100% 的时刻（Unix 毫秒）。
	StartedAt int64 `json:"started_at"`
	FinishAt  int64 `json:"finish_at"`
	// Limit、IntervalMs 是此刻的并发上限和同一账号两次请求的最小间隔，TargetLimit、TargetIntervalMs 是目标值
	// （养完后一直保持）。已取消的账号不受这些限制。
	Limit            int               `json:"limit"`
	TargetLimit      int               `json:"target_limit"`
	IntervalMs       int64             `json:"interval_ms"`
	TargetIntervalMs int64             `json:"target_interval_ms"`
	Params           pool.WarmupParams `json:"params"`
}

func toWarmupStateView(w pool.WarmupState) *warmupStateView {
	return &warmupStateView{
		Status:           w.Status,
		Progress:         w.Progress,
		StartedAt:        w.StartedAt.UnixMilli(),
		FinishAt:         w.FinishAt.UnixMilli(),
		Limit:            w.Limit,
		TargetLimit:      w.TargetLimit,
		IntervalMs:       w.Interval.Milliseconds(),
		TargetIntervalMs: w.TargetInterval.Milliseconds(),
		Params:           w.Params,
	}
}

// warmupStateViews 把号池里各账号的养号情况转成接口形态（账号 ID → 情况），未养号的账号不在表里。
func warmupStateViews(states map[int64]pool.WarmupState) map[int64]*warmupStateView {
	out := make(map[int64]*warmupStateView, len(states))
	for id, w := range states {
		out[id] = toWarmupStateView(w)
	}
	return out
}

// accountWarmupView 返回账号的养号情况：号池里的账号用快照，不在号池里的（停用）按库里的状态算。未养号时为 nil。
func (s *Service) accountWarmupView(a *store.Account, snap accountSnapshot) *warmupStateView {
	if w, ok := snap.warmup[a.ID]; ok {
		return toWarmupStateView(w)
	}
	if w, ok := pool.WarmupOf(a.WarmupStatus, a.WarmupStartedAt, a.WarmupConfig, s.relay.LimitOf(a), time.Now()); ok {
		return toWarmupStateView(w)
	}
	return nil
}

// newAccountWarmup 是新导入账号的养号状态：导入即开始养号（不能关），参数用当前的默认值。
func (s *Service) newAccountWarmup(ctx context.Context, now time.Time) (status string, startedAt int64, config string) {
	return pool.WarmupWarming, now.UnixMilli(), s.warmupDefaults(ctx).JSON()
}

// 账号的养号操作。开始（重新开始）从现在起计时、参数用默认值或这次给的；提前完成只对养号中、还没到期的账号；
// 取消对养号中和已完成的账号；恢复只对已取消的账号，沿用原来的起点和参数。
const (
	warmupStart    = "start"
	warmupComplete = "complete"
	warmupCancel   = "cancel"
	warmupResume   = "resume"
)

// warmupTransition 算出账号做 action 之后的养号状态，没有变化时 ok 为 false。params 是开始养号用的参数。
func warmupTransition(a *store.Account, action string, params pool.WarmupParams, now time.Time) (store.AccountWarmup, bool) {
	w := store.AccountWarmup{ID: a.ID, Status: a.WarmupStatus, StartedAt: a.WarmupStartedAt, Config: a.WarmupConfig}
	cur, enrolled := pool.WarmupOf(a.WarmupStatus, a.WarmupStartedAt, a.WarmupConfig, 1, now)
	switch {
	case action == warmupStart:
		w.Status, w.StartedAt, w.Config = pool.WarmupWarming, now.UnixMilli(), params.JSON()
	case action == warmupComplete && enrolled && cur.Status == pool.WarmupWarming:
		w.Status = pool.WarmupCompleted
	case action == warmupCancel && (a.WarmupStatus == pool.WarmupWarming || a.WarmupStatus == pool.WarmupCompleted):
		w.Status = pool.WarmupCancelled
	case action == warmupResume && a.WarmupStatus == pool.WarmupCancelled:
		w.Status = pool.WarmupWarming
	default:
		return w, false
	}
	return w, true
}

// applyWarmup 对若干账号做养号操作，写库后重新加载号池，返回有变化的账号数。params 为 nil 时开始养号用默认参数。
func (s *Service) applyWarmup(ctx context.Context, accounts []*store.Account, action string, params *pool.WarmupParams) (int, error) {
	p := s.warmupDefaults(ctx)
	if params != nil {
		p = *params
	}
	now := time.Now()
	var changes []store.AccountWarmup
	for _, a := range accounts {
		if w, ok := warmupTransition(a, action, p, now); ok {
			changes = append(changes, w)
		}
	}
	if err := s.store.SetAccountWarmups(ctx, changes...); err != nil {
		return 0, err
	}
	if len(changes) > 0 {
		s.reloadAccounts(ctx)
	}
	return len(changes), nil
}

// validWarmupAction 报告 action 是不是养号操作。
func validWarmupAction(action string) bool {
	switch action {
	case warmupStart, warmupComplete, warmupCancel, warmupResume:
		return true
	}
	return false
}

// adminAccountWarmup 对单个账号做养号操作：开始（可以带这个账号的参数，不带用默认值）、提前完成、取消、恢复。
// 返回最新的账号视图，没有变化也是 200。
func (s *Service) adminAccountWarmup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req struct {
		Action string             `json:"action"`
		Params *pool.WarmupParams `json:"params"`
	}
	if !decodeAdminJSON(w, r, 1<<12, &req) {
		return
	}
	if !validWarmupAction(req.Action) {
		adminError(w, http.StatusBadRequest, "action must be start, complete, cancel or resume")
		return
	}
	if req.Params != nil {
		if err := req.Params.Validate(); err != nil {
			adminError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	a, err := s.store.GetAccount(r.Context(), s.enc, id)
	if errors.Is(err, store.ErrNotFound) {
		adminError(w, http.StatusNotFound, "account not found")
		return
	}
	if err != nil {
		adminError(w, http.StatusInternalServerError, err.Error())
		return
	}
	n, err := s.applyWarmup(r.Context(), []*store.Account{a}, req.Action, req.Params)
	if err != nil {
		adminError(w, http.StatusInternalServerError, err.Error())
		return
	}
	slog.InfoContext(r.Context(), "账号养号操作", "account_id", id, "action", req.Action, "changed", n > 0)
	if a, err = s.store.GetAccount(r.Context(), s.enc, id); err != nil {
		adminError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"account": s.toAccountView(r.Context(), a)})
}

// batchWarmup 是批量操作里的养号部分（warmup_start、warmup_complete、warmup_cancel、warmup_resume），开始养号用默认参数。
func (s *Service) batchWarmup(ctx context.Context, ids []int64, action string) (int64, error) {
	all, err := s.store.ListAccounts(ctx, s.enc)
	if err != nil {
		return 0, err
	}
	want := map[int64]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var accounts []*store.Account
	for _, a := range all {
		if want[a.ID] {
			accounts = append(accounts, a)
		}
	}
	n, err := s.applyWarmup(ctx, accounts, action, nil)
	return int64(n), err
}

// 封号时长的分桶：从导入到第一次被上游以条款封禁拒绝隔了多久。左闭右开、首尾相接，最后一档不封顶。
var banAgeBuckets = []struct {
	label string
	upTo  time.Duration // 0 表示不封顶
}{
	{"0～6 小时", 6 * time.Hour},
	{"6～24 小时", 24 * time.Hour},
	{"1～3 天", 3 * 24 * time.Hour},
	{"3～7 天", 7 * 24 * time.Hour},
	{"7～14 天", 14 * 24 * time.Hour},
	{"14～30 天", 30 * 24 * time.Hour},
	{"30 天以上", 0},
}

// banAgeView 是封号时长分布：每档里养过号、没养过号的账号数，两组的中位存活时长（毫秒，没有样本时为 0），
// 以及找不到被封时间（用量记录已清理）的账号数。
type banAgeView struct {
	Buckets []banAgeBucket `json:"buckets"`
	Warmed  banAgeGroup    `json:"warmed"`
	Never   banAgeGroup    `json:"never"`
	Missing int            `json:"missing"`
}

type banAgeBucket struct {
	Label  string `json:"label"`
	Warmed int    `json:"warmed"`
	Never  int    `json:"never"`
}

type banAgeGroup struct {
	Count    int   `json:"count"`
	MedianMs int64 `json:"median_ms"`
}

// banAges 把封号样本分桶。时钟回拨等原因算出负数时按 0 算，落进第一档。
func banAges(samples []store.BanSample) banAgeView {
	v := banAgeView{Buckets: make([]banAgeBucket, len(banAgeBuckets))}
	for i, b := range banAgeBuckets {
		v.Buckets[i].Label = b.label
	}
	var warmed, never []int64
	for _, s := range samples {
		if s.BannedAt <= 0 || s.CreatedAt <= 0 {
			v.Missing++
			continue
		}
		age := max(s.BannedAt-s.CreatedAt, 0)
		i := len(banAgeBuckets) - 1
		for j, b := range banAgeBuckets {
			if b.upTo > 0 && age < b.upTo.Milliseconds() {
				i = j
				break
			}
		}
		if s.Warmed {
			v.Buckets[i].Warmed++
			warmed = append(warmed, age)
		} else {
			v.Buckets[i].Never++
			never = append(never, age)
		}
	}
	v.Warmed = banAgeGroup{Count: len(warmed), MedianMs: median(warmed)}
	v.Never = banAgeGroup{Count: len(never), MedianMs: median(never)}
	return v
}

// median 返回中位数，偶数个取中间两个的平均，空时为 0。
func median(xs []int64) int64 {
	if len(xs) == 0 {
		return 0
	}
	sort.Slice(xs, func(i, j int) bool { return xs[i] < xs[j] })
	m := len(xs) / 2
	if len(xs)%2 == 1 {
		return xs[m]
	}
	return (xs[m-1] + xs[m]) / 2
}

func (s *Service) adminGetWarmup(w http.ResponseWriter, r *http.Request) {
	v, err := warmupSetting.load(r.Context(), s.store)
	if err != nil {
		adminError(w, http.StatusInternalServerError, err.Error())
		return
	}
	samples, err := s.store.BanSamples(r.Context(), relay.ReasonTOSViolation, string(antigravity.KindTOSViolation))
	if err != nil {
		adminError(w, http.StatusInternalServerError, fmt.Sprintf("统计封号时长失败：%v", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": v, "defaults": warmupSetting.defaults(), "ban_age": banAges(samples)})
}

func (s *Service) adminUpdateWarmup(w http.ResponseWriter, r *http.Request) {
	v, ok := warmupSetting.update(w, r, s.store, s.warmupDefaults(r.Context()))
	if !ok {
		return
	}
	slog.InfoContext(r.Context(), "已修改养号默认参数", "params", v)
	s.adminGetWarmup(w, r)
}
