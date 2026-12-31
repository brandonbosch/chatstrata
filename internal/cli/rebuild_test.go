package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// Rebuilding over an existing archive, rather than a deleted one, swaps the
// rebuilt file in.
func TestRebuildReplacesAnExistingArchive(t *testing.T) {
	root, db := fixture(t)
	run(t, "ingest", "claude_code", "--path", root, "--db", db)
	before := dump(t, db)
	run(t, "rebuild", "--db", db)
	if after := dump(t, db); !reflect.DeepEqual(before, after) {
		t.Fatal("rebuilt archive differs from the original")
	}
	if _, err := os.Stat(db + ".rebuild"); !os.IsNotExist(err) {
		t.Errorf("%s.rebuild left behind: %v", db, err)
	}
}

// While another process, like the daemon, is writing the archive, rebuild
// must refuse instead of replacing the database under it, and say who it is.
func TestRebuildRefusesWhileAnotherProcessWrites(t *testing.T) {
	ctx := context.Background()
	if p := os.Getenv("CHATSTRATA_REBUILD_WRITER"); p != "" {
		s, err := store.Open(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p+".ready", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3000; i++ {
			if _, err := os.Stat(p + ".stop"); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		return
	}

	root, db := fixture(t)
	run(t, "ingest", "claude_code", "--path", root, "--db", db)
	var out strings.Builder
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRebuildRefusesWhileAnotherProcessWrites$")
	child.Env = append(os.Environ(), "CHATSTRATA_REBUILD_WRITER="+db)
	child.Stdout, child.Stderr = &out, &out
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, err := os.Stat(db + ".ready"); err == nil {
			break
		}
		if i > 3000 {
			_ = child.Process.Kill()
			t.Fatalf("writer never started:\n%s", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	fileBefore, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	e := &env{ctx: ctx, stdout: &stdout, stderr: &stderr, lockWait: 100 * time.Millisecond}
	err = runRebuild(e, []string{"--db", db})
	if err == nil || !strings.Contains(err.Error(), "being written by another chatstrata process: pid") {
		t.Errorf("rebuild while another process writes: %v", err)
	}
	// Readers carry on meanwhile.
	run(t, "stats", "--db", db)
	if fileAfter, err := os.Stat(db); err != nil || !os.SameFile(fileBefore, fileAfter) {
		t.Errorf("rebuild replaced the archive the writer had open: %v", err)
	}
	if err := os.WriteFile(db+".stop", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("writer: %v\n%s", err, out.String())
	}
}
