//go:build unix

package store

import (
	"errors"
	"os"
	"syscall"
)

// tryLock opens and locks path without waiting. held means another holder has
// it.
func tryLock(path string) (f *os.File, held bool, err error) {
	f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return f, false, nil
}

// excludeOlder shares a lock on the DuckDB file of an earlier version, when
// there is one beside the archive. Those versions don't know the lock file but
// write the same log while they hold an exclusive lock on that file, so this
// keeps the two from writing at once during an upgrade. held means one has it
// open now; pid is that process.
func excludeOlder(dbPath string) (f *os.File, held bool, pid int, err error) {
	f, err = os.Open(sibling(dbPath, ".duckdb"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, 0, nil
	}
	if err != nil {
		return nil, false, 0, err
	}
	lock := syscall.Flock_t{Type: syscall.F_RDLCK}
	err = syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lock)
	if err == nil {
		return f, false, 0, nil
	}
	if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
		lock = syscall.Flock_t{Type: syscall.F_RDLCK}
		if syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lock) == nil {
			pid = int(lock.Pid)
		}
		held, err = true, nil
	}
	_ = f.Close()
	return nil, held, pid, err
}
