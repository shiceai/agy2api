package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 隐藏的模型：下游获取模型列表时不列（Gemini、Anthropic 格式都按规则过滤，完整模型名和 * 通配都行，不分大小写），
// 按名字查单个模型、调用照样能用；规则里有空格时 400；设置重启后从库加载；管理端拿到不受规则影响的对外模型。
func TestHiddenModels(t *testing.T) {
	svc, st := newTestService(t)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()
	auth := importAndKey(t, srv)

	geminiNames := func(srv *httptest.Server) []string {
		t.Helper()
		var list struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		decode(t, doReq(t, srv, http.MethodGet, "/v1beta/models", auth, ""), &list)
		var out []string
		for _, m := range list.Models {
			out = append(out, strings.TrimPrefix(m.Name, "models/"))
		}
		return out
	}
	has := func(names []string, id string) bool {
		for _, n := range names {
			if n == id {
				return true
			}
		}
		return false
	}
	if got := geminiNames(srv); !has(got, "gemini-3-pro") || !has(got, "gemini-3-flash-high") {
		t.Fatalf("默认应列出全部对外模型：%v", got)
	}

	put := func(hidden string) *http.Response {
		raw, _ := json.Marshal(modelListView{Hidden: hidden})
		return doReq(t, srv, http.MethodPut, "/api/admin/settings/model-list", nil, string(raw))
	}
	if resp := put("# 不列 Pro\nGemini-3-Pro\n"); resp.StatusCode != http.StatusOK {
		t.Fatalf("保存规则：%d %s", resp.StatusCode, readBody(resp))
	}
	if got := geminiNames(srv); has(got, "gemini-3-pro") || !has(got, "gemini-3-flash-high") {
		t.Fatalf("完整模型名（不分大小写）只隐藏这一个：%v", got)
	}
	anthropicAuth := map[string]string{"x-api-key": auth["x-goog-api-key"], "anthropic-version": "2023-06-01"}
	anthropicList := readBody(doReq(t, srv, http.MethodGet, "/v1/models", anthropicAuth, ""))
	if strings.Contains(anthropicList, `"gemini-3-pro"`) || !strings.Contains(anthropicList, "gemini-3-flash-high") {
		t.Fatalf("Anthropic 格式的列表也应按规则过滤：%s", anthropicList)
	}
	if resp := doReq(t, srv, http.MethodGet, "/v1beta/models/gemini-3-pro", auth, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("隐藏的模型按名字查应照样返回，实际 %d", resp.StatusCode)
	}
	body := `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
	if resp := doReq(t, srv, http.MethodPost, "/v1beta/models/gemini-3-pro:generateContent", auth, body); resp.StatusCode != http.StatusOK {
		t.Fatalf("隐藏的模型应照样能调用，实际 %d %s", resp.StatusCode, readBody(resp))
	}

	if resp := put("gemini-*"); resp.StatusCode != http.StatusOK {
		t.Fatalf("保存通配规则：%d", resp.StatusCode)
	}
	if got := geminiNames(srv); len(got) != 0 {
		t.Fatalf("gemini-* 应隐藏全部：%v", got)
	}
	var view struct {
		Settings modelListView     `json:"settings"`
		Models   []publicModelView `json:"models"`
	}
	decode(t, doReq(t, srv, http.MethodGet, "/api/admin/settings/model-list", nil, ""), &view)
	if view.Settings.Hidden != "gemini-*" || len(view.Models) != 2 {
		t.Fatalf("管理端应拿到规则和不受规则影响的对外模型：%+v", view)
	}
	if resp := put("claude opus"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("规则里有空格应返回 400，实际 %d", resp.StatusCode)
	}

	// 新服务（相当于重启）从库加载规则。
	other, err := NewService(context.Background(), svc.cfg, st, svc.enc)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(context.Background())
	if !other.hidden.hides("gemini-3-flash-high") || other.hidden.hides("claude-opus-5-5") {
		t.Fatal("重启后应从库加载隐藏规则")
	}
}

// 列出自定义别名：默认关；打开后不带 * 的、能用的别名排在真实模型后面（保留大小写，显示名就是别名），
// 和真实模型重名、被前面的规则抢先、带日期后缀不生效、目标不存在、通配的都不列；号池本来就认的名字（带 [1m]）不走规则
// 也能用，照样列出，目标是它实际对应的模型，同名的只列一次；Key 的"允许的模型"按对应的模型判断；
// 隐藏规则对别名同样生效；管理端拿到能列出的别名；设置重启后从库加载。
func TestListAliases(t *testing.T) {
	svc, st := newTestService(t)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()
	auth := importAndKey(t, srv)

	rules := strings.Join([]string{
		"My-Pro => gemini-3-pro",
		"gemini-3-flash-high => gemini-3-pro", // 和真实模型重名：用的是真实模型
		"ghost => gemini-9-ultra",             // 目标不存在
		"fast-* => gemini-3-flash-high",       // 通配
		"flash => gemini-3-flash-high",
		"my-pro => gemini-3-flash-high",           // 被第一条抢先
		"old-20250101 => gemini-3-pro",            // 日期后缀会被去掉，这条匹配不到
		"gemini-3-pro[1m] => gemini-3-flash-high", // 号池本来就认（去掉 [1m] 是 gemini-3-pro），规则用不上
		"Gemini-3-Pro[1M] => gemini-3-flash-high", // 同一个名字，只列一次
	}, "\n")
	raw, _ := json.Marshal(modelAliasView{UsePresets: true, Rules: rules})
	if resp := doReq(t, srv, http.MethodPut, "/api/admin/settings/model-aliases", nil, string(raw)); resp.StatusCode != http.StatusOK {
		t.Fatalf("保存别名：%d %s", resp.StatusCode, readBody(resp))
	}
	putList := func(v modelListView) {
		t.Helper()
		raw, _ := json.Marshal(v)
		if resp := doReq(t, srv, http.MethodPut, "/api/admin/settings/model-list", nil, string(raw)); resp.StatusCode != http.StatusOK {
			t.Fatalf("保存模型列表：%d %s", resp.StatusCode, readBody(resp))
		}
	}
	type record struct {
		Name        string `json:"name"`
		DisplayName string `json:"displayName"`
	}
	gemini := func(auth map[string]string) (names []string, display map[string]string) {
		t.Helper()
		var list struct {
			Models []record `json:"models"`
		}
		decode(t, doReq(t, srv, http.MethodGet, "/v1beta/models", auth, ""), &list)
		display = map[string]string{}
		for _, m := range list.Models {
			id := strings.TrimPrefix(m.Name, "models/")
			names = append(names, id)
			display[id] = m.DisplayName
		}
		return names, display
	}

	if got, _ := gemini(auth); strings.Contains(strings.Join(got, ","), "My-Pro") {
		t.Fatalf("默认不列别名：%v", got)
	}

	putList(modelListView{ListAliases: true})
	got, display := gemini(auth)
	if joined := strings.Join(got, ","); joined != "gemini-3-flash-high,gemini-3-pro,My-Pro,flash,gemini-3-pro[1m]" {
		t.Fatalf("应只在真实模型后面列出能用的别名：%s", joined)
	}
	if display["My-Pro"] != "My-Pro" {
		t.Fatalf("别名的显示名应是别名本身：%q", display["My-Pro"])
	}
	anthropicAuth := map[string]string{"x-api-key": auth["x-goog-api-key"], "anthropic-version": "2023-06-01"}
	if body := readBody(doReq(t, srv, http.MethodGet, "/v1/models", anthropicAuth, "")); !strings.Contains(body, `"My-Pro"`) {
		t.Fatalf("Anthropic 格式的列表也应列出别名：%s", body)
	}

	// Key 只允许 gemini-3-flash-high：目标是它的别名列出，目标是 gemini-3-pro 的不列（gemini-3-pro[1m] 规则写的是
	// gemini-3-flash-high，但实际对应 gemini-3-pro，按实际的判断）。
	var limited struct {
		Secret string `json:"secret"`
	}
	decode(t, doReq(t, srv, http.MethodPost, "/api/admin/keys", nil, `{"name":"flash-only","allowed_models":["gemini-3-flash-high"]}`), &limited)
	if got, _ := gemini(map[string]string{"x-goog-api-key": limited.Secret}); strings.Join(got, ",") != "gemini-3-flash-high,flash" {
		t.Fatalf("Key 的允许模型应按别名的目标判断：%v", got)
	}

	putList(modelListView{Hidden: "FLASH", ListAliases: true})
	if got, _ := gemini(auth); strings.Join(got, ",") != "gemini-3-flash-high,gemini-3-pro,My-Pro,gemini-3-pro[1m]" {
		t.Fatalf("隐藏规则应对别名生效：%v", got)
	}

	var view struct {
		Settings modelListView `json:"settings"`
		Aliases  []listedAlias `json:"aliases"`
	}
	decode(t, doReq(t, srv, http.MethodGet, "/api/admin/settings/model-list", nil, ""), &view)
	if !view.Settings.ListAliases || len(view.Aliases) != 3 || view.Aliases[0] != (listedAlias{ID: "My-Pro", Target: "gemini-3-pro"}) ||
		view.Aliases[1] != (listedAlias{ID: "flash", Target: "gemini-3-flash-high"}) ||
		view.Aliases[2] != (listedAlias{ID: "gemini-3-pro[1m]", Target: "gemini-3-pro"}) {
		t.Fatalf("管理端应拿到开关和能列出的别名（不管隐藏规则）：%+v", view)
	}

	other, err := NewService(context.Background(), svc.cfg, st, svc.enc)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(context.Background())
	if !other.listAliases.Load() {
		t.Fatal("重启后应从库加载列出别名的开关")
	}
}
