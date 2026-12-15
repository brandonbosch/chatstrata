package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
)

const (
	metaFTSIndexed = "fts_indexed_blocks"
	metaFTSPending = "fts_pending_blocks"
)

// FTSStatus is FTSCoverage's incremental counterpart: it reads the indexed
// and pending counts tracked in meta instead of scanning the archive. When an
// older archive has an index but no counters yet, it computes them exactly
// once and stores them. LoadFTS must have succeeded.
func (s *Store) FTSStatus(ctx context.Context) (exists bool, indexed, pending int64, err error) {
	var n int
	if err := s.conn.QueryRowContext(ctx, `SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'fts_main_content_blocks' AND table_name = 'docs'`).Scan(&n); err != nil {
		return false, 0, 0, err
	}
	if n == 0 {
		return false, 0, 0, nil
	}
	idx, pend, ok, err := s.readFTSMeta(ctx)
	if err != nil {
		return true, 0, 0, err
	}
	if ok {
		return true, idx, pend, nil
	}
	_, indexed, pending, err = s.FTSCoverage(ctx)
	if err != nil {
		return true, 0, 0, err
	}
	if err := s.writeFTSMeta(ctx, indexed, pending); err != nil {
		return true, indexed, pending, err
	}
	return true, indexed, pending, nil
}

func (s *Store) readFTSMeta(ctx context.Context) (indexed, pending int64, ok bool, err error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT key, value FROM meta WHERE key IN (?, ?)`, metaFTSIndexed, metaFTSPending)
	if err != nil {
		return 0, 0, false, err
	}
	defer func() { _ = rows.Close() }()
	found := 0
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return 0, 0, false, err
		}
		n, parseErr := strconv.ParseInt(value, 10, 64)
		if parseErr != nil {
			return 0, 0, false, nil // corrupt counter: recompute exactly
		}
		switch key {
		case metaFTSIndexed:
			indexed = n
		case metaFTSPending:
			pending = n
		}
		found++
	}
	if err := rows.Err(); err != nil {
		return 0, 0, false, err
	}
	return indexed, pending, found == 2, nil
}

func (s *Store) writeFTSMeta(ctx context.Context, indexed, pending int64) error {
	if _, err := s.conn.ExecContext(ctx, `
		INSERT OR REPLACE INTO meta (key, value) VALUES
			(?, ?), (?, ?)`, metaFTSIndexed, strconv.FormatInt(indexed, 10),
		metaFTSPending, strconv.FormatInt(pending, 10)); err != nil {
		return fmt.Errorf("record search index coverage: %w", err)
	}
	return nil
}

// addFTSPending counts newly inserted text blocks against the search index's
// pending coverage. It runs inside the projection transaction.
func (s *Store) addFTSPending(ctx context.Context, n int64) error {
	if n <= 0 {
		return nil
	}
	var raw sql.NullString
	err := s.conn.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, metaFTSPending).Scan(&raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	pending := int64(0)
	if raw.Valid {
		pending, _ = strconv.ParseInt(raw.String, 10, 64)
	}
	if _, err := s.conn.ExecContext(ctx, `
		INSERT OR REPLACE INTO meta (key, value) VALUES (?, ?)`,
		metaFTSPending, strconv.FormatInt(pending+n, 10)); err != nil {
		return err
	}
	return nil
}

func countTextBlocks(rows *convRows, fromMsg int) int64 {
	var n int64
	for i := fromMsg; i < len(rows.messages); i++ {
		for _, b := range rows.messages[i].blocks {
			if b.text.Valid {
				n++
			}
		}
	}
	return n
}
