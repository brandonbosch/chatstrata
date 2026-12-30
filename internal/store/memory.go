package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
)

// MemoryLimitEnv caps DuckDB's own memory use, for example
// CHATSTRATA_DUCKDB_MEMORY_LIMIT=2GB. Without it read-only connections use
// readMemoryLimit and writers DuckDB's default of about 80% of physical memory.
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

// Read-only connections serve agents' ad hoc SQL, often from several MCP
// servers at once, and DuckDB's defaults let one query take most of the
// machine. Large operators spill to disk past the limit. Few threads matter as
// much as the limit: each one pins buffers that can't be spilled, and with
// more of them a large join fails instead of spilling (ADR 0013).
const (
	readMemoryLimit = "1GB"
	readThreads     = 2
	readSpillLimit  = "10GB"
)

// applyReadLimits bounds a read-only engine before its settings are locked.
func (s *Store) applyReadLimits(ctx context.Context) error {
	settings := []string{
		fmt.Sprintf("SET threads = %d", readThreads),
		// Keeping row order for queries that don't ask for one buffers whole
		// results, which can exhaust the limit without being able to spill.
		"SET preserve_insertion_order = false",
		// DuckDB's default is one directory per archive, which concurrent
		// processes would share. It is created on first use and removed on
		// close, and holds the same data as the archive beside it.
		"SET temp_directory = " + sqlString(fmt.Sprintf("%s.tmp-%d", s.Path, os.Getpid())),
		"SET max_temp_directory_size = " + sqlString(readSpillLimit),
	}
	if strings.TrimSpace(os.Getenv(MemoryLimitEnv)) == "" {
		settings = append(settings, "SET memory_limit = "+sqlString(readMemoryLimit))
	}
	for _, setting := range settings {
		if _, err := s.conn.ExecContext(ctx, setting); err != nil {
			return fmt.Errorf("limit archive query resources: %w", err)
		}
	}
	return nil
}
