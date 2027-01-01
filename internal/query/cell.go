package query

import (
	"bytes"
	"fmt"
	"math"
	"unicode/utf8"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// cell is one value of a result: text keeps only the part that may be shown,
// with the length it had.
type cell struct {
	value any // nil, bool, int64, float64 or string
	chars int // length of the whole text
	kept  int // characters of it in value
	nul   bool
}

// Cut returns the first max characters of text and the length of all of it.
func Cut(text []byte, max int) (head string, chars int) {
	if len(text) <= max {
		return string(text), utf8.RuneCount(text)
	}
	chars = utf8.RuneCount(text)
	if chars <= max {
		return string(text), chars
	}
	end := 0
	for range max {
		_, size := utf8.DecodeRune(text[end:])
		end += size
	}
	return string(text[:end]), chars
}

// readCell copies column i, keeping at most max characters of text.
func readCell(r store.Row, i, max int) (c cell, nonFinite bool) {
	switch r.Kind(i) {
	case store.Int:
		c.value = r.Int(i)
	case store.Bool:
		if n := r.Int(i); n == 0 || n == 1 {
			c.value = n == 1
		} else {
			c.value = n
		}
	case store.Float:
		if f := r.Float(i); math.IsNaN(f) || math.IsInf(f, 0) {
			nonFinite = true
		} else {
			c.value = f
		}
	case store.Text:
		raw := r.Text(i)
		head, chars := Cut(raw, max)
		c = cell{value: head, chars: chars, kept: min(chars, max)}
		c.nul = c.kept < chars && bytes.IndexByte(raw, 0) >= 0
	case store.Blob:
		c.value = fmt.Sprintf("<blob %d bytes>", r.BlobLen(i))
	}
	return c, nonFinite
}

// shorten cuts the text further.
func (c *cell) shorten(max int) {
	if s, ok := c.value.(string); ok && c.kept > max {
		c.value, _ = Cut([]byte(s), max)
		c.kept = max
	}
}

func (c cell) cut() bool { return c.kept < c.chars }

// shown is the value as the response has it: cut text says how much is gone.
func (c cell) shown() any {
	if c.cut() {
		return fmt.Sprintf("%s…[+%d chars]", c.value, c.chars-c.kept)
	}
	return c.value
}
