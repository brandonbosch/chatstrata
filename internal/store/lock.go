package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// DefaultLockWait is how long a command waits for another writer.
const DefaultLockWait = 10 * time.Second

// ErrBusy means another process is writing the archive.
var ErrBusy = errors.New("the archive is being written by another chatstrata process")

// Lock is the archive's writer lock: whoever holds it may write the database
// and the observation log beside it (ADR 0016). The operating system drops it
// when the process ends, however it ends, so a lock file left behind by a
// crash is harmless.
type Lock struct {
	db string
	f  *os.File
	// older keeps an earlier version from opening its DuckDB file meanwhile.
	older *os.File
}

// LockHolder is what the holder of a lock wrote into the lock file.
type LockHolder struct {
	PID     int       `json:"pid"`
	Command string    `json:"command"`
	Started time.Time `json:"started"`
}

func (h LockHolder) String() string {
	if h.PID == 0 {
		return "an unknown process"
	}
	return fmt.Sprintf("pid %d (`chatstrata %s`), running for %s",
		h.PID, h.Command, time.Since(h.Started).Round(time.Second))
}

// LockPath is the lock file of an archive.
func LockPath(dbPath string) string { return sibling(dbPath, ".lock") }

// AcquireLock takes the writer lock of the archive at dbPath, waiting up to
// wait for another holder to finish.
func AcquireLock(ctx context.Context, dbPath string, wait time.Duration) (*Lock, error) {
	path := LockPath(dbPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create archive directory: %w", err)
	}
	deadline := time.Now().Add(wait)
	for {
		f, held, err := tryLock(path)
		if err != nil {
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		var holder string
		if held {
			holder = fmt.Sprintf("%s holds %s", Holder(dbPath), path)
		} else {
			older, olderHeld, pid, err := excludeOlder(dbPath)
			if err != nil {
				_ = f.Close()
				return nil, fmt.Errorf("lock %s: %w", dbPath, err)
			}
			if !olderHeld {
				l := &Lock{db: dbPath, f: f, older: older}
				l.describe()
				return l, nil
			}
			_ = f.Close()
			holder = fmt.Sprintf("an earlier chatstrata version (pid %d) has %s open", pid, sibling(dbPath, ".duckdb"))
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("%w: %s. Wait for it to finish and try again", ErrBusy, holder)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// describe records who holds the lock. It only informs error messages, so a
// failure to write it is ignored.
func (l *Lock) describe() {
	command := ""
	// Only the subcommand: arguments can hold a pairing code.
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	b, err := json.Marshal(LockHolder{PID: os.Getpid(), Command: command, Started: time.Now().UTC()})
	if err != nil {
		return
	}
	if l.f.Truncate(0) == nil {
		_, _ = l.f.WriteAt(b, 0)
	}
}

// Path is the archive the lock belongs to.
func (l *Lock) Path() string { return l.db }

// Release gives the lock up. The lock file stays: removing it could let two
// processes lock different files of the same name.
func (l *Lock) Release() {
	if l.f != nil {
		_ = l.f.Truncate(0)
		_ = l.f.Close()
		l.f = nil
	}
	if l.older != nil {
		_ = l.older.Close()
		l.older = nil
	}
}

// Holder reports who holds, or last held, the writer lock of an archive.
func Holder(dbPath string) LockHolder {
	var h LockHolder
	f, err := os.Open(LockPath(dbPath))
	if err != nil {
		return h
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil || json.Unmarshal(b, &h) != nil {
		return LockHolder{}
	}
	return h
}

// Locked reports whether another holder has the writer lock right now.
func Locked(dbPath string) bool {
	path := LockPath(dbPath)
	if _, err := os.Stat(path); err != nil {
		return false
	}
	f, held, err := tryLock(path)
	if err == nil && !held {
		_ = f.Close()
	}
	return held
}
