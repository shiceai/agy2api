package pool

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shiceai/agy2api/internal/store"
)

// setWarmup 把账号的养号状态写库后重新加载。
func (f *fixture) setWarmup(id int64, status string, started time.Time, w WarmupParams) {
	f.t.Helper()
	err := f.store.SetAccountWarmups(context.Background(), store.AccountWarmup{ID: id, Status: status, StartedAt: started.UnixMilli(), Config: w.JSON()})
	if err != nil {
		f.t.Fatal(err)
	}
	f.reload()
}

// 进度只按自然时间算：10 天、并发 1→5、间隔 30→2 秒，第 5 天并发 3、间隔 16 秒，第 10 天到目标值并保持，状态按已完成。
func TestWarmupProgressByTime(t *testing.T) {
	w := WarmupParams{ObservationDays: 10, InitialConcurrency: 1, TargetConcurrency: 5, InitialIntervalMs: 30_000, TargetIntervalMs: 2000}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		at       time.Duration
		limit    int
		interval time.Duration
		status   string
	}{
		{0, 1, 30 * time.Second, WarmupWarming},
		{5 * 24 * time.Hour, 3, 16 * time.Second, WarmupWarming},
		{10 * 24 * time.Hour, 5, 2 * time.Second, WarmupCompleted},
		{30 * 24 * time.Hour, 5, 2 * time.Second, WarmupCompleted},
	}
	for _, c := range cases {
		s, ok := WarmupOf(WarmupWarming, start.UnixMilli(), w.JSON(), 10, start.Add(c.at))
		if !ok || s.Limit != c.limit || s.Interval != c.interval || s.Status != c.status || s.TargetLimit != 5 {
			t.Errorf("第 %v：应为并发 %d、间隔 %v、%s，实际 %+v", c.at, c.limit, c.interval, c.status, s)
		}
	}
	if _, ok := WarmupOf(WarmupOff, 0, "", 10, start); ok {
		t.Error("未养号的账号不应有养号情况")
	}
}

// 目标并发为 0 时跟随账号的并发上限；给了更大的目标也不超过账号的上限。提前完成的直接用目标值。
func TestWarmupTargetFollowsAccountLimit(t *testing.T) {
	now := time.Now()
	w := DefaultWarmupParams
	if s, _ := WarmupOf(WarmupCompleted, now.UnixMilli(), w.JSON(), 7, now); s.Limit != 7 || s.Interval != time.Second || s.Progress != 1 {
		t.Fatalf("提前完成应直接到目标（跟随账号上限 7、间隔 1 秒）：%+v", s)
	}
	w.TargetConcurrency = 20
	if s, _ := WarmupOf(WarmupCompleted, now.UnixMilli(), w.JSON(), 7, now); s.Limit != 7 || s.TargetLimit != 7 {
		t.Fatalf("目标并发不应超过账号自己的上限：%+v", s)
	}
}

// 参数：不合法或缺失的整体按默认值；校验取值范围。
func TestWarmupParams(t *testing.T) {
	if got := ParseWarmupParams(""); got != DefaultWarmupParams {
		t.Fatalf("空参数应按默认值：%+v", got)
	}
	if got := ParseWarmupParams(`{"observation_days":0}`); got != DefaultWarmupParams {
		t.Fatalf("不合法的参数应按默认值：%+v", got)
	}
	bad := []WarmupParams{
		{ObservationDays: 0, InitialConcurrency: 1, InitialIntervalMs: 1000},
		{ObservationDays: 1, InitialConcurrency: 0},
		{ObservationDays: 1, InitialConcurrency: 3, TargetConcurrency: 2},
		{ObservationDays: 1, InitialConcurrency: 1, InitialIntervalMs: 1000, TargetIntervalMs: 2000},
	}
	for _, w := range bad {
		if w.Validate() == nil {
			t.Errorf("%+v 应校验失败", w)
		}
	}
}

// 养号中的账号按进度压低并发上限；未养号、已取消的不受限制。租约里的上限是压低后的值（用量详情显示"在用/上限"）。
func TestWarmupConcurrency(t *testing.T) {
	f := newFixture(t)
	a := f.addAccount("a@example.com", "p-a", "enabled", "gemini-2.5-flash")
	f.reload()
	f.pool.SetDefaultConcurrency(UniformConcurrency(5))
	noInterval := WarmupParams{ObservationDays: 3, InitialConcurrency: 1}
	f.setWarmup(a, WarmupWarming, time.Now(), noInterval)

	l, err := f.pool.Select(nil, "gemini-2.5-flash", "medium", nil, 0)
	if err != nil || l.Limit != 1 {
		t.Fatalf("养号初期应有 1 个名额，租约上限为 1：%v %+v", err, l)
	}
	_, err = f.pool.Select(nil, "gemini-2.5-flash", "medium", nil, 0)
	var ue *UnavailableError
	if !errors.As(err, &ue) || !ue.Busy {
		t.Fatalf("养号初期并发上限为 1，第二个应 Busy：%v", err)
	}
	l.Release()

	for _, status := range []string{WarmupCancelled, WarmupOff} {
		f.setWarmup(a, status, time.Now(), noInterval)
		var held []*Lease
		for range 5 {
			l, err := f.pool.Select(nil, "gemini-2.5-flash", "medium", nil, 0)
			if err != nil {
				t.Fatalf("%q 时应能占满正常的 5 个名额：%v", status, err)
			}
			held = append(held, l)
		}
		for _, l := range held {
			l.Release()
		}
	}
}

// 请求间隔：同一账号两次发起之间要隔开，间隔内第二次暂不可用、给出放行时刻；Acquire 等到放行就选上。
func TestWarmupInterval(t *testing.T) {
	f := newFixture(t)
	a := f.addAccount("a@example.com", "p-a", "enabled", "gemini-2.5-flash")
	f.reload()
	f.pool.SetDefaultConcurrency(UniformConcurrency(5))
	f.setWarmup(a, WarmupCompleted, time.Now(), WarmupParams{ObservationDays: 1, InitialConcurrency: 5,
		InitialIntervalMs: 300, TargetIntervalMs: 300})

	l, err := f.pool.Select(nil, "gemini-2.5-flash", "medium", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	l.Release() // 间隔管的是发起，和名额是否释放无关
	_, err = f.pool.Select(nil, "gemini-2.5-flash", "medium", nil, 0)
	var ue *UnavailableError
	if !errors.As(err, &ue) || !ue.Busy || ue.RetryAt.IsZero() || time.Until(ue.RetryAt) > 300*time.Millisecond {
		t.Fatalf("间隔内第二次应 Busy 并给出 300ms 内的放行时刻：%v", err)
	}
	start := time.Now()
	l2, err := f.pool.Acquire(t.Context(), nil, "gemini-2.5-flash", "medium", nil, 0, false, 5*time.Second)
	if err != nil {
		t.Fatalf("间隔放行后应选上：%v", err)
	}
	l2.Release()
	if d := time.Since(start); d < 200*time.Millisecond || d > 2*time.Second {
		t.Fatalf("应等约一个间隔就选上，实际 %v", d)
	}
}

// 严格粘性：绑定的账号的间隔快到了（不超过 stickyPaceWait）就先等它；养号初期的长间隔不等，直接借别的账号。
func TestStrictWaitsOnlyForShortInterval(t *testing.T) {
	f := newFixture(t)
	a := f.addAccount("a@example.com", "p-a", "enabled", "gemini-2.5-flash")
	b := f.addAccount("b@example.com", "p-b", "enabled", "gemini-2.5-flash")
	f.reload()
	f.pool.SetDefaultConcurrency(UniformConcurrency(5))
	short := WarmupParams{ObservationDays: 1, InitialConcurrency: 5, InitialIntervalMs: 300, TargetIntervalMs: 300}
	f.setWarmup(a, WarmupCompleted, time.Now(), short)

	pick := func(strict bool) (*Lease, time.Duration) {
		t.Helper()
		start := time.Now()
		l, err := f.pool.Acquire(t.Context(), nil, "gemini-2.5-flash", "medium", nil, a, strict, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		l.Release()
		return l, time.Since(start)
	}
	if l, _ := pick(true); l.Account.ID != a {
		t.Fatal("第一个请求应选中绑定账号 a")
	}
	if l, d := pick(true); l.Account.ID != a || d < 200*time.Millisecond {
		t.Fatalf("严格粘性应等 a 的短间隔（300ms），实际 %d 用了 %v", l.Account.ID, d)
	}
	if l, _ := pick(false); l.Account.ID != b {
		t.Fatal("不严格时 a 在间隔内应临时用 b")
	}

	long := WarmupParams{ObservationDays: 3, InitialConcurrency: 1, InitialIntervalMs: 30_000, TargetIntervalMs: 1000}
	f.setWarmup(a, WarmupWarming, time.Now(), long)
	pick(true) // a 刚发起一次，接下来 30 秒在间隔内
	if l, d := pick(true); l.Account.ID != b || d > time.Second {
		t.Fatalf("a 的间隔还有约 30 秒，严格粘性也应直接借 b，实际 %d 用了 %v", l.Account.ID, d)
	}
}

// 养号情况：登记过养号的账号都列出（养号中、已完成、已取消），未养号的不列；满观察天数的养号中按已完成。
func TestWarmupStatus(t *testing.T) {
	f := newFixture(t)
	ids := map[string]int64{}
	for _, name := range []string{"new", "old", "early", "cancelled", "off"} {
		ids[name] = f.addAccount(name+"@example.com", "p-"+name, "enabled", "m")
	}
	f.reload()
	now := time.Now()
	f.setWarmup(ids["new"], WarmupWarming, now.Add(-24*time.Hour), DefaultWarmupParams)
	f.setWarmup(ids["old"], WarmupWarming, now.Add(-4*24*time.Hour), DefaultWarmupParams)
	f.setWarmup(ids["early"], WarmupCompleted, now, DefaultWarmupParams)
	f.setWarmup(ids["cancelled"], WarmupCancelled, now, DefaultWarmupParams)
	got := f.pool.WarmupStatus(now)
	want := map[string]string{"new": WarmupWarming, "old": WarmupCompleted, "early": WarmupCompleted, "cancelled": WarmupCancelled}
	if len(got) != len(want) {
		t.Fatalf("应列出 %d 个登记过养号的账号：%+v", len(want), got)
	}
	for name, status := range want {
		if got[ids[name]].Status != status {
			t.Errorf("%s 应为 %s：%+v", name, status, got[ids[name]])
		}
	}
	if p := got[ids["new"]].Progress; p < 0.32 || p > 0.34 {
		t.Errorf("养了 1 天（共 3 天）进度应约 1/3：%v", p)
	}
}
