package store

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// childWriter is the child half of the cross-process tests: with
// CHATSTRATA_WRITER_CHILD set it opens that archive, commits one value, leaves
// a second in an open transaction, signals <path>.ready and waits to be told
// to stop or killed. It reports whether it ran as the child.
func childWriter(t *testing.T) bool {
	t.Helper()
	p := os.Getenv("CHATSTRATA_WRITER_CHILD")
	if p == "" {
		return false
	}
	ctx := context.Background()
	s, err := Open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `INSERT OR REPLACE INTO meta VALUES ('committed', 'yes')`); err != nil {
		t.Fatal(err)
	}
	err = s.Atomic(ctx, func() error {
		if _, err := s.Exec(ctx, `INSERT INTO meta VALUES ('uncommitted', 'yes')`); err != nil {
			return err
		}
		// Enough to spill into the write-ahead log before any commit.
		if _, err := s.Exec(ctx, `
			WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 20000)
			INSERT INTO indexed_segments SELECT printf('%d-%.2000c', i, 'x') FROM n`); err != nil {
			return err
		}
		if err := os.WriteFile(p+".ready", nil, 0o600); err != nil {
			return err
		}
		for i := 0; i < 2000; i++ {
			if _, err := os.Stat(p + ".stop"); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return true
}

// startWriter runs test (which must call childWriter first) in a child
// process, and waits until it is in the middle of writing.
func startWriter(t *testing.T, test, path string) *exec.Cmd {
	t.Helper()
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+test+"$")
	child.Env = append(os.Environ(), "CHATSTRATA_WRITER_CHILD="+path)
	child.Stdout, child.Stderr = io.Discard, io.Discard
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; ; i++ {
		if _, err := os.Stat(path + ".ready"); err == nil {
			return child
		}
		if i > 3000 {
			_ = child.Process.Kill()
			t.Fatal("child writer never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func metaValue(t *testing.T, s *Store, key string) string {
	t.Helper()
	var v string
	_ = s.conn.QueryRowContext(context.Background(), `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	return v
}

// A second writer is refused and told who holds the archive, readers see the
// last commit while it writes, and killing it loses only what it had not
// committed.
func TestWriterInAnotherProcess(t *testing.T) {
	if childWriter(t) {
		return
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a.sqlite")
	child := startWriter(t, "TestWriterInAnotherProcess", path)

	_, err := AcquireLock(ctx, path, 200*time.Millisecond)
	if !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "pid "+strconv.Itoa(child.Process.Pid)) {
		t.Fatalf("second writer: %v", err)
	}
	if !Locked(path) {
		t.Fatal("Locked = false while a writer holds the archive")
	}
	r, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if got := metaValue(t, r, "committed") + "/" + metaValue(t, r, "uncommitted"); got != "yes/" {
		t.Fatalf("reader during a write saw %q", got)
	}
	_ = r.Close()

	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = child.Wait()
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("open after the writer was killed: %v", err)
	}
	defer func() { _ = s.Close() }()
	if got := metaValue(t, s, "committed") + "/" + metaValue(t, s, "uncommitted"); got != "yes/" {
		t.Fatalf("after the kill: %q", got)
	}
	if err := s.CheckIntegrity(ctx); err != nil {
		t.Fatal(err)
	}
}

// Installing a new database waits for readers of the old one, and leaves the
// old one in place when they don't close.
func TestInstall(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "a.sqlite")
	build := func(name, value string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		s, err := OpenBuild(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.conn.ExecContext(ctx, `INSERT INTO meta VALUES ('v', ?)`, value); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}
	read := func() string {
		t.Helper()
		r, err := OpenReadOnly(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		return metaValue(t, r, "v")
	}
	install := func(src string) error {
		lock, err := AcquireLock(ctx, path, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Release()
		return Install(ctx, lock, src)
	}

	if err := install(build("one", "1")); err != nil {
		t.Fatal(err)
	}
	// Leave the current archive with a write-ahead log.
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := OpenReadOnly(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.conn.ExecContext(ctx, `UPDATE meta SET value = 'changed' WHERE key = 'v'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	two := build("two", "2")
	done := make(chan error, 1)
	go func() { done <- install(two) }()
	select {
	case err := <-done:
		t.Fatalf("installed while a reader had the old database open: %v", err)
	case <-time.After(1500 * time.Millisecond):
	}
	if got := metaValue(t, reader, "v"); got != "changed" {
		t.Fatalf("reader sees %q", got)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// The old write-ahead log must not survive to be read with the new file.
	for _, suffix := range sidecars {
		if _, err := os.Stat(path + suffix); err == nil {
			t.Errorf("%s is left", path+suffix)
		}
	}
	if got := read(); got != "2" {
		t.Fatalf("after install: %q", got)
	}
}

func TestResolvePathMapsDuckDB(t *testing.T) {
	got, err := ResolvePath("/x/chatstrata-go.duckdb")
	if err != nil || got != "/x/chatstrata-go.sqlite" {
		t.Fatalf("ResolvePath = %q, %v", got, err)
	}
}

func TestOpenRejectsDuckDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	if err := os.WriteFile(path, append(make([]byte, 8), []byte("DUCK0000")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), path); err == nil || !strings.Contains(err.Error(), "DuckDB") {
		t.Fatalf("Open = %v", err)
	}
}

func TestTimeRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	at := time.Date(2026, 3, 4, 5, 6, 7, 123456789, time.FixedZone("x", 3600))
	// A local time.Time bound without FormatTime must not be stored.
	if _, err := s.conn.ExecContext(ctx, `UPDATE sources SET last_ingested = ?`, at); err == nil {
		t.Fatal("a non-UTC time was stored")
	}
	for _, bound := range []any{TimeOf(&at), at.UTC()} {
		if _, err := s.conn.ExecContext(ctx, `UPDATE sources SET last_ingested = ?`, bound); err != nil {
			t.Fatal(err)
		}
		var text string
		var back Time
		if err := s.conn.QueryRowContext(ctx, `SELECT last_ingested, last_ingested FROM sources`).Scan(&text, &back); err != nil {
			t.Fatal(err)
		}
		if text != "2026-03-04 04:06:07.123456Z" || !back.Time.Equal(at.Truncate(time.Microsecond)) {
			t.Fatalf("stored %q, read %v", text, back.Time)
		}
	}
}
