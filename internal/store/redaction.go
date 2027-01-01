package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/redact"
)

// The redactable columns (ADR 0008).
const (
	TargetBlockText         = "content_blocks.text"
	TargetBlockPayload      = "content_blocks.payload"
	TargetRawEventPayload   = "raw_events.payload"
	TargetConversationTitle = "conversations.title"
)

// targetColumns reads and writes each redactable column.
var targetColumns = map[string]struct{ read, write string }{
	TargetBlockText:         {`SELECT text FROM content_blocks WHERE id = ?`, `UPDATE content_blocks SET text = ? WHERE id = ?`},
	TargetBlockPayload:      {`SELECT payload FROM content_blocks WHERE id = ?`, `UPDATE content_blocks SET payload = ? WHERE id = ?`},
	TargetRawEventPayload:   {`SELECT payload FROM raw_events WHERE id = ?`, `UPDATE raw_events SET payload = ? WHERE id = ?`},
	TargetConversationTitle: {`SELECT title FROM conversations WHERE id = ?`, `UPDATE conversations SET title = ? WHERE id = ?`},
}

// Redaction is the spans to remove from one value. InputSHA256 identifies the
// exact text they apply to; a later run may chain from an earlier one's
// output.
type Redaction struct {
	Kind        string
	ID          string
	InputSHA256 string
	Spans       []redact.Span
}

// RedactionRun is one redaction run as the sidecar records it.
type RedactionRun struct {
	ID        string
	CreatedAt time.Time
	Version   string
	Records   []Redaction
}

// RedactionStats counts what adding a run did to stored values.
type RedactionStats struct {
	Targets  int // values the run names
	Applied  int // values it changed
	Skipped  int // values not stored, or no longer the text that was scanned
	Findings int // spans removed
}

// Add adds the counts of another run.
func (s *RedactionStats) Add(o RedactionStats) {
	s.Targets += o.Targets
	s.Applied += o.Applied
	s.Skipped += o.Skipped
	s.Findings += o.Findings
}

// RedactionRuns returns the ids of the runs already applied.
func (s *Store) RedactionRuns(ctx context.Context) (map[string]bool, error) {
	rows, err := s.conn.QueryContext(ctx, `SELECT run_id FROM redaction_runs`)
	if err != nil {
		return nil, fmt.Errorf("read redaction runs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// AddRedactionRun records a run and redacts the stored values it names, in one
// transaction, so a run that is listed has been applied. Values stored later
// are redacted by Ingest, before they are written.
func (s *Store) AddRedactionRun(ctx context.Context, run RedactionRun) (stats RedactionStats, err error) {
	err = s.Atomic(ctx, func() error {
		created := TimeOf(&run.CreatedAt)
		type target struct{ kind, id string }
		var targets []target
		seen := map[target]bool{}
		for _, r := range run.Records {
			if _, ok := targetColumns[r.Kind]; !ok {
				return fmt.Errorf("unknown redaction target %s", r.Kind)
			}
			spans, err := json.Marshal(r.Spans)
			if err != nil {
				return fmt.Errorf("encode redaction spans: %w", err)
			}
			if _, err := s.Exec(ctx, `
				INSERT OR IGNORE INTO redactions (run_id, target_kind, target_id, input_sha256, spans, created_at)
				VALUES (?, ?, ?, ?, ?, ?)`, run.ID, r.Kind, r.ID, r.InputSHA256, string(spans), created); err != nil {
				return err
			}
			if t := (target{r.Kind, r.ID}); !seen[t] {
				seen[t] = true
				targets = append(targets, t)
			}
		}
		stats.Targets = len(targets)
		for _, t := range targets {
			if err := s.redactStored(ctx, t.kind, t.id, &stats); err != nil {
				return err
			}
		}
		_, err := s.Exec(ctx, `
			INSERT OR REPLACE INTO redaction_runs (run_id, created_at, redaction_version, records)
			VALUES (?, ?, ?, ?)`, run.ID, created, run.Version, len(run.Records))
		return err
	})
	if err != nil {
		return RedactionStats{}, fmt.Errorf("apply redaction run %s: %w", run.ID, err)
	}
	return stats, nil
}

func (s *Store) redactStored(ctx context.Context, kind, id string, stats *RedactionStats) error {
	column := targetColumns[kind]
	var value sql.NullString
	err := s.conn.QueryRowContext(ctx, column.read, id).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !value.Valid {
		stats.Skipped++
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s %s: %w", kind, id, err)
	}
	out, findings, err := s.redactChain(ctx, kind, id, value.String)
	if err != nil {
		return err
	}
	if out == value.String {
		stats.Skipped++
		return nil
	}
	if _, err := s.Exec(ctx, column.write, out, id); err != nil {
		return fmt.Errorf("redact %s %s: %w", kind, id, err)
	}
	stats.Applied++
	stats.Findings += findings
	return nil
}

// redactor returns the function Ingest redacts values with, or nil when the
// archive has no redactions.
func (s *Store) redactor(ctx context.Context) (func(kind, id, value string) (string, error), error) {
	var any bool
	if err := s.conn.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM redactions)`).Scan(&any); err != nil {
		return nil, fmt.Errorf("check redactions: %w", err)
	}
	if !any {
		return nil, nil
	}
	return func(kind, id, value string) (string, error) {
		out, _, err := s.redactChain(ctx, kind, id, value)
		return out, err
	}, nil
}

// redactChain applies every recorded redaction of a value: those made on its
// text, then those made on the result, and so on.
func (s *Store) redactChain(ctx context.Context, kind, id, value string) (string, int, error) {
	rows, err := s.conn.QueryContext(ctx, `
		SELECT input_sha256, spans FROM redactions
		WHERE target_kind = ? AND target_id = ? ORDER BY run_id`, kind, id)
	if err != nil {
		return "", 0, fmt.Errorf("read redactions of %s %s: %w", kind, id, err)
	}
	defer func() { _ = rows.Close() }()
	pending := map[string][]redact.Span{} // by the text they apply to
	for rows.Next() {
		var input, encoded string
		var spans []redact.Span
		if err := rows.Scan(&input, &encoded); err != nil {
			return "", 0, err
		}
		if err := json.Unmarshal([]byte(encoded), &spans); err != nil {
			return "", 0, fmt.Errorf("decode redaction spans of %s %s: %w", kind, id, err)
		}
		pending[input] = append(pending[input], spans...)
	}
	if err := rows.Err(); err != nil || len(pending) == 0 {
		return value, 0, err
	}
	findings := 0
	out := value
	for len(pending) > 0 {
		sum := sha256.Sum256([]byte(out))
		hash := hex.EncodeToString(sum[:])
		spans, ok := pending[hash]
		if !ok {
			break
		}
		delete(pending, hash) // each step applies once, so a cycle ends
		next, err := redact.Apply(out, spans)
		if err != nil {
			return "", 0, fmt.Errorf("apply %s %s: %w", kind, id, err)
		}
		if next != out {
			findings += len(spans)
		}
		out = next
	}
	if out != value && strings.HasSuffix(kind, ".payload") && !json.Valid([]byte(out)) {
		return "", 0, fmt.Errorf("redaction produced invalid JSON for %s %s", kind, id)
	}
	return out, findings, nil
}
