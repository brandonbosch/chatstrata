package project

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

func TestStaleCopyIsNotCollectedAgain(t *testing.T) {
	ctx := context.Background()
	p := collectProjector(t)
	src := appendSource{}
	dir := t.TempDir()
	live, stale, fork := filepath.Join(dir, "live"), filepath.Join(dir, "stale"), filepath.Join(dir, "fork")
	appendFile(t, stale, "one\n")
	appendFile(t, live, "one\ntwo\n")
	handles := []model.Handle{{SourceNativeID: "s", Path: live}, {SourceNativeID: "s", Path: stale}}
	for run, want := range []int{1, 0, 0} {
		if res, err := p.Collect(ctx, src, handles, true, io.Discard); err != nil || res.Logged != want {
			t.Fatalf("run %d: %+v, %v; want %d logged", run, res, err, want)
		}
	}
	appendFile(t, fork, "one\nTWO\n")
	if kept := dropCopies(append(handles, model.Handle{SourceNativeID: "s", Path: fork})); len(kept) != 2 {
		t.Errorf("kept %d files, want the live one and the one that differs", len(kept))
	}
}
