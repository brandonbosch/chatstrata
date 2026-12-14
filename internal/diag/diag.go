// Package diag reports process memory at phase boundaries, so a long-running
// command can show where its heap grows. DuckDB's native memory is not part
// of the Go heap; the store reports that separately.
package diag

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"time"
)

// Snapshot is the Go heap and the process's peak resident set size.
type Snapshot struct {
	HeapAlloc    uint64
	HeapSys      uint64
	HeapIdle     uint64
	HeapReleased uint64
	Sys          uint64
	TotalAlloc   uint64
	NumGC        uint32
	Goroutines   int
	MaxRSS       uint64
}

// Read takes a snapshot. ReadMemStats stops the world briefly, so call it at
// phase boundaries, not in a hot loop.
func Read() Snapshot {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return Snapshot{
		HeapAlloc:    m.HeapAlloc,
		HeapSys:      m.HeapSys,
		HeapIdle:     m.HeapIdle,
		HeapReleased: m.HeapReleased,
		Sys:          m.Sys,
		TotalAlloc:   m.TotalAlloc,
		NumGC:        m.NumGC,
		Goroutines:   runtime.NumGoroutine(),
		MaxRSS:       maxRSS(),
	}
}

func (s Snapshot) String() string {
	return fmt.Sprintf("go heap=%s sys=%s idle=%s released=%s total=%s maxrss=%s gc=%d goroutines=%d",
		Bytes(s.HeapAlloc), Bytes(s.HeapSys), Bytes(s.HeapIdle), Bytes(s.HeapReleased),
		Bytes(s.TotalAlloc), Bytes(s.MaxRSS), s.NumGC, s.Goroutines)
}

// WriteHeap writes a heap profile named after label into dir and returns its
// path. It collects garbage first, so the profile shows what the phase keeps
// rather than what it allocated and dropped.
func WriteHeap(dir, label string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create profile directory: %w", err)
	}
	name := fmt.Sprintf("heap-%s-%s.pprof", slug(label), time.Now().UTC().Format("20060102T150405.000Z"))
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		return "", fmt.Errorf("create heap profile: %w", err)
	}
	defer func() { _ = f.Close() }()
	runtime.GC()
	if err := pprof.WriteHeapProfile(f); err != nil {
		return "", fmt.Errorf("write heap profile: %w", err)
	}
	return path, nil
}

// Bytes formats a byte count with binary units.
func Bytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func slug(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "profile"
	}
	return out
}
