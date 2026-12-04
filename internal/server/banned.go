package server

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/shiceai/agy2api/internal/antigravity"
	"github.com/shiceai/agy2api/internal/relay"
	"github.com/shiceai/agy2api/internal/store"
)

// 检测封禁账号是否解封（申诉通过后用）。
const (
	// recheckModel 是检测用的模型：最轻的 Flash Lite，消耗最少；账号目录里没有时按 recheckModelFor 的顺序换。
	recheckModel = "gemini-3.5-flash-lite"
	// recheckConcurrency 是同时检测的账号数。
	recheckConcurrency = 3
)

// 检测结果：unbanned 已解封并启用，banned 仍被封禁，verify 需要验证（封禁已解除，要在浏览器里完成验证，账号保持
// 停用、原因改成需要验证），failed 没检测成（没有可用的模型、额度用完、代理连不上、令牌失效等），账号保持停用。
const (
	recheckUnbanned = "unbanned"
	recheckBanned   = "banned"
	recheckVerify   = "verify"
	recheckFailed   = "failed"
)

type recheckResult struct {
	ID      int64  `json:"id"`
	Email   string `json:"email"`
	Result  string `json:"result"`
	Model   string `json:"model,omitempty"`
	Status  int    `json:"status,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Message string `json:"message,omitempty"`
	// Link 是需要验证时的验证地址。
	Link string `json:"link,omitempty"`
}

// rechecked 报告账号是否在检测范围里：因条款封禁停用的，和检测后改成需要验证的（验证完再检测就能启用）。
func rechecked(a *store.Account) bool {
	return a.Status == store.StatusDisabled &&
		(a.DisabledReason == relay.ReasonTOSViolation || a.DisabledReason == relay.ReasonValidationRequired)
}

// adminRecheckBanned 检测所有封禁或需要验证的停用账号是否已恢复：每个账号用轻量模型发一条测试消息（见 relay.Probe，
// 请求形态、代理、记用量都和账号检测一样），正常返回的启用（清掉停用原因），其余保持停用并返回原因；仍是封禁的
// 不重复告警、不暂停号池（见 relay.disableAccount）；上游改回需要验证的把原因改成需要验证。只有 2xx 算恢复，
// 429 等确认不了的按没检测成处理。每次检测都消耗少量真实额度，只由管理端手动触发。
func (s *Service) adminRecheckBanned(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	accounts, err := s.store.ListAccounts(ctx, s.enc)
	if err != nil {
		adminError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var banned []*store.Account
	for _, a := range accounts {
		if rechecked(a) {
			banned = append(banned, a)
		}
	}
	results := make([]recheckResult, len(banned))
	var wg sync.WaitGroup
	sem := make(chan struct{}, recheckConcurrency)
	for i, a := range banned {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			results[i] = s.recheckAccount(ctx, a, clientIP(r), r.UserAgent())
		}()
	}
	wg.Wait()
	unbanned := 0
	for _, res := range results {
		if res.Result == recheckUnbanned {
			unbanned++
		}
	}
	if unbanned > 0 {
		s.reloadAccounts(ctx)
	}
	slog.InfoContext(ctx, "检测封禁账号", "accounts", len(banned), "unbanned", unbanned)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// recheckAccount 检测一个封禁账号，通过时启用它（号池由调用方统一重新加载）。
func (s *Service) recheckAccount(ctx context.Context, a *store.Account, ip, ua string) recheckResult {
	out := recheckResult{ID: a.ID, Email: a.Email, Result: recheckFailed}
	out.Model = recheckModelFor(antigravity.UnmarshalModels(a.ModelsJSON))
	if out.Model == "" {
		out.Message = "模型目录里没有可检测的 Gemini Flash 模型，先同步账号"
		return out
	}
	res, err := s.relay.Probe(ctx, a.ID, relay.Request{Model: out.Model, ClientIP: ip, UserAgent: ua})
	if err != nil {
		out.Message = err.Error()
		return out
	}
	out.Status, out.Kind, out.Message = res.Status, res.Kind, res.Message
	switch {
	case res.OK:
		if err := s.store.SetAccountStatus(ctx, a.ID, store.StatusEnabled, ""); err != nil {
			out.Message = "检测通过，但启用失败：" + err.Error()
			return out
		}
		slog.InfoContext(ctx, "封禁账号已解封，已启用", "account_id", a.ID, "model", out.Model)
		out.Result, out.Message = recheckUnbanned, ""
	case res.Disabled == relay.ReasonTOSViolation:
		out.Result = recheckBanned
	case res.Kind == string(antigravity.KindValidationRequired):
		// 封禁已解除、要先验证：账号还不能用，保持停用，原因改成需要验证（已经是的不动），不发封禁告警
		if _, err := s.store.DisableAccount(ctx, a.ID, relay.ReasonValidationRequired); err != nil {
			out.Message = "需要验证，但更新停用原因失败：" + err.Error()
			return out
		}
		if a.DisabledReason != relay.ReasonValidationRequired {
			slog.InfoContext(ctx, "封禁账号改为需要验证", "account_id", a.ID)
		}
		out.Result, out.Link = recheckVerify, res.Link
	case res.Disabled != "":
		// 如令牌失效：账号已按新原因停用
		out.Message = res.Disabled
	}
	return out
}

// recheckModelFor 从账号的模型目录里选检测用的模型：先 recheckModel，再任一 Flash Lite、gemini-3-flash、
// 任一 Gemini Flash；都没有时返回空。上游的占位条目（ID 带 disabled）不选。
func recheckModelFor(catalog []antigravity.ModelInfo) string {
	var ids []string
	for _, m := range catalog {
		if !strings.Contains(m.ID, "disabled") {
			ids = append(ids, m.ID)
		}
	}
	pick := func(match func(string) bool) string {
		for _, id := range ids {
			if match(id) {
				return id
			}
		}
		return ""
	}
	for _, match := range []func(string) bool{
		func(id string) bool { return id == recheckModel },
		func(id string) bool { return strings.HasPrefix(id, "gemini") && strings.Contains(id, "flash-lite") },
		func(id string) bool { return id == "gemini-3-flash" },
		func(id string) bool { return strings.HasPrefix(id, "gemini") && strings.Contains(id, "flash") },
	} {
		if id := pick(match); id != "" {
			return id
		}
	}
	return ""
}
