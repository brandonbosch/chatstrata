package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

func rawEventRows(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.conn.QueryRowContext(context.Background(), `SELECT count(*) FROM raw_events`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func growConv(conv *model.Conversation, i int) {
	at := conv.StartedAt.Add(time.Duration(i) * time.Minute)
	conv.Messages = append(conv.Messages, model.Message{
		SourceNativeID: model.Ptr("m" + string(rune('0'+i))),
		Role:           model.RoleUser,
		CreatedAt:      &at,
		Blocks:         []model.Block{{Type: model.BlockText, Text: model.Ptr("message " + string(rune('0'+i)))}},
	})
	conv.RawEvents = append(conv.RawEvents, json.RawMessage(`{"uuid":"extra"}`))
	conv.EndedAt = &at
}

func TestRawEventsOptOutAndUpdateCleanup(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	conv := testConv(2)
	s.RawEvents = false
	if _, err := s.Ingest(ctx, "src", conv, nil); err != nil {
		t.Fatal(err)
	}
	if got := rawEventRows(t, s); got != 0 {
		t.Fatalf("raw_events rows after opt-out ingest = %d, want 0", got)
	}
	growConv(conv, 2)
	if _, err := s.Ingest(ctx, "src", conv, nil); err != nil {
		t.Fatal(err)
	}
	if got := rawEventRows(t, s); got != 0 {
		t.Fatalf("raw_events rows after opt-out update = %d, want 0", got)
	}

	// Re-enabling stores events on an update, and opting out again removes the
	// projection copies while keeping the conversation.
	s.RawEvents = true
	growConv(conv, 3)
	if _, err := s.Ingest(ctx, "src", conv, nil); err != nil {
		t.Fatal(err)
	}
	if got := rawEventRows(t, s); got != len(conv.RawEvents) {
		t.Fatalf("raw_events rows with opt-in = %d, want %d", got, len(conv.RawEvents))
	}
	s.RawEvents = false
	growConv(conv, 4)
	if _, err := s.Ingest(ctx, "src", conv, nil); err != nil {
		t.Fatal(err)
	}
	if got := rawEventRows(t, s); got != 0 {
		t.Fatalf("raw_events rows after opting out = %d, want 0", got)
	}
	var messages int
	if err := s.conn.QueryRowContext(ctx, `SELECT count(*) FROM messages`).Scan(&messages); err != nil {
		t.Fatal(err)
	}
	if messages != len(conv.Messages) {
		t.Fatalf("messages = %d, want %d", messages, len(conv.Messages))
	}
}
