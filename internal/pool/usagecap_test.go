package pool

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shiceai/agy2api/internal/antigravity"
	"github.com/shiceai/agy2api/internal/store"
)

// 用量按 5 分钟一格累计：晚到的记录插进对应的格子，起点滑出 24 小时窗口的格子整格减掉；降回上限以下的时刻是
// 让剩余用量低于上限的那一格滑出窗口的时刻。
func TestUsageLogWindow(t *testing.T) {
	bucket := usageBucket.Milliseconds()
	base := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) int64 { return base.Add(d).UnixMilli() }
	u := &usageLog{}
	u.add(ms(time.Minute), 100)
	u.add(ms(12*time.Minute), 300)
	u.add(ms(2*time.Minute), 50)  // 同一格
	u.add(ms(7*time.Minute), 200) // 晚到，插在中间
	if len(u.slots) != 3 || u.total != 650 {
		t.Fatalf("应有 3 格共 650：%+v total=%d", u.slots, u.total)
	}
	for i, want := range []int64{ms(0), ms(0) + bucket, ms(0) + 2*bucket} {
		if u.slots[i].start != want {
			t.Fatalf("第 %d 格起点应为 %d：%d", i, want, u.slots[i].start)
		}
	}
	// 上限 500：第一格（150）滑出后剩 500，仍未低于上限；第二格（200）滑出后剩 300。
	if got, want := u.recoverAt(500), base.Add(5*time.Minute+UsageWindow); !got.Equal(want) {
		t.Fatalf("降回上限以下应在 %v：%v", want, got)
	}
	u.prune(base.Add(UsageWindow)) // 第一格起点正好滑出
	if len(u.slots) != 2 || u.total != 500 {
		t.Fatalf("第一格应已滑出：%+v total=%d", u.slots, u.total)
	}
	u.prune(base.Add(UsageWindow + 11*time.Minute))
	if len(u.slots) != 0 || u.total != 0 {
		t.Fatalf("应全部滑出：%+v total=%d", u.slots, u.total)
	}
}

// 用量达到上限的账号不选，绑在它上面的对话换号（原因记为用量上限）；没设上限时只计数、不影响选号。
func TestUsageCapSkipsAccount(t *testing.T) {
	f := newFixture(t)
	a := f.addAccount("a@example.com", "p-a", "enabled", "gemini-3-flash")
	b := f.addAccount("b@example.com", "p-b", "enabled", "gemini-3-flash")
	f.reload()
	f.pool.NoteUsage(a, 2_000_000, time.Now())

	if got := f.selectIDs("gemini-3-flash", 4); got[a] != 2 || got[b] != 2 {
		t.Fatalf("没设上限时应照常轮流：%v", got)
	}
	if s := f.pool.UsageStatus(time.Now()); s[a].Tokens != 2_000_000 || !s[a].CappedUntil.IsZero() {
		t.Fatalf("没设上限时只计数：%+v", s[a])
	}

	f.pool.SetTokenCap(uniformCap(1_000_000))
	if got := f.selectIDs("gemini-3-flash", 4); got[b] != 4 {
		t.Fatalf("超过上限的 a 不应被选：%v", got)
	}
	lease, err := f.pool.Select(nil, "gemini-3-flash", "medium", nil, a)
	if err != nil {
		t.Fatal(err)
	}
	lease.Release()
	if lease.Account.ID != b || lease.Affinity != AffinityUsageCap {
		t.Fatalf("绑在 a 上的对话应换到 b，原因是用量上限：%d %s", lease.Account.ID, lease.Affinity)
	}
	if s := f.pool.UsageStatus(time.Now()); s[a].CappedUntil.IsZero() || !s[b].CappedUntil.IsZero() {
		t.Fatalf("a 应标为达到上限、b 没有：%+v", s)
	}
	if f.pool.Recoverable(nil, a, "gemini-3-flash", "medium", HoldWindow) {
		t.Fatal("用量要 24 小时后才降下来，不应算作很快恢复")
	}
}

// 都达到上限时返回 *UnavailableError：带被跳过的账号数和最早降回上限以下的时刻，不算并发已满（不等名额）。
func TestUsageCapAllAccounts(t *testing.T) {
	f := newFixture(t)
	a := f.addAccount("a@example.com", "p-a", "enabled", "gemini-3-flash")
	b := f.addAccount("b@example.com", "p-b", "enabled", "gemini-3-flash")
	f.reload()
	f.pool.SetTokenCap(uniformCap(1_000_000))
	now := time.Now()
	// a 的用量记在 23 小时 50 分钟前，十分钟内滑出窗口；b 的刚记上。
	f.pool.NoteUsage(a, 1_500_000, now.Add(-UsageWindow+10*time.Minute))
	f.pool.NoteUsage(b, 1_000_000, now)

	_, err := f.pool.Select(nil, "gemini-3-flash", "medium", nil, 0)
	var ue *UnavailableError
	if !errors.As(err, &ue) || ue.Busy || ue.Capped != 2 {
		t.Fatalf("应因用量上限全部跳过：%v", err)
	}
	if d := ue.RetryAt.Sub(now); d <= 5*time.Minute || d > 10*time.Minute {
		t.Fatalf("最早恢复应是 a 的那一格滑出窗口（5～10 分钟后）：%v", d)
	}
}

// 智能选号把离上限的余量算进剩余额度：用得多的账号少选。
func TestUsageCapSmartScore(t *testing.T) {
	f := newFixture(t)
	a := f.addAccount("a@example.com", "p-a", "enabled", "gemini-3-flash")
	b := f.addAccount("b@example.com", "p-b", "enabled", "gemini-3-flash")
	f.reload()
	f.pool.SetStrategy(StrategySmart)
	f.pool.SetTokenCap(uniformCap(1_000_000))
	f.pool.NoteUsage(a, 800_000, time.Now())
	if got := f.selectIDs("gemini-3-flash", 4); got[b] != 4 {
		t.Fatalf("用量多的 a 应少选：%v", got)
	}
}

// 启动时从用量记录补算最近 24 小时的用量：窗口外、没选到账号的记录不算。
func TestLoadUsage(t *testing.T) {
	f := newFixture(t)
	a := f.addAccount("a@example.com", "p-a", "enabled", "gemini-3-flash")
	f.reload()
	ctx := context.Background()
	now := time.Now()
	recs := []*store.UsageRecord{
		{RequestID: "r1", AccountID: a, TotalTokens: 300, CreatedAt: now.Add(-time.Hour).UnixMilli()},
		{RequestID: "r2", AccountID: a, TotalTokens: 200, CreatedAt: now.Add(-2 * time.Hour).UnixMilli()},
		{RequestID: "r3", AccountID: a, TotalTokens: 1000, CreatedAt: now.Add(-25 * time.Hour).UnixMilli()},
		{RequestID: "r4", AccountID: 0, TotalTokens: 1000, CreatedAt: now.Add(-time.Hour).UnixMilli()},
	}
	if err := f.store.InsertUsage(ctx, recs...); err != nil {
		t.Fatal(err)
	}
	f.pool.NoteUsage(a, 999, now) // 补算整体替换内存计数
	if err := f.pool.LoadUsage(ctx); err != nil {
		t.Fatal(err)
	}
	s := f.pool.UsageStatus(time.Now())
	if len(s) != 1 || s[a].Tokens != 500 {
		t.Fatalf("应只补算 a 最近 24 小时的 500：%+v", s)
	}
}

func uniformCap(n int64) TierTokenCap { return TierTokenCap{Free: n, Pro: n, Ultra: n} }

// 上限按账号的套餐档次取：同样的用量，Free 账号到了上限、Pro 没到；认不出档次的按 Pro，某一档为 0 时不限。
func TestUsageCapByTier(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ids := map[string]int64{}
	for name, s := range map[string]antigravity.Subscription{
		"free":  {PaidTier: "Antigravity Starter Quota", PaidTierID: "free-tier"},
		"ultra": {PaidTier: "Google AI Ultra", PaidTierID: "g1-ultra-tier"},
	} {
		ids[name] = f.addAccount(name+"@example.com", "p-"+name, store.StatusEnabled, "m")
		if err := f.store.SetAccountSubscription(ctx, ids[name], antigravity.MarshalSubscription(s)); err != nil {
			t.Fatal(err)
		}
	}
	ids["unknown"] = f.addAccount("unknown@example.com", "p-unknown", store.StatusEnabled, "m")
	f.reload()
	f.pool.SetTokenCap(TierTokenCap{Free: 1_000_000, Pro: 3_000_000})
	for _, id := range ids {
		f.pool.NoteUsage(id, 2_000_000, time.Now())
	}
	s := f.pool.UsageStatus(time.Now())
	for name, capped := range map[string]bool{"free": true, "unknown": false, "ultra": false} {
		if got := !s[ids[name]].CappedUntil.IsZero(); got != capped {
			t.Errorf("%s 账号用了 2M，是否达到上限应为 %v，实际 %v", name, capped, got)
		}
	}
}
