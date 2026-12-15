package project

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func collectProjector(t *testing.T) *Projector {
	t.Helper()
	dir := t.TempDir()
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(dir, "archive.duckdb"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	l, err := obslog.Open(filepath.Join(dir, "archive.log"))
	if err != nil {
		t.Fatal(err)
	}
	return &Projector{Store: s, Log: l}
}

func allObservations(t *testing.T, l *obslog.Log) []*obslog.Observation {
	t.Helper()
	devices, err := l.Devices()
	if err != nil {
		t.Fatal(err)
	}
	var out []*obslog.Observation
	for _, device := range devices {
		segs, err := l.Segments(device)
		if err != nil {
			t.Fatal(err)
		}
		for _, seg := range segs {
			if err := l.ReadSegment(seg.Path, true, func(o *obslog.Observation, _ obslog.Location) error {
				out = append(out, o)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return out
}

func TestCollectStreamsAppendOnlyTail(t *testing.T) {
	ctx := context.Background()
	p := collectProjector(t)
	src := appendSource{}
	path := filepath.Join(t.TempDir(), "session.jsonl")
	h := model.Handle{SourceNativeID: "s1", Path: path}
	prefix := "line one\nline two\n"
	if err := os.WriteFile(path, []byte(prefix), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := p.Collect(ctx, src, []model.Handle{h}, true, io.Discard); err != nil || res.Logged != 1 {
		t.Fatalf("first collect: %+v, %v", res, err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("line three\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if res, err := p.Collect(ctx, src, []model.Handle{h}, true, io.Discard); err != nil || res.Logged != 1 {
		t.Fatalf("append collect: %+v, %v", res, err)
	}
	obs := allObservations(t, p.Log)
	if len(obs) != 2 {
		t.Fatalf("observations = %d, want 2", len(obs))
	}
	tail := obs[1]
	if tail.Kind != obslog.Append || tail.Offset != int64(len(prefix)) || string(tail.Content) != "line three\n" {
		t.Fatalf("append observation = kind=%s offset=%d content=%q", tail.Kind, tail.Offset, tail.Content)
	}

	// A rewritten prefix no longer matches, so the collector logs a snapshot.
	rewritten := "LINE one\nline two\nline three\n"
	if err := os.WriteFile(path, []byte(rewritten), 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := p.Collect(ctx, src, []model.Handle{h}, true, io.Discard); err != nil || res.Logged != 1 {
		t.Fatalf("rewrite collect: %+v, %v", res, err)
	}
	obs = allObservations(t, p.Log)
	full := obs[len(obs)-1]
	if full.Kind != obslog.Snapshot || full.Offset != 0 || string(full.Content) != rewritten {
		t.Fatalf("rewrite observation = kind=%s offset=%d content=%q", full.Kind, full.Offset, full.Content)
	}
}

func TestCollectFlushesIncrementalBatches(t *testing.T) {
	old := collectFlushBytes
	collectFlushBytes = 1
	t.Cleanup(func() { collectFlushBytes = old })

	ctx := context.Background()
	p := collectProjector(t)
	src := appendSource{}
	dir := t.TempDir()
	handles := make([]model.Handle, 0, 2)
	for _, name := range []string{"a", "b"} {
		path := filepath.Join(dir, name+".jsonl")
		if err := os.WriteFile(path, []byte("hello\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		handles = append(handles, model.Handle{SourceNativeID: name, Path: path})
	}
	if res, err := p.Collect(ctx, src, handles, true, io.Discard); err != nil || res.Logged != 2 {
		t.Fatalf("collect: %+v, %v", res, err)
	}
	segs, err := p.Log.Segments(p.Log.Identity.Device)
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 2 {
		t.Fatalf("segments = %d, want 2 (one per flushed batch)", len(segs))
	}
	states, err := p.Store.CollectorStates(ctx, src.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 2 {
		t.Fatalf("collector states = %d, want 2", len(states))
	}
	if res, err := p.Collect(ctx, src, handles, true, io.Discard); err != nil || res.Logged != 0 {
		t.Fatalf("unchanged collect: %+v, %v", res, err)
	}
}
