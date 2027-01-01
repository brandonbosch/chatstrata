package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// ErrNoArchive means nothing has been collected yet.
var ErrNoArchive = errors.New("no archive yet; run `chatstrata ingest` first")

// ErrNotBuilt means the observation log exists but the database built from it
// doesn't, as after an upgrade from the DuckDB archive.
var ErrNotBuilt = errors.New("the archive database has not been built from the log yet")

// sqliteMagic starts every SQLite database file.
const sqliteMagic = "SQLite format 3\x00"

// checkFile reports whether path holds a database, and fails on a file that
// is something else. A missing or empty file is not yet a database.
func checkFile(path string) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 16)
	n, err := io.ReadFull(f, head)
	switch {
	case n == 0 && errors.Is(err, io.EOF):
		return false, nil
	case string(head[:n]) == sqliteMagic:
		return true, nil
	case n >= 12 && string(head[8:12]) == "DUCK":
		return false, fmt.Errorf("%s is a DuckDB archive from an earlier version, which this one doesn't read; point --db (or CHATSTRATA_GO_DB) at a .sqlite path and it is rebuilt from the log beside it", path)
	}
	return false, fmt.Errorf("%s is not a SQLite database; move it away and run `chatstrata rebuild`", path)
}

// Exists reports whether the archive database has been created.
func Exists(path string) (bool, error) { return checkFile(path) }

// LogHasSegments reports whether the observation log in logDir holds
// anything.
func LogHasSegments(logDir string) bool {
	segments, err := filepath.Glob(filepath.Join(globEscape(logDir), "devices", "*", "*.seg"))
	return err == nil && len(segments) > 0
}

func globEscape(path string) string {
	if os.PathSeparator == '\\' {
		return path // Windows globbing has no escape character
	}
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(path)
}

// OpenReadOnly opens an existing archive for reading. It works while another
// process writes: reads see the last committed state.
func OpenReadOnly(ctx context.Context, path string) (*Store, error) {
	ok, err := checkFile(path)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, notReady(path)
	}
	db, conn, err := connect(ctx, path, url.Values{"mode": {"ro"}},
		"busy_timeout=5000", "query_only=ON", "cache_size=-16384", "temp_store=FILE", "soft_heap_limit=67108864")
	if err != nil {
		return nil, err
	}
	s := &Store{DB: db, conn: conn, Path: path}
	all, err := allMigrations()
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	switch current, latest := s.SchemaVersion(ctx), all[len(all)-1].version; {
	case current == 0:
		_ = s.Close()
		return nil, notReady(path)
	case current > latest:
		_ = s.Close()
		return nil, newerSchema(path, current, latest)
	}
	return s, nil
}

// notReady explains why there is no database to read.
func notReady(path string) error {
	if !LogHasSegments(LogDir(path)) {
		return ErrNoArchive
	}
	if Locked(path) {
		return fmt.Errorf("%w: %s is building it now; try again when it finishes", ErrNotBuilt, Holder(path))
	}
	return fmt.Errorf("%w; run `chatstrata rebuild` (or any command that writes the archive)", ErrNotBuilt)
}
