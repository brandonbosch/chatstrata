package cli

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDaemonDebugLogsMemoryAndWritesProfiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	db := filepath.Join(t.TempDir(), "archive.sqlite")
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
		"go heap=", "maxrss=",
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

// Installed schedules of earlier versions pass --memory-limit and name the
// DuckDB file; both keep working.
func TestDaemonAcceptsOldScheduleFlags(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out, errs bytes.Buffer
	dir := t.TempDir()
	code := Run(ctx, []string{
		"daemon", "--once", "--memory-limit", "512MB", "--db", filepath.Join(dir, "archive.duckdb"),
	}, &out, &errs)
	if code != 0 || errs.Len() > 0 {
		t.Fatalf("daemon --once exited %d:\n%s%s", code, out.String(), errs.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "archive.sqlite")); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonOnceExitsAfterOneCycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var out bytes.Buffer
	code := Run(ctx, []string{"daemon", "--once", "--db", filepath.Join(t.TempDir(), "archive.sqlite")}, &out, &out)
	if code != 0 {
		t.Fatalf("daemon --once exited %d:\n%s", code, out.String())
	}
}
