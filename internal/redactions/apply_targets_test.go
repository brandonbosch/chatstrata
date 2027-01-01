package redactions

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/redact"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func emailConv(blocks ...string) *model.Conversation {
	conv := &model.Conversation{
		SourceNativeID: "c1",
		Title:          model.Ptr("mail alice@example.com"),
		RawPath:        "/logs/c1.jsonl",
	}
	for i, text := range blocks {
		conv.Messages = append(conv.Messages, model.Message{
			Role: model.RoleUser,
			Blocks: []model.Block{{Type: model.BlockToolUse, Text: model.Ptr(text),
				Payload: map[string]any{"n": i, "mail": text}}},
		})
	}
	return conv
}

func leaks(t *testing.T, s *store.Store, secret string) int {
	t.Helper()
	var n int
	if err := s.Conn().QueryRowContext(context.Background(), `
		SELECT (SELECT count(*) FROM content_blocks WHERE instr(coalesce(text, ''), ?1) > 0 OR instr(coalesce(payload, ''), ?1) > 0)
		     + (SELECT count(*) FROM conversations WHERE instr(coalesce(title, ''), ?1) > 0)
		     + (SELECT count(*) FROM search_index WHERE search_index MATCH '"' || ?1 || '"')`, secret).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A redacted value stays redacted when its conversation is ingested again,
// and a run already applied isn't read again.
func TestApplyThenIngestStaysRedacted(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if _, err := s.Conn().ExecContext(ctx, `INSERT INTO sources (id, name) VALUES ('test', 'Test')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(ctx, "test", emailConv("alice@example.com"), nil); err != nil {
		t.Fatal(err)
	}
	policy := redact.DefaultPolicy()
	policy.DisableLocalUsername = true
	engine, err := redact.NewEngine(policy)
	if err != nil {
		t.Fatal(err)
	}
	records, _, err := Scan(ctx, s, engine)
	if err != nil {
		t.Fatal(err)
	}
	dir := Dir(s.Path)
	path, err := WriteRun(dir, Header{RedactionVersion: engine.Version()}, records)
	if err != nil {
		t.Fatal(err)
	}
	first, err := Apply(ctx, s, dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.Applied != 3 || leaks(t, s, "alice@example.com") != 0 {
		t.Fatalf("apply = %+v, leaks = %d", first, leaks(t, s, "alice@example.com"))
	}

	// The source grew: the old values are compared and kept redacted.
	grown := emailConv("alice@example.com", "nothing here")
	if _, err := s.Ingest(ctx, "test", grown, nil); err != nil {
		t.Fatal(err)
	}
	if n := leaks(t, s, "alice@example.com"); n != 0 {
		t.Fatalf("%d values show the address after re-ingest", n)
	}
	// Rows that are gone and come back are redacted on the way in.
	if _, err := s.RemoveConversation(ctx, "test", "c1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(ctx, "test", grown, nil); err != nil {
		t.Fatal(err)
	}
	if n := leaks(t, s, "alice@example.com"); n != 0 {
		t.Fatalf("%d values show the address after a fresh ingest", n)
	}
	var title string
	if err := s.Conn().QueryRowContext(ctx, `SELECT title FROM conversations`).Scan(&title); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(title, "[REDACTED:EMAIL]") {
		t.Fatalf("title = %q", title)
	}

	if err := os.WriteFile(path, []byte("not a zstd frame"), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := Apply(ctx, s, dir)
	if err != nil {
		t.Fatalf("apply after the run file became unreadable: %v", err)
	}
	if again.Runs != 1 || again.Applied != 0 {
		t.Fatalf("second apply = %+v", again)
	}
}
