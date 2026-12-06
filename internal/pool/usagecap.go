package pool

import (
	"context"
	"sort"
	"time"

	"github.com/shiceai/agy2api/internal/antigravity"
)

// 单号用量上限：每个账号最近 24 小时用掉的 token（用量记录的 TotalTokens：输入含缓存、输出含思考，失败但上游报了
// 用量的也算），按 usageBucket 一格滚动累计。上限按套餐档次分别设（TierTokenCap），用量达到所在档次上限的账号选号时跳过（和每周额度用完一样），直到
// 最早的格子滑出窗口、用量降回上限以下；会话粘性绑在它上面的对话也换号。只在选号时判断，进行中的请求会做完，
// 所以账号可能略超上限。不限的档次照样计数，账号页显示用量。
//
// 计数只在内存里，启动时从用量记录补算（LoadUsage），重启和在线升级不清零。

// UsageWindow 是单号用量的统计窗口。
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

// recoverAt 返回用量降到 limit 以下的时刻：从最早的格子起逐格滑出窗口。调用方先 prune，并确认 total >= limit > 0。
func (u *usageLog) recoverAt(limit int64) time.Time {
	left := u.total
	for _, s := range u.slots {
		left -= s.tokens
		if left < limit {
			return time.UnixMilli(s.start).Add(UsageWindow)
		}
	}
	return time.Time{}
}

// TierTokenCap 是按套餐档次的单号 24 小时 token 上限，0 表示这一档不限。账号按它的档次取（见 Account.tier），
// 认不出档次的（还没检查过订阅等）按 Pro，和并发上限一致。
type TierTokenCap struct {
	Free  int64 `json:"free"`
	Pro   int64 `json:"pro"`
	Ultra int64 `json:"ultra"`
}

// For 返回某档次（antigravity.Tier*）的上限，认不出的按 Pro。
func (c TierTokenCap) For(tier string) int64 {
	switch tier {
	case antigravity.TierFree:
		return c.Free
	case antigravity.TierUltra:
		return c.Ultra
	}
	return c.Pro
}

// DefaultTokenCap 是没设置过时的单号上限。取值参考实际的封号情况：被封的 Pro 账号封前每天大多用 1000 万以上（最多 4400 万），
// 一直正常的 Free 账号 24 小时最多用过 190 万。Pro 取被封账号日用量的一半左右，Free 略高于见过的正常用量；
// Ultra 没有数据，按默认并发的比例取 Pro 的两倍。
var DefaultTokenCap = TierTokenCap{Free: 2_000_000, Pro: 5_000_000, Ultra: 10_000_000}

// SetTokenCap 设置按档次的单号 24 小时 token 上限，立即生效。没设置过时不限。
func (p *Pool) SetTokenCap(c TierTokenCap) {
	p.tokenCap.Store(&c)
}

// capFor 返回账号生效的单号上限，0 表示不限。
func (p *Pool) capFor(a *Account) int64 {
	c := p.tokenCap.Load()
	if c == nil {
		return 0
	}
	return max(c.For(a.tier), 0)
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

// usageCappedLocked 报告账号最近 24 小时的用量是否已达到它所在档次的上限，达到时返回降回上限以下的时刻。
// 这一档不限时为 false。调用方持有 p.mu。
func (p *Pool) usageCappedLocked(a *Account, now time.Time) (time.Time, bool) {
	limit := p.capFor(a)
	u := p.usage[a.ID]
	if limit <= 0 || u == nil {
		return time.Time{}, false
	}
	u.prune(now)
	if u.total < limit {
		return time.Time{}, false
	}
	return u.recoverAt(limit), true
}

// usageLeftLocked 返回账号离上限还剩的比例（0～1），这一档不限时 ok 为 false。智能选号把它算进剩余额度，
// 让各账号的用量按各自的上限一起涨，不会一个号早早到顶。调用方持有 p.mu。
func (p *Pool) usageLeftLocked(a *Account, now time.Time) (float64, bool) {
	limit := p.capFor(a)
	if limit <= 0 {
		return 0, false
	}
	var used int64
	if u := p.usage[a.ID]; u != nil {
		u.prune(now)
		used = u.total
	}
	return clamp01(1 - float64(used)/float64(limit)), true
}

// UsageState 是一个账号最近 24 小时的用量：CappedUntil 不为零时表示已达到上限，是降回上限以下的时刻。
type UsageState struct {
	Tokens      int64
	CappedUntil time.Time
}

// UsageStatus 返回各账号最近 24 小时的用量（账号 ID → 用量，没有用量的不在表里），只读内存，供账号页轮询。
// 不在号池里的账号（停用、删除）只有用量，不判断上限。
func (p *Pool) UsageStatus(now time.Time) map[int64]UsageState {
	accounts := map[int64]*Account{}
	for _, a := range p.snapshot() {
		accounts[a.ID] = a
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[int64]UsageState{}
	for id, u := range p.usage {
		u.prune(now)
		if u.total <= 0 {
			delete(p.usage, id)
			continue
		}
		s := UsageState{Tokens: u.total}
		if a := accounts[id]; a != nil {
			if until, ok := p.usageCappedLocked(a, now); ok {
				s.CappedUntil = until
			}
		}
		out[id] = s
	}
	return out
}
