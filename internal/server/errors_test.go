package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shiceai/agy2api/internal/mockupstream"
	"github.com/shiceai/agy2api/internal/relay"
	"github.com/shiceai/agy2api/internal/store"
)

// 生成失败时客户端只拿到通用提示和请求 ID，拿不到上游地址等内部细节。
func TestGenerateFailureHidesInternalError(t *testing.T) {
	mock := mockupstream.Handler()
	// 生成接口一律断开连接，其它接口（导入账号用的控制面）照常。
	upstream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "enerateContent") {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		mock.ServeHTTP(w, r)
	})
	svc, _ := newTestServiceWith(t, upstream)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()

	resp := doReq(t, srv, http.MethodPost, "/api/admin/accounts/import", nil, `{"refresh_token":"mock-refresh-token"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("import account: status %d body %s", resp.StatusCode, readBody(resp))
	}
	resp = doReq(t, srv, http.MethodPost, "/api/admin/keys", nil, `{"name":"err-test"}`)
	var key struct {
		Secret string `json:"secret"`
	}
	decode(t, resp, &key)

	resp = doReq(t, srv, http.MethodPost, "/v1beta/models/gemini-3-pro-high:generateContent",
		map[string]string{"x-goog-api-key": key.Secret}, `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`)
	reqID := resp.Header.Get("X-Request-Id")
	body := readBody(resp)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("上游连不上应返回 503，实际 %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "request id: "+reqID) {
		t.Fatalf("错误信息应带请求 ID %s：%s", reqID, body)
	}
	for _, leak := range []string{"127.0.0.1", "v1internal", "EOF", "Post "} {
		if strings.Contains(body, leak) {
			t.Fatalf("错误信息泄露了内部细节 %q：%s", leak, body)
		}
	}
}

// fillReader 无限地读出同一个字节，拼超大请求体用，测试端不用真的分配。
type fillReader byte

func (f fillReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(f)
	}
	return len(p), nil
}

// postHuge 发一个刚好超过入站上限的请求体：head + 上限那么多个 a + tail，带 Content-Length。
func postHuge(t *testing.T, srv *httptest.Server, path string, headers map[string]string, head, tail string) *http.Response {
	t.Helper()
	body := io.MultiReader(strings.NewReader(head), io.LimitReader(fillReader('a'), inboundBodyLimit), strings.NewReader(tail))
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len(head) + inboundBodyLimit + len(tail))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("post %s: %v", path, err)
	}
	return resp
}

// 请求体超过 32 MiB 返回 413，不静默截断；生成请求另记一条用量，模型取自 Gemini 的路径或请求体前面读到的部分，
// 计数请求不记。
func TestRequestBodyTooLarge(t *testing.T) {
	svc, st := newTestService(t)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()

	var key struct {
		Secret string `json:"secret"`
	}
	decode(t, doReq(t, srv, http.MethodPost, "/api/admin/keys", nil, `{"name":"huge"}`), &key)

	const geminiHead, geminiTail = `{"contents":[{"role":"user","parts":[{"text":"`, `"}]}]}`
	cases := []struct {
		name, path, header, head, tail string
	}{
		{"Gemini 生成", "/v1beta/models/gemini-3-pro-high:streamGenerateContent", "x-goog-api-key", geminiHead, geminiTail},
		{"Gemini 计数", "/v1beta/models/gemini-3-pro-high:countTokens", "x-goog-api-key", geminiHead, geminiTail},
		{"Anthropic 生成", "/v1/messages", "x-api-key",
			`{"model":"claude-sonnet-4-5","stream":true,"messages":[{"role":"user","content":"`, `"}]}`},
		{"Anthropic 计数", "/v1/messages/count_tokens", "x-api-key",
			`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"`, `"}]}`},
		// 模型排在大段内容后面，读不到。
		{"OpenAI 生成", "/v1/chat/completions", "Authorization",
			`{"messages":[{"role":"user","content":"`, `"}],"model":"gpt-x","stream":true}`},
	}
	for _, tc := range cases {
		secret := key.Secret
		if tc.header == "Authorization" {
			secret = "Bearer " + secret
		}
		resp := postHuge(t, srv, tc.path, map[string]string{tc.header: secret}, tc.head, tc.tail)
		body := readBody(resp)
		if resp.StatusCode != http.StatusRequestEntityTooLarge || !strings.Contains(body, "request body exceeds 32 MiB") {
			t.Errorf("%s：期望 413，实际 %d %.200s", tc.name, resp.StatusCode, body)
		}
	}

	// 用量异步落库：三条生成请求各一条，计数请求不记。
	want := map[string]struct {
		model  string
		stream bool
	}{
		store.ProtocolGemini:    {"gemini-3-pro-high", true},
		store.ProtocolAnthropic: {"claude-sonnet-4-5", true},
		store.ProtocolOpenAI:    {"", false},
	}
	var recs []*store.UsageRecord
	for i := 0; i < 100; i++ {
		if recs, _ = st.RecentUsage(context.Background(), 10); len(recs) >= len(want) {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // 多记的（计数请求）也要等它落库才看得出来
	recs, _ = st.RecentUsage(context.Background(), 10)
	if len(recs) != len(want) {
		t.Fatalf("应只记 %d 条生成请求的用量，实际 %d 条：%+v", len(want), len(recs), recs)
	}
	for _, r := range recs {
		w, ok := want[r.Protocol]
		var d store.UsageDetail
		_ = json.Unmarshal(r.Detail, &d)
		if !ok || r.RequestModel != w.model || r.Stream != w.stream || r.StatusCode != http.StatusRequestEntityTooLarge ||
			r.APIKeyID == 0 || d.Error == nil || d.Error.Kind != relay.KindRequestTooLarge ||
			!strings.HasPrefix(d.Error.Message, "request body exceeds 32 MiB (32.0 MiB)") {
			t.Errorf("%s 的用量记录不对：%+v %s", r.Protocol, r, r.Detail)
		}
	}
}

// 管理端请求体超限返回 413，非法 JSON 返回 400，空请求体按 {} 处理。
func TestRequestBodyLimits(t *testing.T) {
	svc, _ := newTestService(t)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()

	resp := doReq(t, srv, http.MethodPost, "/api/admin/keys", nil, "")
	var key struct {
		Secret string `json:"secret"`
	}
	decode(t, resp, &key)
	if key.Secret == "" {
		t.Fatal("空请求体应能创建 Key")
	}

	cases := []struct {
		name    string
		path    string
		headers map[string]string
		body    string
		want    int
	}{
		{"导入账号超过 1 MiB", "/api/admin/accounts/import", nil, `{"refresh_token":"` + strings.Repeat("a", 1<<20) + `"}`, http.StatusRequestEntityTooLarge},
		{"创建 Key 非法 JSON", "/api/admin/keys", nil, `{"name":`, http.StatusBadRequest},
		{"导入账号非法 JSON", "/api/admin/accounts/import", nil, `not json`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		resp := doReq(t, srv, http.MethodPost, tc.path, tc.headers, tc.body)
		body := readBody(resp)
		if resp.StatusCode != tc.want {
			t.Errorf("%s：期望 %d，实际 %d %.200s", tc.name, tc.want, resp.StatusCode, body)
		}
	}
}

// 概览接口查库出错时返回 500，不把错误吞掉显示成 0。
func TestOverviewReportsStoreError(t *testing.T) {
	svc, st := newTestService(t)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()

	if resp := doReq(t, srv, http.MethodGet, "/api/admin/overview", nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("正常时应返回 200，实际 %d", resp.StatusCode)
	}
	st.Close()
	resp := doReq(t, srv, http.MethodGet, "/api/admin/overview", nil, "")
	body := readBody(resp)
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("查库出错时应返回 500，实际 %d %s", resp.StatusCode, body)
	}
}

// 前端用 History 模式，未匹配的路径回退到 index.html；接口路径不回退，返回 JSON 404。
func TestUnknownAPIPathsReturnJSON(t *testing.T) {
	svc, _ := newTestService(t)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()
	for _, path := range []string{"/v1beta/nope", "/v1/nope", "/api/nope"} {
		resp := doReq(t, srv, http.MethodGet, path, nil, "")
		body := readBody(resp)
		if resp.StatusCode != http.StatusNotFound || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("%s: %d %s %s", path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
	}
}
