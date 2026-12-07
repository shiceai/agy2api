package pool

import (
	"encoding/json"
	"errors"
	"math"
	"time"
)

// 新号养号：刚导入的账号不立刻承接全部流量，而是在观察天数里按自然时间线性放开并发、拉近同一账号两次请求的间隔，
// 让上游看到渐进的使用曲线，而不是导入就满载。进度只看开始以来经过的时间，不看成功次数，无流量、停机期间照样计时，
// 也不额外产生请求。养完的账号一直保持目标并发和目标间隔，取消养号才回到普通调度。
//
// 每个账号的养号状态、起点和参数存在账号上（store.Account 的 Warmup* 字段），参数在开始养号时按当时的默认值定下，
// 之后改默认值不影响在养的账号。号池加载账号快照时解析，选号时只算不读库。

// 养号状态（store.Account.WarmupStatus）。养号中的账号满观察天数后按已完成算，库里的状态不变。
const (
	WarmupOff       = ""          // 未养号：不受养号限制
	WarmupWarming   = "warming"   // 养号中
	WarmupCompleted = "completed" // 已完成（提前完成；时间到的养号中账号也按它显示）
	WarmupCancelled = "cancelled" // 已取消：回到普通调度，可以恢复
)

// WarmupParams 是一个账号的养号参数，开始养号时定下（存在 store.Account.WarmupConfig）。
type WarmupParams struct {
	// ObservationDays 是观察天数：从起点起经过这么久，并发和间隔到达目标值。
	ObservationDays float64 `json:"observation_days"`
	// InitialConcurrency、TargetConcurrency 是起始和目标并发上限，目标为 0 表示跟随账号的并发上限；
	// 都不超过账号自己的并发上限。
	InitialConcurrency int `json:"initial_concurrency"`
	TargetConcurrency  int `json:"target_concurrency"`
	// InitialIntervalMs、TargetIntervalMs 是同一账号两次发起请求的最小间隔（毫秒），从起始值降到目标值。
	InitialIntervalMs int `json:"initial_interval_ms"`
	TargetIntervalMs  int `json:"target_interval_ms"`
}

// DefaultWarmupParams 是没改过默认参数时的养号参数：3 天里并发从 1 放到账号的上限，间隔从 30 秒降到 1 秒。
var DefaultWarmupParams = WarmupParams{ObservationDays: 3, InitialConcurrency: 1, TargetConcurrency: 0,
	InitialIntervalMs: 30_000, TargetIntervalMs: 1000}

// Validate 检查取值范围。
func (w WarmupParams) Validate() error {
	switch {
	case math.IsNaN(w.ObservationDays) || w.ObservationDays < 0.01 || w.ObservationDays > 365:
		return errors.New("observation_days 应在 0.01～365")
	case w.InitialConcurrency < 1 || w.InitialConcurrency > 64:
		return errors.New("initial_concurrency 应在 1～64")
	case w.TargetConcurrency < 0 || w.TargetConcurrency > 64:
		return errors.New("target_concurrency 应在 0～64（0 表示跟随账号的并发上限）")
	case w.TargetConcurrency > 0 && w.TargetConcurrency < w.InitialConcurrency:
		return errors.New("target_concurrency 不得小于 initial_concurrency")
	case w.InitialIntervalMs < 0 || w.InitialIntervalMs > 600_000 || w.TargetIntervalMs < 0 || w.TargetIntervalMs > 600_000:
		return errors.New("请求间隔应在 0～600000 毫秒")
	case w.TargetIntervalMs > w.InitialIntervalMs:
		return errors.New("target_interval_ms 不得大于 initial_interval_ms")
	}
	return nil
}

// JSON 返回存到账号上的写法。
func (w WarmupParams) JSON() string {
	b, _ := json.Marshal(w)
	return string(b)
}

// ParseWarmupParams 解析账号上存的养号参数，缺的字段和不合法的整体按 DefaultWarmupParams。
func ParseWarmupParams(s string) WarmupParams {
	w := DefaultWarmupParams
	if s == "" || json.Unmarshal([]byte(s), &w) != nil || w.Validate() != nil {
		return DefaultWarmupParams
	}
	return w
}

// warmupPlan 是一个账号解析好的养号状态，未养号的账号为 nil。
type warmupPlan struct {
	status  string
	started time.Time
	params  WarmupParams
}

func newWarmupPlan(status string, startedAt int64, config string) *warmupPlan {
	if status == WarmupOff {
		return nil
	}
	return &warmupPlan{status: status, started: time.UnixMilli(startedAt), params: ParseWarmupParams(config)}
}

// duration 是观察期的长度。
func (w *warmupPlan) duration() time.Duration {
	return time.Duration(w.params.ObservationDays * float64(24*time.Hour))
}

// progress 返回 now 时的进度（0～1）：提前完成的为 1，其余按起点以来的自然时间。
func (w *warmupPlan) progress(now time.Time) float64 {
	if w.status == WarmupCompleted {
		return 1
	}
	d := w.duration()
	if d <= 0 {
		return 1
	}
	return clamp01(float64(now.Sub(w.started)) / float64(d))
}

// limited 报告账号是否受养号限制：养号中和已完成的受限制（已完成保持目标值），已取消的不受。
func (w *warmupPlan) limited() bool {
	return w != nil && (w.status == WarmupWarming || w.status == WarmupCompleted)
}

// limits 返回进度为 prog 时的并发上限和请求间隔，以及目标值。normal 是账号自己的并发上限：目标并发为 0 时跟随它，
// 并发都不超过它。
func (w *warmupPlan) limits(normal int, prog float64) (limit, target int, interval, targetInterval time.Duration) {
	target = w.params.TargetConcurrency
	if target <= 0 || target > normal {
		target = normal
	}
	initial := min(w.params.InitialConcurrency, target)
	limit = max(int(math.Round(float64(initial)+float64(target-initial)*prog)), 1)
	ms := float64(w.params.InitialIntervalMs) + float64(w.params.TargetIntervalMs-w.params.InitialIntervalMs)*prog
	interval = time.Duration(math.Round(ms)) * time.Millisecond
	targetInterval = time.Duration(w.params.TargetIntervalMs) * time.Millisecond
	return limit, target, interval, targetInterval
}

// warmLimits 返回账号此刻受养号限制时的并发上限和请求间隔；不受限制时 ok 为 false。
func (p *Pool) warmLimits(a *Account, now time.Time) (limit int, interval time.Duration, ok bool) {
	if !a.warmup.limited() {
		return 0, 0, false
	}
	limit, _, interval, _ = a.warmup.limits(p.Limit(a), a.warmup.progress(now))
	return limit, interval, true
}

// WarmupState 是一个账号此刻的养号情况，账号页据此显示进度和压低后的并发上限。
type WarmupState struct {
	// Status 是 WarmupWarming、WarmupCompleted 或 WarmupCancelled：养号中满观察天数后按已完成算。
	Status    string
	Progress  float64
	StartedAt time.Time
	FinishAt  time.Time // 进度到 100% 的时刻（提前完成的也按观察天数算）
	// Limit、Interval 是此刻生效的并发上限和请求间隔（已取消的是如果没取消的话），TargetLimit、TargetInterval 是目标值。
	Limit          int
	TargetLimit    int
	Interval       time.Duration
	TargetInterval time.Duration
	Params         WarmupParams
}

// WarmupOf 返回养号情况：status、startedAt、config 是账号上存的（store.Account 的 Warmup* 字段），normal 是账号的
// 并发上限。未养号时 ok 为 false。
func WarmupOf(status string, startedAt int64, config string, normal int, now time.Time) (WarmupState, bool) {
	w := newWarmupPlan(status, startedAt, config)
	if w == nil {
		return WarmupState{}, false
	}
	return w.state(normal, now), true
}

func (w *warmupPlan) state(normal int, now time.Time) WarmupState {
	prog := w.progress(now)
	limit, target, interval, targetInterval := w.limits(normal, prog)
	status := w.status
	if status == WarmupWarming && prog >= 1 {
		status = WarmupCompleted
	}
	return WarmupState{Status: status, Progress: prog, StartedAt: w.started, FinishAt: w.started.Add(w.duration()),
		Limit: limit, TargetLimit: target, Interval: interval, TargetInterval: targetInterval, Params: w.params}
}

// WarmupStatus 返回号池里登记过养号的账号此刻的养号情况（账号 ID → 情况），未养号的不在表里。只读内存，供账号页轮询。
func (p *Pool) WarmupStatus(now time.Time) map[int64]WarmupState {
	out := map[int64]WarmupState{}
	for _, a := range p.snapshot() {
		if a.warmup != nil {
			out[a.ID] = a.warmup.state(p.Limit(a), now)
		}
	}
	return out
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
