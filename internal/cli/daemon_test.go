package cli

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func TestDaemonDebugLogsMemoryAndWritesProfiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	db := filepath.Join(t.TempDir(), "archive.duckdb")
	profiles := t.TempDir()
	var out bytes.Buffer
	logger := log.New(&out, "", 0)
	e := &env{ctx: context.Background(), stdout: &out, stderr: &out}
	if err := daemonRun(e, db, logger, true, profiles); err != nil {
		t.Fatalf("daemon run: %v\n%s", err, out.String())
	}
	logged := out.String()
	for _, want := range []string{
		"debug: open", "debug: collect", "debug: project", "debug: run",
		"go heap=", "maxrss=", "duckdb ",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("debug output missing %q:\n%s", want, logged)
		}
	}

	entries, err := os.ReadDir(profiles)
	if err != nil {
		t.Fatal(err)
	}
	var heaps int
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "heap-") && strings.HasSuffix(entry.Name(), ".pprof") {
			heaps++
		}
	}
	if heaps < 4 {
		t.Errorf("wrote %d heap profiles, want open, collect, project and run; files: %v", heaps, entries)
	}
}

func TestDaemonMemoryLimitFlag(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(store.MemoryLimitEnv, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	code := Run(ctx, []string{
		"daemon", "--once", "--debug", "--memory-limit", "512MB",
		"--db", filepath.Join(t.TempDir(), "archive.duckdb"),
	}, &out, &out)
	if code != 0 {
		t.Fatalf("daemon --once exited %d:\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "/ 488.2 MiB") {
		t.Fatalf("DuckDB limit not applied:\n%s", out.String())
	}
}

func TestFatalDatabaseError(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{errors.New("select targets: FATAL Error: Failed: database has been invalidated because of a previous fatal error"), true},
		{errors.New("update search index: Out of Memory Error"), false},
		{errors.New("context canceled"), false},
	} {
		if got := fatalDatabaseError(c.err); got != c.want {
			t.Errorf("fatalDatabaseError(%q) = %v, want %v", c.err, got, c.want)
		}
	}
}

func TestDaemonOnceExitsAfterOneCycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	code := Run(ctx, []string{"daemon", "--once", "--db", filepath.Join(t.TempDir(), "archive.duckdb")}, &out, &out)
	if code != 0 {
		t.Fatalf("daemon --once exited %d:\n%s", code, out.String())
	}
}
