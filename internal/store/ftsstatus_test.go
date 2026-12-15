package store

import (
	"context"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

func ftsMeta(t *testing.T, s *Store, key string) string {
	t.Helper()
	var v string
	if err := s.conn.QueryRowContext(context.Background(), `SELECT value FROM meta WHERE key = ?`, key).Scan(&v); err != nil {
		t.Fatalf("read meta %s: %v", key, err)
	}
	return v
}

func TestIngestTracksFTSPending(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	conv := testConv(2)
	if _, err := s.Ingest(ctx, "src", conv, nil); err != nil {
		t.Fatal(err)
	}
	if got := ftsMeta(t, s, metaFTSPending); got != "2" {
		t.Fatalf("pending after insert = %s, want 2", got)
	}

	conv.Messages = append(conv.Messages, model.Message{
		SourceNativeID: model.Ptr("m2"),
		Role:           model.RoleUser,
		Blocks:         []model.Block{{Type: model.BlockText, Text: model.Ptr("more")}},
	})
	if _, err := s.Ingest(ctx, "src", conv, nil); err != nil {
		t.Fatal(err)
	}
	if got := ftsMeta(t, s, metaFTSPending); got != "3" {
		t.Fatalf("pending after append = %s, want 3", got)
	}
}

func TestFTSStatusFallsBackThenUsesCounters(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if _, err := s.Ingest(ctx, "src", testConv(2), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `CREATE SCHEMA fts_main_content_blocks`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `CREATE TABLE fts_main_content_blocks.docs (name VARCHAR, doc VARCHAR)`); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := s.conn.QueryRowContext(ctx,
		`SELECT id FROM content_blocks WHERE text IS NOT NULL ORDER BY id LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `INSERT INTO fts_main_content_blocks.docs VALUES (?, 'doc')`, id); err != nil {
		t.Fatal(err)
	}

	exists, indexed, pending, err := s.FTSStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !exists || indexed != 1 || pending != 1 {
		t.Fatalf("first FTSStatus = exists=%v indexed=%d pending=%d, want true/1/1", exists, indexed, pending)
	}
	if got := ftsMeta(t, s, metaFTSIndexed); got != "1" {
		t.Fatalf("stored indexed = %s, want 1", got)
	}
	if got := ftsMeta(t, s, metaFTSPending); got != "1" {
		t.Fatalf("stored pending = %s, want 1", got)
	}

	conv2 := testConv(1)
	conv2.SourceNativeID = "conv-2"
	if _, err := s.Ingest(ctx, "src", conv2, nil); err != nil {
		t.Fatal(err)
	}
	exists, indexed, pending, err = s.FTSStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !exists || indexed != 1 || pending != 2 {
		t.Fatalf("second FTSStatus = exists=%v indexed=%d pending=%d, want true/1/2", exists, indexed, pending)
	}
}
