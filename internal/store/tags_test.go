package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

// 标签：整体替换保留顺序；批量加不分大小写去重、超过上限时整体不加；批量去不分大小写；删账号连带删标签。
func TestAccountTags(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	enc := fakeEncryptor{}
	a := &Account{Email: "a@example.com", RefreshToken: "rt"}
	b := &Account{Email: "b@example.com", RefreshToken: "rt"}
	for _, x := range []*Account{a, b} {
		if err := s.CreateAccount(ctx, enc, x); err != nil {
			t.Fatal(err)
		}
	}
	tags := func(id int64) []string {
		t.Helper()
		got, err := s.GetAccount(ctx, enc, id)
		if err != nil {
			t.Fatal(err)
		}
		return got.Tags
	}
	if got := tags(a.ID); got == nil || len(got) != 0 {
		t.Fatalf("没有标签时应为空切片，实际 %#v", got)
	}

	if err := s.SetAccountTags(ctx, a.ID, []string{"批次3", "Pro", "美国"}); err != nil {
		t.Fatal(err)
	}
	if got := tags(a.ID); !reflect.DeepEqual(got, []string{"批次3", "Pro", "美国"}) {
		t.Fatalf("应按添加先后读回，实际 %v", got)
	}
	if err := s.SetAccountTags(ctx, 999, []string{"x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("账号不存在应返回 ErrNotFound，实际 %v", err)
	}

	if err := s.AddAccountsTags(ctx, []int64{a.ID, b.ID}, []string{"pro", "家庭"}); err != nil {
		t.Fatal(err)
	}
	if got := tags(a.ID); !reflect.DeepEqual(got, []string{"批次3", "Pro", "美国", "家庭"}) {
		t.Fatalf("已有的标签（不分大小写）不重复加，实际 %v", got)
	}
	if got := tags(b.ID); !reflect.DeepEqual(got, []string{"pro", "家庭"}) {
		t.Fatalf("b 应加上两个标签，实际 %v", got)
	}

	many := make([]string, AccountTagsMax-1)
	for i := range many {
		many[i] = fmt.Sprintf("t%d", i)
	}
	if err := s.AddAccountsTags(ctx, []int64{a.ID, b.ID}, many); !errors.Is(err, ErrTooManyTags) {
		t.Fatalf("a 加完超过上限应返回 ErrTooManyTags，实际 %v", err)
	}
	if got := tags(b.ID); len(got) != 2 {
		t.Fatalf("超过上限时整体不加（b 也不加），实际 %v", got)
	}

	if err := s.RemoveAccountsTags(ctx, []int64{a.ID, b.ID}, []string{"PRO", "没有的"}); err != nil {
		t.Fatal(err)
	}
	if got := tags(a.ID); !reflect.DeepEqual(got, []string{"批次3", "美国", "家庭"}) {
		t.Fatalf("去标签不分大小写，实际 %v", got)
	}
	if err := s.DeleteAccount(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, s, fmt.Sprintf(`SELECT count(*) FROM account_tags WHERE account_id=%d`, a.ID)); n != 0 {
		t.Fatalf("删账号后标签应连带删除，还剩 %d 条", n)
	}
}
