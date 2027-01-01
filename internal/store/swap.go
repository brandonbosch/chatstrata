package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// installWait is how long Install waits for readers of the archive it
// replaces, which have at most a query timeout to finish.
const installWait = 35 * time.Second

// sidecars are the files SQLite keeps beside a database.
var sidecars = []string{"-wal", "-shm", "-journal"}

// RemoveBuild deletes a build file and what SQLite kept beside it.
func RemoveBuild(path string) {
	for _, suffix := range append([]string{""}, sidecars...) {
		_ = os.Remove(path + suffix)
	}
}

// Install puts the closed database file at src in place of the locked
// archive.
//
// A database in WAL mode can't be renamed over safely: whatever opens the new
// file would read the old file's write-ahead log. So the old database is
// first switched out of WAL mode, which waits for readers to close and
// removes its log. If they don't, or anything else fails, the archive is left
// as it was and src is kept.
func Install(ctx context.Context, lock *Lock, src string) error {
	dst := lock.db
	if resolved, err := filepath.EvalSymlinks(dst); err == nil {
		dst = resolved
	}
	if fi, err := os.Stat(src + "-wal"); err == nil && fi.Size() > 0 {
		return fmt.Errorf("install %s: it was not closed cleanly (%s-wal is left)", src, src)
	}
	if err := syncFile(src); err != nil {
		return fmt.Errorf("install %s: %w", src, err)
	}
	fi, err := os.Stat(dst)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		if err := os.Chmod(src, fi.Mode().Perm()); err != nil {
			return err
		}
	}
	// A file that isn't a database, such as an empty or damaged one, has no
	// log to fold in: whatever is beside it must not apply to the new file.
	if ok, err := checkFile(dst); err == nil && ok {
		err := leaveWAL(ctx, dst)
		switch {
		case errors.Is(err, sqlite3.CORRUPT) || errors.Is(err, sqlite3.NOTADB):
			// Replacing a damaged database is what rebuild is for.
			if err := removeSidecars(dst); err != nil {
				return err
			}
		case err != nil:
			return fmt.Errorf("replace %s: %w. The new archive was kept at %s; close what is reading the archive (queries, MCP sessions, notebooks) and run `chatstrata rebuild` again", dst, err, src)
		}
	} else if err := removeSidecars(dst); err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		err = os.Rename(src, dst)
		// Windows refuses while a reader still has the old file open.
		if err == nil || runtime.GOOS != "windows" || attempt >= 100 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("replace %s: %w. The new archive was kept at %s", dst, err, src)
	}
	_ = syncFile(filepath.Dir(dst))
	return nil
}

// removeSidecars deletes what would otherwise be read with a new file at path.
func removeSidecars(path string) error {
	for _, suffix := range sidecars {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// leaveWAL folds the write-ahead log of the database at path into it and
// switches to a rollback journal, so no log file remains.
func leaveWAL(ctx context.Context, path string) error {
	deadline := time.Now().Add(installWait)
	for {
		err := func() error {
			db, conn, err := connect(ctx, path, url.Values{}, "busy_timeout=1000")
			if err != nil {
				return err
			}
			defer func() { _ = db.Close() }()
			defer func() { _ = conn.Close() }()
			var mode string
			if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE").Scan(&mode); err != nil {
				return err
			}
			if mode != "delete" {
				return fmt.Errorf("it stayed in %s mode", mode)
			}
			return nil
		}()
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("it is still open elsewhere: %w", err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// syncFile flushes a file, or a directory's entries, to disk.
func syncFile(path string) error {
	mode := os.O_RDWR
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		mode = os.O_RDONLY
	}
	f, err := os.OpenFile(path, mode, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
