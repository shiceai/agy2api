package store

import (
	"context"
	"testing"
	"time"

	"github.com/shiceai/agy2api/ddl"
)

// 升级时号龄不足 3 天的启用账号接着养号（起点取导入时间、参数用默认值），更老的和停用的不动；已登记过的不改。
func TestMigrationWarmsYoungAccounts(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	enc := fakeEncryptor{}
	now := time.Now().UnixMilli()
	day := 24 * time.Hour.Milliseconds()
	ids := map[string]int64{}
	for name, created := range map[string]int64{"young": now - day, "old": now - 5*day, "disabled": now - day, "enrolled": now - day} {
		a := &Account{Email: name + "@example.com", RefreshToken: "rt"}
		if name == "disabled" {
			a.Status = StatusDisabled
		}
		if err := s.CreateAccount(ctx, enc, a); err != nil {
			t.Fatal(err)
		}
		if _, err := s.execCtx(ctx, `UPDATE accounts SET created_at=? WHERE id=?`, created, a.ID); err != nil {
			t.Fatal(err)
		}
		ids[name] = a.ID
	}
	if err := s.SetAccountWarmups(ctx, AccountWarmup{ID: ids["enrolled"], Status: "cancelled", StartedAt: 42, Config: "{}"}); err != nil {
		t.Fatal(err)
	}
	sqlText, err := ddl.FS.ReadFile("20261207_002_warmup_young_accounts.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.execCtx(ctx, string(sqlText)); err != nil {
		t.Fatal(err)
	}

	got := map[string]*Account{}
	for name, id := range ids {
		if got[name], err = s.GetAccount(ctx, enc, id); err != nil {
			t.Fatal(err)
		}
	}
	if a := got["young"]; a.WarmupStatus != "warming" || a.WarmupStartedAt != now-day || a.WarmupConfig == "" {
		t.Fatalf("号龄 1 天的启用账号应从导入时间起养号：%+v", a)
	}
	for _, name := range []string{"old", "disabled"} {
		if a := got[name]; a.WarmupStatus != "" {
			t.Errorf("%s 账号不应登记养号：%q", name, a.WarmupStatus)
		}
	}
	if a := got["enrolled"]; a.WarmupStatus != "cancelled" || a.WarmupStartedAt != 42 {
		t.Fatalf("已登记过养号的账号不应被改：%+v", a)
	}
}

// 封号样本：只取因条款封禁停用的账号，被封时间取第一次条款封禁 403 的用量记录，找不到时为 0。
func TestBanSamples(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	enc := fakeEncryptor{}
	const reason = "条款封禁"
	ids := map[string]int64{}
	for _, name := range []string{"banned", "banned-purged", "other"} {
		a := &Account{Email: name + "@example.com", RefreshToken: "rt", Status: StatusDisabled, DisabledReason: reason}
		if name == "other" {
			a.DisabledReason = "手动停用"
		}
		if err := s.CreateAccount(ctx, enc, a); err != nil {
			t.Fatal(err)
		}
		ids[name] = a.ID
	}
	if err := s.SetAccountWarmups(ctx, AccountWarmup{ID: ids["banned"], Status: "warming", StartedAt: 1}); err != nil {
		t.Fatal(err)
	}
	tos := `{"error":{"kind":"tos_violation"}}`
	if err := s.InsertUsage(ctx,
		&UsageRecord{RequestID: "r1", AccountID: ids["banned"], StatusCode: 403, CreatedAt: 3000, Detail: []byte(tos)},
		&UsageRecord{RequestID: "r2", AccountID: ids["banned"], StatusCode: 403, CreatedAt: 2000, Detail: []byte(tos)},
		&UsageRecord{RequestID: "r3", AccountID: ids["banned"], StatusCode: 429, CreatedAt: 1000, Detail: []byte(`{"error":{"kind":"rate_limit"}}`)},
	); err != nil {
		t.Fatal(err)
	}
	got, err := s.BanSamples(ctx, reason, "tos_violation")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].AccountID != ids["banned"] || got[0].BannedAt != 2000 || !got[0].Warmed ||
		got[1].AccountID != ids["banned-purged"] || got[1].BannedAt != 0 || got[1].Warmed {
		t.Fatalf("封号样本不对：%+v", got)
	}
}
