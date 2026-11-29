package store

import (
	"context"
	"fmt"
	"testing"
)

func TestTableStats(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	kv := map[string]string{}
	for i := range 300 {
		kv[fmt.Sprintf("k%03d", i)] = "value"
	}
	if err := s.SetSettings(ctx, kv); err != nil {
		t.Fatal(err)
	}
	stats, err := s.TableStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var settings *TableStat
	for i := range stats {
		if stats[i].Name == "settings" {
			settings = &stats[i]
		}
		if i > 0 && stats[i].Bytes+stats[i].IndexBytes > stats[i-1].Bytes+stats[i-1].IndexBytes {
			t.Fatalf("not sorted by size: %+v", stats)
		}
	}
	if settings == nil || settings.Rows != 300 || settings.Bytes == 0 {
		t.Fatalf("settings: %+v", settings)
	}
	// usage_records 有索引，索引的占用算在表上，条数不算索引的单元。
	var usage *TableStat
	for i := range stats {
		if stats[i].Name == "usage_records" {
			usage = &stats[i]
		}
	}
	if usage == nil || usage.Rows != 0 || usage.IndexBytes == 0 {
		t.Fatalf("usage_records: %+v", usage)
	}
	p, err := s.Pages(ctx)
	if err != nil || p.PageSize == 0 || p.PageCount == 0 {
		t.Fatalf("pages: %+v %v", p, err)
	}
}
