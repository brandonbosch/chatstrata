//go:build unix

package store

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// An earlier version writing its DuckDB file also writes the log, so it counts
// as the writer: the child locks the file as DuckDB does.
func TestEarlierVersionHoldsTheArchive(t *testing.T) {
	if p := os.Getenv("CHATSTRATA_DUCKDB_HOLDER"); p != "" {
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &syscall.Flock_t{Type: syscall.F_WRLCK}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p+".ready", nil, 0o600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		return
	}
	ctx := context.Background()
	dir := t.TempDir()
	old := filepath.Join(dir, "a.duckdb")
	if err := os.WriteFile(old, []byte("duck"), 0o600); err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestEarlierVersionHoldsTheArchive$")
	child.Env = append(os.Environ(), "CHATSTRATA_DUCKDB_HOLDER="+old)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill() }()
	for i := 0; ; i++ {
		if _, err := os.Stat(old + ".ready"); err == nil {
			break
		}
		if i > 1000 {
			t.Fatal("holder never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	db := filepath.Join(dir, "a.sqlite")
	_, err := AcquireLock(ctx, db, 0)
	if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "pid "+strconv.Itoa(child.Process.Pid)) {
		t.Fatalf("AcquireLock = %v", err)
	}
	_ = child.Process.Kill()
	_ = child.Wait()
	lock, err := AcquireLock(ctx, db, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	lock.Release()
}
