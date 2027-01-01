package store

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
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
// records which extractor version produced it. Nothing is written when both
// are already current: active sessions are projected on every daemon cycle.
func (s *Store) ReplaceEvidence(ctx context.Context, source string, conv *model.Conversation, git []evidence.Git) error {
	convID := conversationID(source, conv.SourceNativeID)
	err := s.Atomic(ctx, func() error {
		stored, err := s.storedEvidence(ctx, convID)
		if err != nil {
			return err
		}
		var version sql.NullString
		if err := s.conn.QueryRowContext(ctx,
			`SELECT max(extractor_version) FROM evidence_state WHERE conversation_id = ?`, convID).Scan(&version); err != nil {
			return err
		}
		rows := evidenceRows(convID, conv, git)
		want := make(map[string]evidenceRow, len(rows))
		for _, r := range rows {
			want[r.id] = r
		}
		if version.String == evidence.Version && maps.Equal(stored, want) {
			return nil
		}
		return s.writeEvidence(ctx, convID, slices.Collect(maps.Values(want)))
	})
	if err != nil {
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
		if at := TimeOf(g.ObservedAt); at.Valid {
			rows[i].observedAt = at.Time.UnixMicro()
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
		var at Time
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

func (s *Store) writeEvidence(ctx context.Context, convID string, rows []evidenceRow) error {
	for _, q := range []string{
		`DELETE FROM evidence_state WHERE conversation_id = ?`,
		`DELETE FROM git_evidence WHERE conversation_id = ?`,
	} {
		if _, err := s.Exec(ctx, q, convID); err != nil {
			return err
		}
	}
	for _, r := range rows {
		var at Time
		if r.observedAt != 0 {
			at = Time{Time: time.UnixMicro(r.observedAt).UTC(), Valid: true}
		}
		if _, err := s.Exec(ctx, `
			INSERT INTO git_evidence (id, conversation_id, block_id, kind, basis, commit_sha, branch, observed_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			r.id, convID, r.blockID, r.kind, r.basis, r.commitSHA, r.branch, at); err != nil {
			return err
		}
	}
	_, err := s.Exec(ctx,
		`INSERT INTO evidence_state (conversation_id, extractor_version) VALUES (?, ?)`, convID, evidence.Version)
	return err
}

// StaleEvidence counts conversations whose evidence is missing or was written
// by another extractor version.
func (s *Store) StaleEvidence(ctx context.Context) (int, error) {
	var n int
	err := s.conn.QueryRowContext(ctx, `
		SELECT count(*) FROM conversations c
		LEFT JOIN evidence_state e ON e.conversation_id = c.id
		WHERE e.extractor_version IS NOT ?`, evidence.Version).Scan(&n)
	return n, err
}
