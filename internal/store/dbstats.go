package store

import (
	"context"
	"sort"
)

// 运维页用的库文件统计：读一次探测响应，按表统计占用（dbstat 虚拟表，modernc 的 SQLite 编译时带了它）。

// Ping 在读连接上执行一条最简单的查询，确认库能读。
func (s *Store) Ping(ctx context.Context) error {
	var n int
	return s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_schema`).Scan(&n)
}

// PageStats 是库文件的页统计：页大小、总页数、空闲页数（删数据后空出来、还没被复用的页，整理数据库能回收）。
type PageStats struct {
	PageSize  int64 `json:"page_size"`
	PageCount int64 `json:"page_count"`
	FreePages int64 `json:"free_pages"`
}

// Pages 读库文件的页统计。
func (s *Store) Pages(ctx context.Context) (PageStats, error) {
	var p PageStats
	for _, q := range []struct {
		pragma string
		dst    *int64
	}{{"page_size", &p.PageSize}, {"page_count", &p.PageCount}, {"freelist_count", &p.FreePages}} {
		if err := s.reader.QueryRowContext(ctx, "PRAGMA "+q.pragma).Scan(q.dst); err != nil {
			return PageStats{}, err
		}
	}
	return p, nil
}

// TableStat 是一张表在库文件里的占用：条数、表本身（含溢出页）和它的索引各占多少字节。
type TableStat struct {
	Name       string `json:"name"`
	Rows       int64  `json:"rows"`
	Bytes      int64  `json:"bytes"`
	IndexBytes int64  `json:"index_bytes"`
}

// TableStats 按表统计占用，按总占用从大到小排。要扫一遍整个库文件（库大时要几秒），调用方自己缓存结果；
// 走读连接，不挡写入。条数是表的叶子页里的单元数，不用 COUNT(*)，同一遍扫描就能得到。
func (s *Store) TableStats(ctx context.Context) ([]TableStat, error) {
	rows, err := s.reader.QueryContext(ctx, `
		SELECT m.tbl_name, m.type, SUM(d.pgsize), SUM(CASE WHEN d.pagetype = 'leaf' THEN d.ncell ELSE 0 END)
		FROM dbstat AS d JOIN sqlite_schema AS m ON m.name = d.name
		GROUP BY d.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byName := map[string]*TableStat{}
	for rows.Next() {
		var table, typ string
		var bytes, cells int64
		if err := rows.Scan(&table, &typ, &bytes, &cells); err != nil {
			return nil, err
		}
		t := byName[table]
		if t == nil {
			t = &TableStat{Name: table}
			byName[table] = t
		}
		if typ == "index" {
			t.IndexBytes += bytes
		} else {
			t.Bytes += bytes
			t.Rows += cells
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]TableStat, 0, len(byName))
	for _, t := range byName {
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].Bytes+out[i].IndexBytes, out[j].Bytes+out[j].IndexBytes
		if a != b {
			return a > b
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}
