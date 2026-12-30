package project

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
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

// split prepares the observation for the log. Content too large to store
// fails this conversation only, not the whole collection.
func (c *collected) split() {
	if c.err != nil || c.obs == nil {
		return
	}
	c.parts = obslog.Split(c.obs, c.before)
	for _, part := range c.parts {
		if err := obslog.CheckSize(part.Content); err != nil {
			c.err, c.obs, c.parts = err, nil, nil
			return
		}
	}
}

// readTail streams the first length bytes of a file through a hash and, if
// they still have the expected one, returns the complete lines after them and
// the hash so far. ok is false when the caller must read the whole file.
func readTail(path string, length int64, sha string) (tail []byte, prefix hash.Hash, ok bool, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = f.Close() }()
	prefix = sha256.New()
	if _, err := io.CopyN(prefix, f, length); err != nil || hex.EncodeToString(prefix.Sum(nil)) != sha {
		return nil, nil, false, nil // rewritten, not failed
	}
	tail, err = io.ReadAll(f)
	return completeLines(tail), prefix, err == nil, err
}

// appendFromTail logs only what a file gained since its stored prefix. ok is
// false when the prefix no longer matches and the caller must read it all.
func appendFromTail(src model.Source, h model.Handle, key obslog.Key, prev store.CollectorState, mtime float64) (collected, bool) {
	c := collected{key: key, path: h.Path}
	tail, prefix, ok, err := readTail(h.Path, prev.Length, prev.SHA256)
	if err != nil {
		c.err = err
		return c, true
	}
	if !ok {
		return collected{}, false
	}
	if !src.AppendOnly() {
		if c.before, err = cloneHash(prefix); err != nil {
			c.err = err
			return c, true
		}
	}
	_, _ = prefix.Write(tail)
	c.state = store.CollectorState{
		Length: prev.Length + int64(len(tail)),
		SHA256: hex.EncodeToString(prefix.Sum(nil)),
		Mtime:  &mtime, Version: h.Version,
	}
	if len(tail) > 0 {
		c.obs = &obslog.Observation{
			Source: key.Source, Scope: key.Scope, Locator: key.Locator,
			Path: h.Path, ProjectHint: h.Project,
			Kind: obslog.Append, Offset: prev.Length, Content: tail,
		}
	}
	return c, true
}

// completeLines drops a trailing line that is still being written. A final
// line without a newline counts as complete only if it is a whole JSON value.
func completeLines(data []byte) []byte {
	i := bytes.LastIndexByte(data, '\n')
	tail := data[i+1:]
	if len(bytes.TrimSpace(tail)) == 0 || json.Valid(tail) {
		return data
	}
	return data[:i+1]
}
