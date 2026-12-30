package obslog

import (
	"bytes"
	"encoding/hex"
	"errors"
	"hash"
)

// ErrTooLarge reports content that doesn't fit in one record.
var ErrTooLarge = errors.New("observation is too large for the log")

// Split divides a large observation into consecutive ones of at most about
// MaxSegmentBytes, cutting only after newlines so that no JSON line (or secret
// inside one) straddles two records. The first keeps o's kind; the rest append
// to it. Content without newlines stays whole.
//
// before is nil for append-only sources. For a source logged as snapshots it
// is a SHA-256 over the content preceding o.Offset; it sets Base on every
// Append and is advanced past o's content.
func Split(o *Observation, before hash.Hash) []*Observation {
	return split(o, before, MaxSegmentBytes)
}

func split(o *Observation, before hash.Hash, limit int) []*Observation {
	var out []*Observation
	rest, offset, kind := o.Content, o.Offset, o.Kind
	for {
		cut := len(rest)
		if cut > limit {
			if i := bytes.LastIndexByte(rest[:limit], '\n'); i >= 0 {
				cut = i + 1
			} else if i := bytes.IndexByte(rest, '\n'); i >= 0 {
				cut = i + 1
			}
		}
		part := *o
		part.Kind, part.Content, part.Offset = kind, rest[:cut:cut], offset
		if before != nil {
			if kind == Append {
				part.Base = hex.EncodeToString(before.Sum(nil))
			}
			_, _ = before.Write(part.Content)
		}
		out = append(out, &part)
		if cut == len(rest) {
			return out
		}
		rest, offset, kind = rest[cut:], offset+int64(cut), Append
	}
}

// CheckSize reports ErrTooLarge if content can't be stored in one record.
// Only content above the limit is compressed to find out.
func CheckSize(content []byte) error {
	if len(content) <= MaxRecordBytes {
		return nil
	}
	compressed, err := compressContent(content)
	if err != nil {
		return err
	}
	if len(compressed) > MaxRecordBytes {
		return ErrTooLarge
	}
	return nil
}
