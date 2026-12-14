//go:build unix

package diag

import (
	"runtime"
	"syscall"
)

// maxRSS returns the process's peak resident set size in bytes.
func maxRSS() uint64 {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0
	}
	n := uint64(ru.Maxrss)
	if runtime.GOOS == "linux" {
		n *= 1024 // Linux reports kilobytes
	}
	return n
}
