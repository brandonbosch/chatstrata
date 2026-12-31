package store

import (
	"context"
	"fmt"
	"strings"
)

// RebuildSearch rebuilds the full-text index from the stored text. The
// triggers keep it current; this is for repair.
func (s *Store) RebuildSearch(ctx context.Context) error {
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO search_index(search_index) VALUES ('rebuild')`); err != nil {
		return fmt.Errorf("rebuild the search index: %w", err)
	}
	return nil
}

// Analyze gathers the statistics the query planner uses.
func (s *Store) Analyze(ctx context.Context) error {
	_, err := s.conn.ExecContext(ctx, "ANALYZE")
	return err
}

// CheckSearch verifies the search index against the stored text.
func (s *Store) CheckSearch(ctx context.Context) error {
	_, err := s.conn.ExecContext(ctx, `INSERT INTO search_index(search_index, rank) VALUES ('integrity-check', 1)`)
	return err
}

// CheckIntegrity verifies the database file, including the structure of the
// search index, and returns the problems found.
func (s *Store) CheckIntegrity(ctx context.Context) error {
	rows, err := s.conn.QueryContext(ctx, "PRAGMA quick_check(10)")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return err
		}
		if line != "ok" {
			problems = append(problems, line)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}
