package label

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// ReplayStats reports what replaying chatstrata-go.labels/ into the archive did.
type ReplayStats struct {
	Runs    int
	Applied int
	Skipped int
}

// Replay projects every run file in dir into the archive in creation order.
// Only answers whose target_id currently exists in the archive are kept, and
// latest (pack, target_id, question) wins. When full is false, runs already
// recorded in label_runs are skipped so normal catch-up stays cheap.
func Replay(ctx context.Context, s *store.Store, dir string, full bool) (ReplayStats, error) {
	var stats ReplayStats
	var seen map[string]bool
	if !full {
		var err error
		if seen, err = indexedRunIDs(ctx, s); err != nil {
			return stats, err
		}
	}
	// Runs already projected aren't decoded again.
	runs, err := readRunFiles(dir, seen)
	if err != nil {
		return stats, err
	}
	for _, run := range runs {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		applied, skipped, err := projectRun(ctx, s, run)
		if err != nil {
			return stats, err
		}
		stats.Runs++
		stats.Applied += applied
		stats.Skipped += skipped
	}
	return stats, nil
}

func indexedRunIDs(ctx context.Context, s *store.Store) (map[string]bool, error) {
	rows, err := s.Conn().QueryContext(ctx, `SELECT id FROM label_runs`)
	if err != nil {
		return nil, fmt.Errorf("read label_runs: %w", err)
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

// targetQueries find whether a label's target is in the archive.
var targetQueries = map[string]string{
	TargetConversation: `SELECT EXISTS(SELECT 1 FROM conversations WHERE id = ?)`,
	TargetMessage:      `SELECT EXISTS(SELECT 1 FROM messages WHERE id = ?)`,
	TargetToolCall:     `SELECT EXISTS(SELECT 1 FROM content_blocks WHERE id = ? AND type = 'tool_use')`,
}

func targetExists(ctx context.Context, s *store.Store, kind, id string) (bool, error) {
	query, ok := targetQueries[kind]
	if !ok {
		return false, fmt.Errorf("unknown label target_kind %q", kind)
	}
	var found bool
	if err := s.Conn().QueryRowContext(ctx, query, id).Scan(&found); err != nil {
		return false, fmt.Errorf("look up %s target %s: %w", kind, id, err)
	}
	return found, nil
}

// projectRun writes one run in one transaction, so a run listed in label_runs
// is fully projected.
func projectRun(ctx context.Context, s *store.Store, run Run) (applied, skipped int, err error) {
	err = s.Atomic(ctx, func() error {
		for _, rec := range run.Records {
			found, err := targetExists(ctx, s, rec.TargetKind, rec.TargetID)
			if err != nil {
				return err
			}
			if !found {
				skipped++
				continue
			}
			n, err := writeAnswers(ctx, s, run.Header, rec)
			if err != nil {
				return err
			}
			applied += n
		}
		return UpsertRunHeader(ctx, s, run.Header)
	})
	if err != nil {
		return 0, 0, fmt.Errorf("project label run %s: %w", run.Header.RunID, err)
	}
	return applied, skipped, nil
}

const upsertRunSQL = `
INSERT OR REPLACE INTO label_runs (
	id, pack, pack_version, backend, model,
	started_at, finished_at, targets, failures, input_tokens, redaction_version
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

const upsertLabelSQL = `
INSERT OR REPLACE INTO labels (
	pack, target_kind, target_id, question, answer_type,
	value, choice, confidence, probabilities,
	pack_version, model, run_id, created_at, target_fingerprint
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

// UpsertRunHeader records or updates one run in label_runs.
func UpsertRunHeader(ctx context.Context, s *store.Store, h RunHeader) error {
	var finished store.Time
	if !h.FinishedAt.IsZero() {
		finished = store.TimeOf(&h.FinishedAt)
	}
	_, err := s.Exec(ctx, upsertRunSQL,
		h.RunID, h.Pack, h.PackVersion, h.Backend, nullableString(h.Model),
		store.TimeOf(&h.StartedAt), finished, h.Targets, h.Failures, h.InputTokens, nullableString(h.RedactionVersion))
	if err != nil {
		return fmt.Errorf("upsert label_runs %s: %w", h.RunID, err)
	}
	return nil
}

// UpsertAnswer writes all question answers from one target into the archive.
func UpsertAnswer(ctx context.Context, s *store.Store, h RunHeader, rec AnswerRecord) (n int, err error) {
	err = s.Atomic(ctx, func() error {
		n, err = writeAnswers(ctx, s, h, rec)
		return err
	})
	return n, err
}

func writeAnswers(ctx context.Context, s *store.Store, h RunHeader, rec AnswerRecord) (int, error) {
	questions := make([]string, 0, len(rec.Answers))
	for q := range rec.Answers {
		questions = append(questions, q)
	}
	sort.Strings(questions)

	model := rec.Model
	if model == "" {
		model = h.Model
	}
	n := 0
	for _, q := range questions {
		ans := rec.Answers[q]
		var val, choice, conf, probs any
		switch ans.Type {
		case "noul":
			if ans.Noul != nil {
				val = *ans.Noul
			}
		case "choice":
			if ans.Choice != nil {
				choice = *ans.Choice
			}
			if ans.Confidence != nil {
				conf = *ans.Confidence
			}
			if len(ans.Probabilities) > 0 {
				b, err := json.Marshal(ans.Probabilities)
				if err != nil {
					return n, fmt.Errorf("marshal probabilities for %s.%s: %w", rec.TargetID, q, err)
				}
				probs = string(b)
			}
		case "score":
			if ans.Score != nil {
				val = *ans.Score
			}
			if ans.Confidence != nil {
				conf = *ans.Confidence
			}
			if len(ans.Probabilities) > 0 {
				b, err := json.Marshal(ans.Probabilities)
				if err != nil {
					return n, fmt.Errorf("marshal probabilities for %s.%s: %w", rec.TargetID, q, err)
				}
				probs = string(b)
			}
		default:
			continue
		}
		if _, err := s.Exec(ctx, upsertLabelSQL,
			h.Pack, rec.TargetKind, rec.TargetID, q, ans.Type,
			val, choice, conf, probs,
			h.PackVersion, nullableString(model), h.RunID,
			store.TimeOf(&rec.CreatedAt), nullableString(rec.TargetFingerprint)); err != nil {
			return n, fmt.Errorf("upsert label %s/%s/%s: %w", h.Pack, rec.TargetID, q, err)
		}
		n++
	}
	return n, nil
}

// Clear removes matching runs from the durable sidecar log and refreshes the
// projection for the affected pack so rebuild stays consistent.
func Clear(ctx context.Context, s *store.Store, dir string, filter ClearFilter) (int, error) {
	removed, err := DeleteRuns(dir, filter)
	if err != nil {
		return 0, err
	}
	// A whole pack needs no replay. A narrower filter removes the matching
	// rows and replays the remaining runs, so any earlier answers resurface.
	wholePack := filter.Pack != "" && filter.PackVersion == "" && filter.RunID == ""
	where, runWhere, args := `pack = ? AND pack_version = ?`, `pack = ? AND pack_version = ?`, []any{filter.Pack, filter.PackVersion}
	switch {
	case wholePack:
		where, runWhere, args = `pack = ?`, `pack = ?`, []any{filter.Pack}
	case filter.RunID != "":
		where, runWhere, args = `run_id = ?`, `id = ?`, []any{filter.RunID}
	}
	err = s.Atomic(ctx, func() error {
		if _, err := s.Exec(ctx, `DELETE FROM labels WHERE `+where, args...); err != nil {
			return err
		}
		_, err := s.Exec(ctx, `DELETE FROM label_runs WHERE `+runWhere, args...)
		return err
	})
	if err != nil || wholePack {
		return len(removed), err
	}
	if _, err := Replay(ctx, s, dir, true); err != nil {
		return len(removed), fmt.Errorf("replay remaining label runs after clear: %w", err)
	}
	return len(removed), nil
}

func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
