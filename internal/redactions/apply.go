package redactions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/redact"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// ApplyStats counts what an overlay replay did.
type ApplyStats struct {
	Runs     int
	Targets  int
	Applied  int
	Skipped  int
	Findings int
}

// TargetRef identifies one redactable cell in the projection.
type TargetRef struct {
	Kind TargetKind
	ID   string
}

// Apply replays every run in dir into the projection. Records are applied in
// hash chains: a run whose input hash matches the row changes it, then later
// runs whose input is that output are applied to the result. Stale records
// (source changed since the scan) are left in the overlay and skipped.
func Apply(ctx context.Context, s *store.Store, dir string) (ApplyStats, error) {
	return ApplyTargets(ctx, s, dir, nil)
}

// ApplyTargets replays the overlay for the targets in only. A nil selection
// reads every target; an empty one only indexes the runs. Catch-up passes the
// targets of the conversations it just re-projected, so replaying a large
// overlay does not read the whole archive on every cycle.
func ApplyTargets(ctx context.Context, s *store.Store, dir string, only map[TargetRef]struct{}) (ApplyStats, error) {
	var stats ApplyStats
	runs, err := ReadRuns(dir)
	if err != nil {
		return stats, err
	}
	if len(runs) == 0 {
		return stats, nil
	}
	stats.Runs = len(runs)
	if err := indexRuns(ctx, s, runs); err != nil {
		return stats, err
	}
	if only != nil && len(only) == 0 {
		return stats, nil
	}

	groups := map[TargetRef][]Record{}
	for _, run := range runs {
		for _, record := range run.Records {
			key := TargetRef{Kind: record.TargetKind, ID: record.TargetID}
			if only != nil {
				if _, ok := only[key]; !ok {
					continue
				}
			}
			groups[key] = append(groups[key], record)
		}
	}
	stats.Targets = len(groups)

	keys := make([]TargetRef, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Kind != keys[j].Kind {
			return keys[i].Kind < keys[j].Kind
		}
		return keys[i].ID < keys[j].ID
	})
	var hasRawEvents bool
	if err := s.Conn().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM raw_events)`).Scan(&hasRawEvents); err != nil {
		return stats, fmt.Errorf("check raw events: %w", err)
	}

	var updates []pendingUpdate
	for _, key := range keys {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		records := groups[key]
		if key.Kind == TargetRawEventPayload && !hasRawEvents {
			stats.Skipped += len(records)
			continue
		}
		text, ok, err := readTarget(ctx, s, key)
		if err != nil {
			return stats, err
		}
		if !ok {
			stats.Skipped += len(records)
			continue
		}
		applied := make([]bool, len(records))
		changed := false
		for range 100 {
			hash := sha256Hex(text)
			var spans []redact.Span
			var used []int
			for i, record := range records {
				if !applied[i] && record.InputSHA256 == hash {
					spans = append(spans, record.Spans...)
					used = append(used, i)
				}
			}
			if len(used) == 0 {
				break
			}
			next, err := redact.Apply(text, spans)
			if err != nil {
				return stats, fmt.Errorf("apply %s %s: %w", key.Kind, key.ID, err)
			}
			for _, i := range used {
				applied[i] = true
			}
			if next == text {
				break
			}
			stats.Applied++
			stats.Findings += len(spans)
			text = next
			changed = true
		}
		if changed {
			updates = append(updates, pendingUpdate{key: key, text: text})
		}
		for _, ok := range applied {
			if !ok {
				stats.Skipped++
			}
		}
	}
	if err := writeUpdates(ctx, s, updates); err != nil {
		return stats, err
	}
	return stats, nil
}

func indexRuns(ctx context.Context, s *store.Store, runs []Run) error {
	for _, run := range runs {
		// A run is immutable and already indexed after one replay; counting its
		// rows keeps a catch-up cycle from re-inserting hundreds of thousands
		// of audit rows.
		var indexed int
		if err := s.Conn().QueryRowContext(ctx,
			`SELECT count(*) FROM redactions WHERE run_id = ?`, run.Header.RunID).Scan(&indexed); err != nil {
			return fmt.Errorf("count redactions for run %s: %w", run.Header.RunID, err)
		}
		if indexed == len(run.Records) {
			continue
		}
		if err := indexRun(ctx, s, run); err != nil {
			return err
		}
	}
	return nil
}

const indexBatchSize = 500

func indexRun(ctx context.Context, s *store.Store, run Run) error {
	if _, err := s.Conn().ExecContext(ctx, `
		INSERT OR IGNORE INTO redaction_runs (run_id, created_at, redaction_version, records)
		VALUES (?, ?, ?, ?)`,
		run.Header.RunID, run.Header.CreatedAt.UTC(), run.Header.RedactionVersion, len(run.Records)); err != nil {
		return fmt.Errorf("record redaction run %s: %w", run.Header.RunID, err)
	}
	for start := 0; start < len(run.Records); start += indexBatchSize {
		end := start + indexBatchSize
		if end > len(run.Records) {
			end = len(run.Records)
		}
		tx, err := s.Conn().BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("record redaction run %s: %w", run.Header.RunID, err)
		}
		var query strings.Builder
		query.WriteString(`INSERT OR IGNORE INTO redactions (run_id, target_kind, target_id, input_sha256, spans, created_at) VALUES `)
		args := make([]any, 0, (end-start)*6)
		for i, record := range run.Records[start:end] {
			if i > 0 {
				query.WriteByte(',')
			}
			query.WriteString(`(?, ?, ?, ?, ?::JSON, ?)`)
			spans, err := json.Marshal(record.Spans)
			if err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("encode redaction spans: %w", err)
			}
			args = append(args, run.Header.RunID, string(record.TargetKind), record.TargetID, record.InputSHA256, string(spans), run.Header.CreatedAt.UTC())
		}
		if _, err := tx.ExecContext(ctx, query.String(), args...); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record redaction run %s: %w", run.Header.RunID, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("record redaction run %s: %w", run.Header.RunID, err)
		}
	}
	return nil
}

func readTarget(ctx context.Context, s *store.Store, key TargetRef) (string, bool, error) {
	var text sql.NullString
	var err error
	switch key.Kind {
	case TargetBlockText:
		err = s.Conn().QueryRowContext(ctx, `SELECT text FROM content_blocks WHERE id = ?`, key.ID).Scan(&text)
	case TargetBlockPayload:
		err = s.Conn().QueryRowContext(ctx, `SELECT payload::VARCHAR FROM content_blocks WHERE id = ?`, key.ID).Scan(&text)
	case TargetRawEventPayload:
		err = s.Conn().QueryRowContext(ctx, `SELECT payload::VARCHAR FROM raw_events WHERE id = ?`, key.ID).Scan(&text)
	case TargetConversationTitle:
		err = s.Conn().QueryRowContext(ctx, `SELECT title FROM conversations WHERE id = ?`, key.ID).Scan(&text)
	default:
		return "", false, fmt.Errorf("unknown redaction target %s", key.Kind)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read %s %s: %w", key.Kind, key.ID, err)
	}
	return text.String, text.Valid, nil
}

type pendingUpdate struct {
	key  TargetRef
	text string
}

const updateBatchSize = 500

// writeUpdates applies redacted values in batches. Rewriting one row per
// autocommit transaction made a rebuild with a large overlay allocate a new
// table version per row and exhaust DuckDB memory; staged updates keep both
// the statement count and the live update set small.
func writeUpdates(ctx context.Context, s *store.Store, updates []pendingUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	for _, u := range updates {
		switch u.key.Kind {
		case TargetBlockText, TargetBlockPayload, TargetRawEventPayload, TargetConversationTitle:
		default:
			return fmt.Errorf("unknown redaction target %s", u.key.Kind)
		}
		if (u.key.Kind == TargetBlockPayload || u.key.Kind == TargetRawEventPayload) && !json.Valid([]byte(u.text)) {
			return fmt.Errorf("redaction produced invalid JSON for %s %s", u.key.Kind, u.key.ID)
		}
	}
	if _, err := s.Conn().ExecContext(ctx, `CREATE TEMP TABLE _chatstrata_redaction_updates (kind VARCHAR, id VARCHAR, value VARCHAR)`); err != nil {
		return fmt.Errorf("create redaction staging table: %w", err)
	}
	defer func() {
		_, _ = s.Conn().ExecContext(context.Background(), `DROP TABLE IF EXISTS _chatstrata_redaction_updates`)
	}()
	for start := 0; start < len(updates); start += updateBatchSize {
		end := start + updateBatchSize
		if end > len(updates) {
			end = len(updates)
		}
		if err := writeUpdateBatch(ctx, s, updates[start:end]); err != nil {
			return err
		}
	}
	return nil
}

func writeUpdateBatch(ctx context.Context, s *store.Store, updates []pendingUpdate) error {
	tx, err := s.Conn().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin redaction update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM _chatstrata_redaction_updates`); err != nil {
		return fmt.Errorf("clear redaction staging table: %w", err)
	}
	var query strings.Builder
	query.WriteString(`INSERT INTO _chatstrata_redaction_updates (kind, id, value) VALUES `)
	args := make([]any, 0, len(updates)*3)
	for i, u := range updates {
		if i > 0 {
			query.WriteByte(',')
		}
		query.WriteString(`(?, ?, ?)`)
		args = append(args, string(u.key.Kind), u.key.ID, u.text)
	}
	if _, err := tx.ExecContext(ctx, query.String(), args...); err != nil {
		return fmt.Errorf("stage redaction updates: %w", err)
	}
	statements := []string{
		`UPDATE content_blocks SET text = u.value FROM _chatstrata_redaction_updates u
		 WHERE u.kind = '` + string(TargetBlockText) + `' AND content_blocks.id = u.id`,
		`UPDATE content_blocks SET payload = u.value::JSON FROM _chatstrata_redaction_updates u
		 WHERE u.kind = '` + string(TargetBlockPayload) + `' AND content_blocks.id = u.id`,
		`UPDATE raw_events SET payload = u.value::JSON FROM _chatstrata_redaction_updates u
		 WHERE u.kind = '` + string(TargetRawEventPayload) + `' AND raw_events.id = u.id`,
		`UPDATE conversations SET title = u.value FROM _chatstrata_redaction_updates u
		 WHERE u.kind = '` + string(TargetConversationTitle) + `' AND conversations.id = u.id`,
	}
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("write redaction updates: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit redaction updates: %w", err)
	}
	return nil
}
