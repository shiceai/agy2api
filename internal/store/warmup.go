package store

import (
	"context"
	"database/sql"
)

// AccountWarmup 是一个账号要写入的养号状态，含义见 Account 的 Warmup* 字段。
type AccountWarmup struct {
	ID        int64
	Status    string
	StartedAt int64
	Config    string
}

// SetAccountWarmups 在一个事务里写入若干账号的养号状态，不存在的账号跳过。
func (s *Store) SetAccountWarmups(ctx context.Context, ws ...AccountWarmup) error {
	if len(ws) == 0 {
		return nil
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx,
		`UPDATE accounts SET warmup_status=?, warmup_started_at=?, warmup_config=?, updated_at=? WHERE id=?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	now := nowMs()
	for _, w := range ws {
		if _, err := stmt.ExecContext(ctx, w.Status, w.StartedAt, w.Config, now, w.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// BanSample 是一个因条款封禁停用的账号：导入时间、第一次被上游以条款封禁拒绝的时间（Unix 毫秒，用量记录里找不到时为 0，
// 比如记录已经清理），以及是否登记过养号。
type BanSample struct {
	AccountID int64
	CreatedAt int64
	BannedAt  int64
	Warmed    bool
}

// BanSamples 返回停用原因是 reason 的账号的封号样本，kind 是用量记录里条款封禁的失败分类（detail_json 的 error.kind）。
// 只在管理端统计封号时长时用。
func (s *Store) BanSamples(ctx context.Context, reason, kind string) ([]BanSample, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT a.id, a.created_at, a.warmup_status != '',
		       (SELECT MIN(u.created_at) FROM usage_records u
		        WHERE u.account_id = a.id AND u.status_code = 403 AND json_valid(u.detail_json)
		          AND json_extract(u.detail_json, '$.error.kind') = ?)
		FROM accounts a WHERE a.status = ? AND a.disabled_reason = ? ORDER BY a.id`,
		kind, StatusDisabled, reason)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BanSample
	for rows.Next() {
		var b BanSample
		var banned sql.NullInt64
		if err := rows.Scan(&b.AccountID, &b.CreatedAt, &b.Warmed, &banned); err != nil {
			return nil, err
		}
		b.BannedAt = banned.Int64
		out = append(out, b)
	}
	return out, rows.Err()
}
