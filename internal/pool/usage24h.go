package pool

import (
	"context"
	"sort"
	"time"
)

// 账号最近 24 小时的用量：每个账号用掉的 token（用量记录的 TotalTokens：输入含缓存、输出含思考，失败但上游报了用量的
// 也算），按 usageBucket 一格滚动累计，账号页显示。只用于观察，不参与选号。
//
// 计数只在内存里，启动时从用量记录补算（LoadUsage），重启和在线升级不清零。

// UsageWindow 是账号用量的统计窗口。
const UsageWindow = 24 * time.Hour

// usageBucket 是计数的格长：每格的起点从 Unix 纪元起对齐，和库里补算时的分格一致。格子起点滑出窗口时整格减掉，
// 所以一条用量计入的时长在 UsageWindow 减一格到 UsageWindow 之间。
const usageBucket = 5 * time.Minute

// usageSlot 是一格的起点（Unix 毫秒）和这一格里的 token 数。
type usageSlot struct {
	start  int64
	tokens int64
}

// usageLog 是一个账号窗口内的用量：格子按起点升序，total 是合计。
type usageLog struct {
	slots []usageSlot
	total int64
}

// add 把 at（Unix 毫秒）时刻的 tokens 计入对应的格子：记录晚到、落在更早的格子里时插到对应位置。
func (u *usageLog) add(at, tokens int64) {
	bucket := usageBucket.Milliseconds()
	start := at - at%bucket
	n := len(u.slots)
	switch {
	case n > 0 && u.slots[n-1].start == start:
		u.slots[n-1].tokens += tokens
	case n == 0 || u.slots[n-1].start < start:
		u.slots = append(u.slots, usageSlot{start, tokens})
	default:
		i := sort.Search(n, func(i int) bool { return u.slots[i].start >= start })
		if u.slots[i].start == start {
			u.slots[i].tokens += tokens
		} else {
			u.slots = append(u.slots, usageSlot{})
			copy(u.slots[i+1:], u.slots[i:])
			u.slots[i] = usageSlot{start, tokens}
		}
	}
	u.total += tokens
}

// prune 去掉起点已滑出窗口（不晚于 now - UsageWindow）的格子。
func (u *usageLog) prune(now time.Time) {
	cut := now.Add(-UsageWindow).UnixMilli()
	i := 0
	for i < len(u.slots) && u.slots[i].start <= cut {
		u.total -= u.slots[i].tokens
		i++
	}
	if i > 0 {
		u.slots = append(u.slots[:0], u.slots[i:]...)
	}
}

// NoteUsage 记账号在 at 时刻用掉的 tokens（一次上游调用完成时）。滑出窗口的旧记录和非正数不记。
func (p *Pool) NoteUsage(accountID, tokens int64, at time.Time) {
	now := time.Now()
	if accountID <= 0 || tokens <= 0 || !at.After(now.Add(-UsageWindow)) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	u := p.usage[accountID]
	if u == nil {
		u = &usageLog{}
		p.usage[accountID] = u
	}
	u.prune(now)
	u.add(at.UnixMilli(), tokens)
}

// LoadUsage 从用量记录补算各账号最近 24 小时的用量，整体替换内存计数。启动时在接请求之前调用一次。
func (p *Pool) LoadUsage(ctx context.Context) error {
	now := time.Now()
	rows, err := p.store.AccountTokenBuckets(ctx, now.Add(-UsageWindow).UnixMilli(), usageBucket.Milliseconds())
	if err != nil {
		return err
	}
	usage := map[int64]*usageLog{}
	for _, r := range rows {
		u := usage[r.AccountID]
		if u == nil {
			u = &usageLog{}
			usage[r.AccountID] = u
		}
		u.add(r.Start, r.Tokens)
	}
	for _, u := range usage {
		u.prune(now)
	}
	p.mu.Lock()
	p.usage = usage
	p.mu.Unlock()
	return nil
}

// UsageState 是一个账号最近 24 小时的用量。
type UsageState struct {
	Tokens int64
}

// UsageStatus 返回各账号最近 24 小时的用量（账号 ID → 用量，没有用量的不在表里），只读内存，供账号页轮询。
func (p *Pool) UsageStatus(now time.Time) map[int64]UsageState {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[int64]UsageState{}
	for id, u := range p.usage {
		u.prune(now)
		if u.total <= 0 {
			delete(p.usage, id)
			continue
		}
		out[id] = UsageState{Tokens: u.total}
	}
	return out
}
