package obslog

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
)

// recordPrefixBytes is the two lengths and the checksum before each record.
const recordPrefixBytes = 12

// ErrCorrupt reports a segment record that fails its checksum or is cut short.
var ErrCorrupt = errors.New("corrupt segment")

// ReadSegment calls fn for every observation in a segment, in order. Content
// is decompressed only when withContent is set.
func (l *Log) ReadSegment(rel string, withContent bool, fn func(*Observation, Location) error) error {
	f, err := os.Open(filepath.Join(l.Root, rel))
	if err != nil {
		return fmt.Errorf("open segment: %w", err)
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 1<<20)
	magic := make([]byte, len(segmentMagic))
	if _, err := io.ReadFull(r, magic); err != nil || string(magic) != segmentMagic {
		return fmt.Errorf("%s: %w: bad header", rel, ErrCorrupt)
	}
	pos := int64(len(segmentMagic))
	for {
		o, size, err := readRecord(r, withContent)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s at %d: %w", rel, pos, err)
		}
		if err := fn(o, Location{Segment: rel, Position: pos}); err != nil {
			return err
		}
		pos += size
	}
}

// ReadAt returns the observation, with content, at a location.
func (l *Log) ReadAt(loc Location) (*Observation, error) {
	f, err := os.Open(filepath.Join(l.Root, loc.Segment))
	if err != nil {
		return nil, fmt.Errorf("open segment: %w", err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(loc.Position, io.SeekStart); err != nil {
		return nil, err
	}
	o, _, err := readRecord(bufio.NewReader(f), true)
	if err != nil {
		return nil, fmt.Errorf("%s at %d: %w", loc.Segment, loc.Position, err)
	}
	return o, nil
}

func readRecord(r io.Reader, withContent bool) (*Observation, int64, error) {
	var prefix [recordPrefixBytes]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, 0, io.EOF
		}
		return nil, 0, ErrCorrupt
	}
	headerLen := binary.BigEndian.Uint32(prefix[0:4])
	contentLen := binary.BigEndian.Uint32(prefix[4:8])
	// Segments can arrive from other devices; don't trust lengths blindly.
	if headerLen > 1<<20 || contentLen > MaxRecordBytes {
		return nil, 0, fmt.Errorf("%w: record of %d+%d bytes exceeds the limit", ErrCorrupt, headerLen, contentLen)
	}
	body := make([]byte, int(headerLen)+int(contentLen))
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, 0, ErrCorrupt
	}
	if crc32.Checksum(body, crcTable) != binary.BigEndian.Uint32(prefix[8:12]) {
		return nil, 0, ErrCorrupt
	}
	var o Observation
	if err := json.Unmarshal(body[:headerLen], &o); err != nil {
		return nil, 0, fmt.Errorf("%w: %w", ErrCorrupt, err)
	}
	if o.FormatVersion > FormatVersion {
		return nil, 0, fmt.Errorf("observation format %d is newer than this version of chatstrata supports (%d)",
			o.FormatVersion, FormatVersion)
	}
	if withContent {
		content, err := zstdDecoder().DecodeAll(body[headerLen:], nil)
		if err != nil {
			return nil, 0, fmt.Errorf("%w: %w", ErrCorrupt, err)
		}
		o.Content = content
	}
	return &o, int64(len(prefix)) + int64(len(body)), nil
}

// lastSeq returns the highest sequence number a device has written, or 0.
func (l *Log) lastSeq(device string) (uint64, error) {
	segs, err := l.Segments(device)
	if err != nil || len(segs) == 0 {
		return 0, err
	}
	newest := segs[len(segs)-1]
	last := newest.FirstSeq
	err = l.ReadSegment(newest.Path, false, func(o *Observation, _ Location) error {
		last = o.Seq
		return nil
	})
	if errors.Is(err, ErrCorrupt) {
		// A damaged newest segment must not stop collection. Sequence numbers
		// only have to increase, so skip past every record the file could hold.
		fi, serr := os.Stat(filepath.Join(l.Root, newest.Path))
		if serr != nil {
			return 0, fmt.Errorf("inspect damaged segment: %w", serr)
		}
		return newest.FirstSeq + uint64(fi.Size())/recordPrefixBytes, nil
	}
	return last, err
}
