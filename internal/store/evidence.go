package store

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/evidence"
	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

// evidenceRow is a git_evidence row as this version writes it. It is
// comparable, so stored rows can be checked against new ones.
type evidenceRow struct {
	id, blockID, kind, basis string
	commitSHA, branch        sql.NullString
	observedAt               int64 // Unix microseconds; 0 when unknown
}

// ReplaceEvidence makes the stored evidence of a conversation match git, and
// records which extractor version produced it. Only rows that differ are
// written: active sessions are projected on every daemon cycle, and rewriting
// rows leaves space in the DuckDB file that it doesn't give back.
//
// The state row is removed first and written last, so an interrupted
// replacement shows up as missing evidence rather than as current.
func (s *Store) ReplaceEvidence(ctx context.Context, source string, conv *model.Conversation, git []evidence.Git) error {
	convID := conversationID(source, conv.SourceNativeID)
	stale, err := s.storedEvidence(ctx, convID)
	if err != nil {
		return fmt.Errorf("read evidence of %s: %w", conv.SourceNativeID, err)
	}
	var version sql.NullString
	if err := s.conn.QueryRowContext(ctx,
		`SELECT max(extractor_version) FROM evidence_state WHERE conversation_id = ?`, convID).Scan(&version); err != nil {
		return fmt.Errorf("read evidence version of %s: %w", conv.SourceNativeID, err)
	}

	var add []evidenceRow
	for _, row := range evidenceRows(convID, conv, git) {
		if stale[row.id] == row {
			delete(stale, row.id)
			continue
		}
		add = append(add, row)
	}
	if len(add) == 0 && len(stale) == 0 && version.String == evidence.Version {
		return nil
	}
	if err := s.writeEvidence(ctx, convID, stale, add); err != nil {
		return fmt.Errorf("store evidence of %s: %w", conv.SourceNativeID, err)
	}
	return nil
}

func evidenceRows(convID string, conv *model.Conversation, git []evidence.Git) []evidenceRow {
	if len(git) == 0 {
		return nil
	}
	nativeIDs := make([]*string, len(conv.Messages))
	for i := range conv.Messages {
		nativeIDs[i] = conv.Messages[i].SourceNativeID
	}
	ids := messageIDs(convID, nativeIDs)
	rows := make([]evidenceRow, len(git))
	for i, g := range git {
		call := blockID(ids[g.Message], g.Block)
		rows[i] = evidenceRow{
			id:      stableID("git_evidence", call, g.Kind, g.Basis, g.CommitSHA),
			blockID: call, kind: g.Kind, basis: g.Basis,
			commitSHA: sql.NullString{String: g.CommitSHA, Valid: g.CommitSHA != ""},
			branch:    sql.NullString{String: g.Branch, Valid: g.Branch != ""},
		}
		if g.ObservedAt != nil {
			rows[i].observedAt = g.ObservedAt.UnixMicro()
		}
	}
	return rows
}

func (s *Store) storedEvidence(ctx context.Context, convID string) (map[string]evidenceRow, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT id, coalesce(block_id, ''), kind, basis, commit_sha, branch, observed_at
		FROM git_evidence WHERE conversation_id = ?`, convID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]evidenceRow{}
	for rows.Next() {
		var r evidenceRow
		var at sql.NullTime
		if err := rows.Scan(&r.id, &r.blockID, &r.kind, &r.basis, &r.commitSHA, &r.branch, &at); err != nil {
			return nil, err
		}
		if at.Valid {
			r.observedAt = at.Time.UnixMicro()
		}
		out[r.id] = r
	}
	return out, rows.Err()
}

func (s *Store) writeEvidence(ctx context.Context, convID string, stale map[string]evidenceRow, add []evidenceRow) (err error) {
	// Deletes commit on their own: DuckDB checks primary keys against
	// committed data, so reusing an ID in the same transaction can fail.
	if _, err := s.conn.ExecContext(ctx, `DELETE FROM evidence_state WHERE conversation_id = ?`, convID); err != nil {
		return err
	}
	ids := make([]string, 0, len(stale))
	for id := range stale {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, err := s.conn.ExecContext(ctx, `DELETE FROM git_evidence WHERE id = ?`, id); err != nil {
			return err
		}
	}

	if _, err := s.conn.ExecContext(ctx, "BEGIN TRANSACTION"); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_, _ = s.conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()
	for _, r := range add {
		var at any
		if r.observedAt != 0 {
			at = time.UnixMicro(r.observedAt).UTC()
		}
		if _, err = s.conn.ExecContext(ctx, `
			INSERT INTO git_evidence (id, conversation_id, block_id, kind, basis, commit_sha, branch, observed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			r.id, convID, r.blockID, r.kind, r.basis, r.commitSHA, r.branch, at); err != nil {
			return err
		}
	}
	if _, err = s.conn.ExecContext(ctx,
		`INSERT INTO evidence_state (conversation_id, extractor_version) VALUES (?, ?)`, convID, evidence.Version); err != nil {
		return err
	}
	_, err = s.conn.ExecContext(ctx, "COMMIT")
	return err
}

// StaleEvidence counts conversations whose evidence is missing or was written
// by another extractor version. An archive that hasn't been migrated yet has
// no evidence at all.
func (s *Store) StaleEvidence(ctx context.Context) (int, error) {
	var migrated bool
	if err := s.conn.QueryRowContext(ctx, `
		SELECT count(*) > 0 FROM information_schema.tables
		WHERE table_schema = 'main' AND table_name = 'evidence_state'`).Scan(&migrated); err != nil {
		return 0, err
	}
	var n int
	if !migrated {
		err := s.conn.QueryRowContext(ctx, `SELECT count(*) FROM conversations`).Scan(&n)
		return n, err
	}
	err := s.conn.QueryRowContext(ctx, `
		SELECT count(*) FROM conversations c
		LEFT JOIN evidence_state e ON e.conversation_id = c.id
		WHERE e.extractor_version IS DISTINCT FROM ?`, evidence.Version).Scan(&n)
	return n, err
}
