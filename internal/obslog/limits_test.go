package obslog

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// incompressible returns n bytes that zstd can only shrink to about 3/4.
func incompressible(t *testing.T, n int) []byte {
	t.Helper()
	raw := make([]byte, n*3/4)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	return []byte(base64.StdEncoding.EncodeToString(raw))
}

// A 57 MB transcript compressed to 32.6 MiB was written, then refused by a
// reader with a lower limit, which stopped collection for days.
func TestWhateverIsWrittenCanBeRead(t *testing.T) {
	l, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	content := incompressible(t, 46<<20)
	locs, err := l.Append([]*Observation{{Source: "s", Locator: "a", Kind: Snapshot, Content: content}})
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(l.Root, locs[0].Segment)); fi.Size() <= 32<<20 {
		t.Fatalf("segment is %d bytes; the test needs more than the old limit", fi.Size())
	}
	if o, err := l.ReadAt(locs[0]); err != nil || !bytes.Equal(o.Content, content) {
		t.Fatalf("read back: %v", err)
	}
	if _, err := l.Append([]*Observation{{Source: "s", Locator: "a", Kind: Snapshot, Content: incompressible(t, 68<<20)}}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversized append: err = %v, want ErrTooLarge", err)
	}
}

func TestOpenSurvivesDamagedNewestSegment(t *testing.T) {
	root := t.TempDir()
	l, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	var obs []*Observation
	for range 5 {
		obs = append(obs, &Observation{Source: "s", Locator: "a", Kind: Snapshot, Content: []byte("x")})
	}
	locs, err := l.Append(obs)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, locs[0].Segment)
	b, _ := os.ReadFile(path)
	b[len(segmentMagic)+recordPrefixBytes] ^= 0xff
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	l, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	next := &Observation{Source: "s", Locator: "a", Kind: Snapshot, Content: []byte("y")}
	if _, err := l.Append([]*Observation{next}); err != nil {
		t.Fatal(err)
	}
	if next.Seq <= 5 {
		t.Errorf("sequence %d may already be used by the damaged segment", next.Seq)
	}
}

func TestSplitCutsAtNewlinesAndChains(t *testing.T) {
	content := []byte("aaaa\nbb\ncccccccccccc\nd\n")
	before := sha256.New()
	parts := split(&Observation{Kind: Snapshot, Content: content}, before, 8)
	var got []byte
	for i, p := range parts {
		sum := sha256.Sum256(got)
		if p.Offset != int64(len(got)) || p.Content[len(p.Content)-1] != '\n' {
			t.Errorf("part %d: offset %d content %q", i, p.Offset, p.Content)
		}
		if i == 0 && (p.Kind != Snapshot || p.Base != "") {
			t.Errorf("first part = %+v", p)
		}
		if i > 0 && (p.Kind != Append || p.Base != hex.EncodeToString(sum[:])) {
			t.Errorf("part %d = %+v", i, p)
		}
		got = append(got, p.Content...)
	}
	if !bytes.Equal(got, content) || len(parts) != 3 {
		t.Errorf("%d parts rejoin to %q", len(parts), got)
	}
	if parts := split(&Observation{Kind: Snapshot, Content: []byte("no newline here")}, nil, 4); len(parts) != 1 {
		t.Errorf("content without newlines was split into %d", len(parts))
	}
}
