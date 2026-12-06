package relay

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shiceai/agy2api/internal/logx"
	"github.com/shiceai/agy2api/internal/pool"
)

// 单号用量上限：上游调用完成后计入账号最近 24 小时的用量；达到上限的账号不再选，都达到时回 429（Retry-After 是最早
// 降回上限以下的时间），用量详情写明是上限挡住的。
func TestTokenCap(t *testing.T) {
	e := newEnv(t, "a", "b")
	p := e.relay.Policy()
	p.TokenCap = pool.TierTokenCap{Free: 100_000, Pro: 100_000, Ultra: 100_000}
	e.relay.SetPolicy(p)

	status, _, rt, err := e.generate("m1", false)
	if err != nil || status != http.StatusOK {
		t.Fatalf("应成功：%d %v", status, err)
	}
	if got := e.relay.UsageStatus()[e.ids[rt]].Tokens; got != 5 {
		t.Fatalf("上游报的 5 个 token 应计入 %s 的用量：%d", rt, got)
	}

	e.relay.pool.NoteUsage(e.ids["a"], 100_000, time.Now())
	if got := e.servedBy("m1", 3); got["b"] != 3 {
		t.Fatalf("a 达到上限后应只用 b：%v", got)
	}

	e.relay.pool.NoteUsage(e.ids["b"], 100_000, time.Now())
	_, err = e.relay.Generate(logx.WithRequestID(context.Background(), "r-cap"), Request{Model: "m1", Body: map[string]any{}})
	re := relayError(t, err)
	if re.Status != http.StatusTooManyRequests || re.RetryAfter < 23*time.Hour {
		t.Fatalf("都达到上限时应回 429，Retry-After 约 24 小时：%d %v", re.Status, re.RetryAfter)
	}
	_, d := e.usageByRequest("r-cap")
	if d.Error == nil || d.Error.Kind != KindNoAccount || !strings.Contains(d.Error.Message, "2 个账号") {
		t.Fatalf("用量详情应写明两个账号达到上限：%+v", d.Error)
	}
}
