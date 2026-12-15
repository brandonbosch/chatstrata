package project

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func TestHasPendingSegmentsThenCatchUp(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := store.Open(ctx, filepath.Join(dir, "a.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	l, err := obslog.Open(filepath.Join(dir, "a.log"))
	if err != nil {
		t.Fatal(err)
	}
	p := &Projector{Store: s, Log: l}

	pending, err := p.HasPendingSegments(ctx)
	if err != nil || pending {
		t.Fatalf("empty log pending=%v err=%v, want false", pending, err)
	}
	if _, err := l.Append([]*obslog.Observation{{
		Source: "versioned", Locator: "s1", Kind: obslog.Tombstone,
	}}); err != nil {
		t.Fatal(err)
	}
	pending, err = p.HasPendingSegments(ctx)
	if err != nil || !pending {
		t.Fatalf("after append pending=%v err=%v, want true", pending, err)
	}
	if _, err := p.CatchUp(ctx, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	pending, err = p.HasPendingSegments(ctx)
	if err != nil || pending {
		t.Fatalf("after catch-up pending=%v err=%v, want false", pending, err)
	}
}
