//go:build windows

package store

import (
	"errors"
	"os"
	"syscall"
)

// errSharingViolation is Windows' ERROR_SHARING_VIOLATION.
const errSharingViolation syscall.Errno = 32

// tryLock opens path so that nothing else can open it for writing until it is
// closed; others may still read who holds it. held means another holder has
// it.
func tryLock(path string) (f *os.File, held bool, err error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, false, err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, syscall.FILE_SHARE_READ,
		nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if errors.Is(err, errSharingViolation) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	return os.NewFile(uintptr(h), path), false, nil
}

// excludeOlder is for Unix, where the earlier versions' DuckDB lock can be
// seen; on Windows it does nothing.
func excludeOlder(string) (f *os.File, held bool, pid int, err error) {
	return nil, false, 0, nil
}
