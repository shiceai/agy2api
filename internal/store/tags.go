package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// 账号标签（Account.Tags）：只用来筛选、批量勾选和备注，不影响调度。同一账号的标签不分大小写不重复，按添加先后排。

// AccountTagsMax 是一个账号最多的标签数。
const AccountTagsMax = 10

// ErrTooManyTags 表示加标签后有账号的标签超过 AccountTagsMax 个。
var ErrTooManyTags = errors.New("store: too many tags")

// SetAccountTags 把账号的标签整体换成 tags（调用方已去重、校验），账号不存在时返回 ErrNotFound。
func (s *Store) SetAccountTags(ctx context.Context, id int64, tags []string) error {
	if len(tags) > AccountTagsMax {
		return ErrTooManyTags
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE accounts SET updated_at=? WHERE id=?`, nowMs(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM account_tags WHERE account_id=?`, id); err != nil {
		return err
	}
	if err := insertTags(ctx, tx, []int64{id}, tags); err != nil {
		return err
	}
	return tx.Commit()
}

// AddAccountsTags 给若干账号加上 tags（已有的不重复加）。加完有账号超过 AccountTagsMax 个时整体不加，返回 ErrTooManyTags。
func (s *Store) AddAccountsTags(ctx context.Context, ids []int64, tags []string) error {
	if len(ids) == 0 || len(tags) == 0 {
		return nil
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertTags(ctx, tx, ids, tags); err != nil {
		return err
	}
	in, args := idList(ids)
	var over bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM account_tags WHERE account_id IN (`+in+`)
		GROUP BY account_id HAVING count(*) > ?)`, append(args, AccountTagsMax)...).Scan(&over)
	if err != nil {
		return err
	}
	if over {
		return ErrTooManyTags
	}
	return tx.Commit()
}

// RemoveAccountsTags 从若干账号去掉 tags（不分大小写），没有的忽略。
func (s *Store) RemoveAccountsTags(ctx context.Context, ids []int64, tags []string) error {
	if len(ids) == 0 || len(tags) == 0 {
		return nil
	}
	in, args := idList(ids)
	tagIn, tagArgs := placeholders(tags)
	_, err := s.execCtx(ctx, `DELETE FROM account_tags WHERE account_id IN (`+in+`) AND tag IN (`+tagIn+`)`, append(args, tagArgs...)...)
	return err
}

// insertTags 给账号逐个加标签，已有的（不分大小写）跳过；不存在的账号跳过（外键挡住前先用 SELECT 过滤）。
func insertTags(ctx context.Context, tx *sql.Tx, ids []int64, tags []string) error {
	for _, id := range ids {
		for _, tag := range tags {
			if _, err := tx.ExecContext(ctx, `INSERT INTO account_tags (account_id, tag) SELECT id, ? FROM accounts WHERE id=?
				ON CONFLICT DO NOTHING`, tag, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// placeholders 返回 IN 子句的占位符和参数。
func placeholders(values []string) (string, []any) {
	args := make([]any, len(values))
	for i, v := range values {
		args[i] = v
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(values)), ","), args
}
