package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// 标签接口：账号设置整体替换（去空白、不分大小写去重），批量加、去；超长、超过上限、批量时没给标签返回 400。
func TestAccountTagsAdmin(t *testing.T) {
	svc, _ := newTestService(t)
	srv := httptest.NewServer(svc.Router())
	defer srv.Close()
	importAndKey(t, srv)

	type view struct {
		Accounts []struct {
			ID   int64    `json:"id"`
			Tags []string `json:"tags"`
		} `json:"accounts"`
	}
	current := func() (int64, []string) {
		var v view
		decode(t, doReq(t, srv, http.MethodGet, "/api/admin/accounts", nil, ""), &v)
		return v.Accounts[0].ID, v.Accounts[0].Tags
	}
	id, tags := current()
	if tags == nil || len(tags) != 0 {
		t.Fatalf("没有标签时应为 []，实际 %#v", tags)
	}
	settings := fmt.Sprintf("/api/admin/accounts/%d/settings", id)
	if resp := doReq(t, srv, http.MethodPut, settings, nil, `{"tags":[" 美国 ","Pro","pro",""]}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("设置标签：%d %s", resp.StatusCode, readBody(resp))
	}
	if _, tags := current(); !reflect.DeepEqual(tags, []string{"美国", "Pro"}) {
		t.Fatalf("标签应去空白、去重，实际 %v", tags)
	}
	long := strings.Repeat("长", tagMax+1)
	if resp := doReq(t, srv, http.MethodPut, settings, nil, `{"tags":["`+long+`"]}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("超长标签应返回 400，实际 %d", resp.StatusCode)
	}

	batch := func(body string) *http.Response {
		return doReq(t, srv, http.MethodPost, "/api/admin/accounts/batch", nil, body)
	}
	if resp := batch(fmt.Sprintf(`{"action":"add_tags","ids":[%d],"tags":["家庭","PRO"]}`, id)); resp.StatusCode != http.StatusOK {
		t.Fatalf("批量加标签：%d %s", resp.StatusCode, readBody(resp))
	}
	if _, tags := current(); !reflect.DeepEqual(tags, []string{"美国", "Pro", "家庭"}) {
		t.Fatalf("批量加标签后：%v", tags)
	}
	many := `"t1","t2","t3","t4","t5","t6","t7","t8"`
	if resp := batch(fmt.Sprintf(`{"action":"add_tags","ids":[%d],"tags":[%s]}`, id, many)); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("加完超过上限应返回 400，实际 %d", resp.StatusCode)
	}
	if resp := batch(fmt.Sprintf(`{"action":"remove_tags","ids":[%d],"tags":[" "]}`, id)); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("没给标签应返回 400，实际 %d", resp.StatusCode)
	}
	if resp := batch(fmt.Sprintf(`{"action":"remove_tags","ids":[%d],"tags":["美国"]}`, id)); resp.StatusCode != http.StatusOK {
		t.Fatalf("批量去标签：%d", resp.StatusCode)
	}
	if _, tags := current(); !reflect.DeepEqual(tags, []string{"Pro", "家庭"}) {
		t.Fatalf("批量去标签后：%v", tags)
	}
}
