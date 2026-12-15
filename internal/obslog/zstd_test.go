package obslog

import (
	"bytes"
	"io"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestCompressContentRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		data []byte
	}{
		{"small", bytes.Repeat([]byte("hello world\n"), 100)},
		{"large", bytes.Repeat([]byte("0123456789abcdef"), (2<<20)/16)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			compressed, err := compressContent(tc.data)
			if err != nil {
				t.Fatal(err)
			}
			got, err := zstdDecoder().DecodeAll(compressed, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, tc.data) {
				t.Fatalf("round trip got %d bytes, want %d", len(got), len(tc.data))
			}
		})
	}
}

func TestDecoderReadsLegacyEncodeAllFrames(t *testing.T) {
	legacy, err := zstd.NewWriter(io.Discard, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = legacy.Close() }()
	data := bytes.Repeat([]byte("legacy frame\n"), 1000)
	compressed := legacy.EncodeAll(data, nil)
	got, err := zstdDecoder().DecodeAll(compressed, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Fatal("legacy frame did not decode to the original bytes")
	}
}

func TestAppendLargeObservationRoundTrip(t *testing.T) {
	l, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte("streamed line\n"), (2<<20)/14)
	locs, err := l.Append([]*Observation{{Source: "s", Locator: "big", Kind: Snapshot, Content: content}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := l.ReadAt(locs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Content, content) {
		t.Fatalf("read back %d bytes, want %d", len(got.Content), len(content))
	}
}
