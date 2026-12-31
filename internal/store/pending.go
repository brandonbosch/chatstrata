package store

import (
	"context"
	"fmt"

	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
)

// PendingProjections returns the conversations with indexed observations that
// haven't been projected yet, in a stable order. IndexSegment adds them.
func (s *Store) PendingProjections(ctx context.Context) ([]obslog.Key, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT source_id, scope, locator FROM pending_projections
		ORDER BY source_id, scope, locator`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []obslog.Key
	for rows.Next() {
		var k obslog.Key
		if err := rows.Scan(&k.Source, &k.Scope, &k.Locator); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// CountPendingProjections counts the conversations still to be projected. An
// archive that hasn't been migrated yet doesn't track them and reports none.
func (s *Store) CountPendingProjections(ctx context.Context) (int, error) {
	var migrated bool
	if err := s.conn.QueryRowContext(ctx, `
		SELECT count(*) > 0 FROM information_schema.tables
		WHERE table_schema = 'main' AND table_name = 'pending_projections'`).Scan(&migrated); err != nil || !migrated {
		return 0, err
	}
	var n int
	err := s.conn.QueryRowContext(ctx, `SELECT count(*) FROM pending_projections`).Scan(&n)
	return n, err
}

// ClearPendingProjections records that conversations were projected.
func (s *Store) ClearPendingProjections(ctx context.Context, keys []obslog.Key) (err error) {
	if len(keys) == 0 {
		return nil
	}
	if _, err := s.conn.ExecContext(ctx, "BEGIN TRANSACTION"); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_, _ = s.conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	stmt, err := s.conn.PrepareContext(ctx, `
		DELETE FROM pending_projections WHERE source_id = ? AND scope = ? AND locator = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for _, k := range keys {
		if _, err := stmt.ExecContext(ctx, k.Source, k.Scope, k.Locator); err != nil {
			return fmt.Errorf("clear pending projection %s %s: %w", k.Source, k.Locator, err)
		}
	}
	_, err = s.conn.ExecContext(ctx, "COMMIT")
	return err
}
