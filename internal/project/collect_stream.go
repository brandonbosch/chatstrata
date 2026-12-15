package project

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
	"github.com/brandonbosch/chatstrata/v2/internal/obslog"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

const (
	// largeReadBytes and largeReadSlots bound how many big source payloads
	// are loaded at once across Collect's workers.
	largeReadBytes = 8 << 20
	largeReadSlots = 2
	// collectStateBatch bounds how many unchanged collector states are held
	// before they are written.
	collectStateBatch = 256
)

// collectFlushBytes bounds the changed observations held before writing a
// batch to the log; a variable so tests can lower it.
var collectFlushBytes = int64(obslog.MaxSegmentBytes)

// isLargeHandle reports whether reading h may hold a large payload: a
// database handle loaded lazily, or a file larger than largeReadBytes.
func isLargeHandle(h model.Handle) bool {
	if h.Content != nil {
		return false
	}
	if h.Load != nil {
		return true
	}
	if fi, err := os.Stat(h.Path); err == nil {
		return fi.Size() > largeReadBytes
	}
	return false
}

// appendFromTail verifies an append-only file's stored prefix by streaming
// it through the hash and reads only the new tail. ok is false when the
// prefix no longer matches and the caller must read the whole file.
func appendFromTail(h model.Handle, key obslog.Key, prev store.CollectorState, mtime float64) (collected, bool) {
	c := collected{key: key, path: h.Path}
	f, err := os.Open(h.Path)
	if err != nil {
		c.err = err
		return c, true
	}
	hasher := sha256.New()
	if _, err := io.CopyN(hasher, f, prev.Length); err != nil {
		_ = f.Close()
		return collected{}, false
	}
	if hex.EncodeToString(hasher.Sum(nil)) != prev.SHA256 {
		_ = f.Close()
		return collected{}, false
	}
	tail, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		c.err = err
		return c, true
	}
	tail = completeLines(tail)
	_, _ = hasher.Write(tail)
	c.state = store.CollectorState{
		Length: prev.Length + int64(len(tail)),
		SHA256: hex.EncodeToString(hasher.Sum(nil)),
		Mtime:  &mtime, Version: h.Version,
	}
	if len(tail) == 0 {
		return c, true
	}
	c.obs = &obslog.Observation{
		Source: key.Source, Scope: key.Scope, Locator: key.Locator,
		Path: h.Path, ProjectHint: h.Project,
		Kind: obslog.Append, Offset: prev.Length, Content: tail,
	}
	return c, true
}
