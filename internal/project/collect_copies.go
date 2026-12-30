package project

import (
	"bytes"
	"io"
	"os"
	"sort"

	"github.com/brandonbosch/chatstrata/v2/internal/model"
)

// dropCopies removes files that are only a stale copy of another file of the
// same conversation, such as the one a git worktree leaves behind. Both share
// one collector state, so collecting the shorter would look like a rewrite and
// log the whole conversation again on every run. A file with any content of
// its own is kept.
func dropCopies(handles []model.Handle) []model.Handle {
	byID := map[string][]int{}
	for i, h := range handles {
		if h.Content == nil && h.Load == nil {
			byID[h.SourceNativeID] = append(byID[h.SourceNativeID], i)
		}
	}
	drop := map[int]bool{}
	for _, group := range byID {
		if len(group) < 2 {
			continue
		}
		size := map[int]int64{}
		for _, i := range group {
			if fi, err := os.Stat(handles[i].Path); err == nil {
				size[i] = fi.Size()
			}
		}
		sort.SliceStable(group, func(a, b int) bool { return size[group[a]] > size[group[b]] })
		for n, i := range group {
			for _, longer := range group[:n] {
				if !drop[longer] && isPrefixFile(handles[i].Path, handles[longer].Path) {
					drop[i] = true
					break
				}
			}
		}
	}
	if len(drop) == 0 {
		return handles
	}
	kept := make([]model.Handle, 0, len(handles)-len(drop))
	for i, h := range handles {
		if !drop[i] {
			kept = append(kept, h)
		}
	}
	return kept
}

// isPrefixFile reports whether long starts with everything in short. A file
// that can't be read is not a copy, so collecting it reports the error.
func isPrefixFile(short, long string) bool {
	a, err := os.Open(short)
	if err != nil {
		return false
	}
	defer func() { _ = a.Close() }()
	b, err := os.Open(long)
	if err != nil {
		return false
	}
	defer func() { _ = b.Close() }()
	const chunk = 256 << 10
	bufA, bufB := make([]byte, chunk), make([]byte, chunk)
	for {
		n, err := io.ReadFull(a, bufA)
		if n > 0 {
			if _, err := io.ReadFull(b, bufB[:n]); err != nil || !bytes.Equal(bufA[:n], bufB[:n]) {
				return false
			}
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return true
		}
		if err != nil {
			return false
		}
	}
}
