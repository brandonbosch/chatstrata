package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
)

// MemoryLimitEnv caps DuckDB's own memory use, for example
// CHATSTRATA_DUCKDB_MEMORY_LIMIT=2GB. Without it DuckDB uses its default of
// about 80% of physical memory.
const MemoryLimitEnv = "CHATSTRATA_DUCKDB_MEMORY_LIMIT"

// MemoryTag is one of DuckDB's own memory tags from duckdb_memory().
type MemoryTag struct {
	Name string
	Used int64
	Temp int64
}

// MemoryUsage is DuckDB's account of its memory. Limit is the configured
// memory_limit, which DuckDB applies to its buffer manager and operators.
type MemoryUsage struct {
	Limit string
	Used  int64
	Temp  int64
	Tags  []MemoryTag
}

// MemoryUsage reports DuckDB's memory limit and its usage by tag. It is a
// read-only query, so it works on the archive connection and on a read-only
// connection alike.
func (s *Store) MemoryUsage(ctx context.Context) (MemoryUsage, error) {
	var m MemoryUsage
	if err := s.conn.QueryRowContext(ctx, `SELECT current_setting('memory_limit')`).Scan(&m.Limit); err != nil {
		return m, fmt.Errorf("read duckdb memory limit: %w", err)
	}
	rows, err := s.conn.QueryContext(ctx, `
		SELECT tag, memory_usage_bytes, temporary_storage_bytes
		FROM duckdb_memory()
		ORDER BY memory_usage_bytes DESC`)
	if err != nil {
		return m, fmt.Errorf("read duckdb memory usage: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t MemoryTag
		if err := rows.Scan(&t.Name, &t.Used, &t.Temp); err != nil {
			return m, fmt.Errorf("read duckdb memory tag: %w", err)
		}
		m.Used += t.Used
		m.Temp += t.Temp
		if t.Used > 0 || t.Temp > 0 {
			m.Tags = append(m.Tags, t)
		}
	}
	return m, rows.Err()
}

// applyMemoryLimit applies MemoryLimitEnv before a read-only engine can be
// locked. A shared read-only engine may already be locked by an earlier
// connection; the process-wide setting is then already in force.
func applyMemoryLimit(ctx context.Context, conn *sql.Conn) error {
	limit := strings.TrimSpace(os.Getenv(MemoryLimitEnv))
	if limit == "" {
		return nil
	}
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT current_setting('lock_configuration')`).Scan(&locked); err != nil {
		return fmt.Errorf("check duckdb configuration lock: %w", err)
	}
	if locked {
		return nil
	}
	if _, err := conn.ExecContext(ctx, `SET memory_limit = `+sqlString(limit)); err != nil {
		return fmt.Errorf("set %s=%s: %w", MemoryLimitEnv, limit, err)
	}
	return nil
}
