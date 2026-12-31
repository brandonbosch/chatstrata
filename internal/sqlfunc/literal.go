package sqlfunc

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"
)

// literal is a string to find, with the regexp package's idea of ignoring case
// when fold is set. Finding one is far cheaper than running a regexp.
type literal struct {
	exact  []byte
	fold   bool
	runes  []rune
	anchor int      // index in runes of the rarest rune
	starts [][]byte // every spelling of that rune
}

// common orders ASCII from most to least frequent, to pick a selective anchor.
const common = " etaoinsrhldcumfpgwybvkxjqz"

func newLiteral(runes []rune, fold bool) (literal, bool) {
	for _, r := range runes {
		if r == utf8.RuneError {
			return literal{}, false
		}
	}
	l := literal{exact: []byte(string(runes)), fold: fold, runes: append([]rune(nil), runes...)}
	if !fold {
		return l, len(runes) > 0
	}
	best := -1
	for i, r := range runes {
		rank := strings.IndexRune(common, unicode.ToLower(r))
		if rank < 0 {
			rank = len(common) / 2
			if r > unicode.MaxASCII {
				rank = len(common) + 1
			}
		}
		if rank > best {
			best, l.anchor = rank, i
		}
	}
	if best < 0 {
		return literal{}, false
	}
	first := runes[l.anchor]
	for r := first; ; {
		l.starts = append(l.starts, utf8.AppendRune(nil, r))
		if r = unicode.SimpleFold(r); r == first {
			return l, true
		}
	}
}

func sameFold(a, b rune) bool {
	if a == b {
		return true
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}

// around reports whether the literal lies where its anchor rune was found,
// from s[at] to s[next].
func (l *literal) around(s []byte, at, next int) bool {
	for _, want := range l.runes[l.anchor+1:] {
		r, n := utf8.DecodeRune(s[next:])
		if n == 0 || !sameFold(want, r) {
			return false
		}
		next += n
	}
	for i := l.anchor - 1; i >= 0; i-- {
		r, n := utf8.DecodeLastRune(s[:at])
		if n == 0 || !sameFold(l.runes[i], r) {
			return false
		}
		at -= n
	}
	return true
}

func (l *literal) in(s []byte) bool {
	if !l.fold {
		return bytes.Contains(s, l.exact)
	}
	for _, start := range l.starts {
		for from := 0; from < len(s); {
			var i int
			if len(start) == 1 {
				i = bytes.IndexByte(s[from:], start[0])
			} else {
				i = bytes.Index(s[from:], start)
			}
			if i < 0 {
				break
			}
			at := from + i
			if l.around(s, at, at+len(start)) {
				return true
			}
			from = at + 1
		}
	}
	return false
}
