package project

import (
	"context"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

const (
	evidenceCommit = `{"type":"assistant","uuid":"m1","sessionId":"s","timestamp":"2026-01-01T00:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"git commit -m 'Add parser'"}}]}}` + "\n"
	evidenceResult = `{"type":"user","uuid":"m2","sessionId":"s","timestamp":"2026-01-01T00:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"[main 1a2b3c4] Add parser"}]}}` + "\n"
	evidenceQuiet  = `{"type":"assistant","uuid":"m3","sessionId":"s","timestamp":"2026-01-01T00:00:03Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"git commit -qm 'Fix parser'"}}]}}` + "\n"
	evidenceOther  = `{"type":"assistant","uuid":"m9","sessionId":"s","timestamp":"2026-01-01T00:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t9","name":"Bash","input":{"command":"git status"}}]}}` + "\n"
)

func evidenceProjector(t *testing.T, l *obslog.Log) *Projector {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "archive.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &Projector{Store: s, Log: l, Sources: ported}
}

// evidenceOf returns the evidence as "basis sha branch tool_use_id" rows,
// checking that every row points at a stored tool call.
func evidenceOf(t *testing.T, p *Projector) []string {
	t.Helper()
	rows, err := p.Store.Conn().QueryContext(context.Background(), `
		SELECT g.id || ' ' || concat_ws(' ', g.basis, g.commit_sha, g.branch, coalesce(cb.tool_use_id, 'DANGLING'), epoch(g.observed_at)::BIGINT)
		FROM git_evidence g LEFT JOIN content_blocks cb ON cb.id = g.block_id ORDER BY g.observed_at, g.basis`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantEvidence(t *testing.T, p *Projector, want ...string) []string {
	t.Helper()
	rows := evidenceOf(t, p)
	var got []string
	for _, r := range rows {
		_, rest, _ := strings.Cut(r, " ")
		got = append(got, rest)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("evidence = %q, want %q", got, want)
	}
	return rows
}

func TestEvidenceFollowsConversation(t *testing.T) {
	ctx := context.Background()
	l, err := obslog.Open(filepath.Join(t.TempDir(), "archive.log"))
	if err != nil {
		t.Fatal(err)
	}
	p := evidenceProjector(t, l)
	key := obslog.Key{Source: "claude_code", Locator: "s"}
	seq := uint64(0)
	deliver := func(kind obslog.Kind, content string) {
		t.Helper()
		seq++
		o := &obslog.Observation{Device: "d1", Seq: seq, Source: key.Source, Locator: key.Locator, Kind: kind, Path: "/t/s.jsonl", Content: []byte(content)}
		if err := l.WriteSegment("d1", []*obslog.Observation{o}); err != nil {
			t.Fatal(err)
		}
		if stats, err := p.CatchUp(ctx, false, io.Discard); err != nil || stats.Failed > 0 {
			t.Fatalf("catch-up: %v (failed %d)", err, stats.Failed)
		}
	}
	stale := func(want int) {
		t.Helper()
		if n, err := p.Store.StaleEvidence(ctx); err != nil || n != want {
			t.Fatalf("stale evidence = %d (%v), want %d", n, err, want)
		}
	}

	deliver(obslog.Snapshot, evidenceCommit)
	wantEvidence(t, p, "commit_command t1 1767225601")

	// The result arrives, then a quiet commit: rows are added, none left over.
	deliver(obslog.Snapshot, evidenceCommit+evidenceResult+evidenceQuiet)
	full := wantEvidence(t, p, "commit_banner 1a2b3c4 main t1 1767225601", "commit_command t1 1767225601", "commit_command t2 1767225603")
	stale(0)

	// Projecting again changes nothing; an older extractor's rows are
	// replaced even though the conversation is unchanged.
	if out, err := p.Project(ctx, key); err != nil || out != Unchanged {
		t.Fatalf("project again: %v %v", out, err)
	}
	if got := evidenceOf(t, p); !reflect.DeepEqual(got, full) {
		t.Fatalf("second projection = %q, want %q", got, full)
	}
	for _, sql := range []string{
		`UPDATE evidence_state SET extractor_version = '0'`,
		`UPDATE git_evidence SET branch = 'old' WHERE basis = 'commit_banner'`,
		`INSERT INTO git_evidence (id, conversation_id, kind, basis) SELECT 'extra', id, 'commit', 'command_output' FROM conversations`,
	} {
		if _, err := p.Store.Conn().ExecContext(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	stale(1)
	if out, err := p.Project(ctx, key); err != nil || out != Unchanged {
		t.Fatalf("project outdated evidence: %v %v", out, err)
	}
	if got := evidenceOf(t, p); !reflect.DeepEqual(got, full) {
		t.Fatalf("refreshed = %q, want %q", got, full)
	}
	stale(0)

	// A rebuild from the same log gives identical rows, IDs included.
	rebuilt := evidenceProjector(t, l)
	if _, err := rebuilt.CatchUp(ctx, true, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := evidenceOf(t, rebuilt); !reflect.DeepEqual(got, full) {
		t.Fatalf("rebuild = %q, want %q", got, full)
	}

	deliver(obslog.Tombstone, "")
	wantEvidence(t, p)
	var states int
	if err := p.Store.Conn().QueryRowContext(ctx, `SELECT count(*) FROM evidence_state`).Scan(&states); err != nil || states != 0 {
		t.Fatalf("%d evidence states after a tombstone (%v)", states, err)
	}
}

// A conversation without commits is recorded as examined, not as missing.
func TestEvidenceNothingFound(t *testing.T) {
	ctx := context.Background()
	l, err := obslog.Open(filepath.Join(t.TempDir(), "archive.log"))
	if err != nil {
		t.Fatal(err)
	}
	p := evidenceProjector(t, l)
	o := &obslog.Observation{Device: "d1", Seq: 1, Source: "claude_code", Locator: "s", Kind: obslog.Snapshot, Path: "/t/s.jsonl", Content: []byte(evidenceOther)}
	if err := l.WriteSegment("d1", []*obslog.Observation{o}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.CatchUp(ctx, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	wantEvidence(t, p)
	if n, err := p.Store.StaleEvidence(ctx); err != nil || n != 0 {
		t.Fatalf("stale evidence = %d (%v), want 0", n, err)
	}
}
