package pool

import (
	"context"
	"testing"
	"time"

	"github.com/shiceai/agy2api/internal/store"
)

// 用量按 5 分钟一格累计：晚到的记录插进对应的格子，起点滑出 24 小时窗口的格子整格减掉。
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
	u.prune(base.Add(UsageWindow)) // 第一格起点正好滑出
	if len(u.slots) != 2 || u.total != 500 {
		t.Fatalf("第一格应已滑出：%+v total=%d", u.slots, u.total)
	}
	u.prune(base.Add(UsageWindow + 11*time.Minute))
	if len(u.slots) != 0 || u.total != 0 {
		t.Fatalf("应全部滑出：%+v total=%d", u.slots, u.total)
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
