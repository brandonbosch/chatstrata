package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestMemoryUsageReportsDuckDBAccount(t *testing.T) {
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "archive.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	m, err := s.MemoryUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Limit == "" {
		t.Fatal("memory limit is empty")
	}
	if m.Used < 0 || m.Temp < 0 {
		t.Fatalf("negative memory usage: %+v", m)
	}
	for _, tag := range m.Tags {
		if tag.Used <= 0 && tag.Temp <= 0 {
			t.Errorf("zero-usage tag kept: %+v", tag)
		}
	}
}

func TestMemoryLimitEnvCapsDuckDB(t *testing.T) {
	t.Setenv(MemoryLimitEnv, "")
	base, err := Open(context.Background(), filepath.Join(t.TempDir(), "base.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = base.Close() }()
	before, err := base.MemoryUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv(MemoryLimitEnv, "512MB")
	capped, err := Open(context.Background(), filepath.Join(t.TempDir(), "capped.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = capped.Close() }()
	after, err := capped.MemoryUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if after.Limit == before.Limit {
		t.Fatalf("memory limit unchanged at %q with %s=512MB", after.Limit, MemoryLimitEnv)
	}
}

func TestMemoryLimitWithReadOnlyConnections(t *testing.T) {
	t.Setenv(MemoryLimitEnv, "512MB")
	path := filepath.Join(t.TempDir(), "archive.duckdb")
	w, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	// The first read-only connection applies the limit and locks the shared
	// engine; the second must reuse it instead of failing on the lock.
	first, err := OpenReadOnly(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	second, err := OpenReadOnly(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()

	m, err := second.MemoryUsage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if m.Limit == "" {
		t.Fatal("memory limit is empty on a read-only connection")
	}
}

func TestMemoryLimitEnvRejectsBadValue(t *testing.T) {
	t.Setenv(MemoryLimitEnv, "nonsense")
	_, err := Open(context.Background(), filepath.Join(t.TempDir(), "archive.duckdb"))
	if err == nil || !strings.Contains(err.Error(), MemoryLimitEnv) {
		t.Fatalf("Open error = %v, want a %s error", err, MemoryLimitEnv)
	}
}
