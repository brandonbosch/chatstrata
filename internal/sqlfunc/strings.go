package sqlfunc

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ncruces/go-sqlite3"
)

// maxText caps the strings that repeat and the padding functions build.
const maxText = 1 << 20

func text(ctx sqlite3.Context, s string) error {
	ctx.ResultText(s)
	return nil
}

// caseFunc changes case for all of Unicode; SQLite's own does ASCII only.
// Whole-archive scans go through it, so ASCII takes one table-driven pass.
func caseFunc(name string, lo, hi byte, convert func(rune) rune) scalar {
	var table [256]byte
	for i := range table {
		table[i] = byte(i)
		if byte(i) >= lo && byte(i) <= hi {
			table[i] ^= 'a' - 'A'
		}
	}
	var buf []byte
	return scalar{name: name, min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		s := args[0].RawText()
		if cap(buf) < len(s) {
			buf = make([]byte, max(len(s), 4096))
		}
		out := buf[:len(s)]
		var high byte
		for i, c := range s {
			high |= c
			out[i] = table[c]
		}
		switch {
		case high >= utf8.RuneSelf:
			return text(ctx, strings.Map(convert, string(s)))
		case len(out) == 0:
			return text(ctx, "")
		}
		ctx.ResultRawText(out)
		if cap(buf) > maxText {
			buf = nil
		}
		return nil
	}}
}

// left and right count characters; a negative n drops them from the other end.
func leftRight(name string, right bool) scalar {
	return scalar{name: name, min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		n := args[1].Int()
		s := args[0].RawText()
		length := utf8.RuneCount(s)
		if n < 0 {
			n = max(length+n, 0)
		}
		n = min(n, length)
		skip := n
		if right {
			skip = length - n
		}
		cut := 0
		for ; skip > 0; skip-- {
			_, size := utf8.DecodeRune(s[cut:])
			cut += size
		}
		if right {
			return text(ctx, string(s[cut:]))
		}
		return text(ctx, string(s[:cut]))
	}}
}

func pad(name string, left bool) scalar {
	return scalar{name: name, min: 3, max: 3, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		n := max(args[1].Int(), 0)
		if n > maxText {
			return sqlite3.TOOBIG
		}
		s, fill := []rune(args[0].Text()), []rune(args[2].Text())
		if len(s) >= n || len(fill) == 0 {
			return text(ctx, string(s[:min(n, len(s))]))
		}
		padding := make([]rune, n-len(s))
		for i := range padding {
			padding[i] = fill[i%len(fill)]
		}
		if left {
			return text(ctx, string(padding)+string(s))
		}
		return text(ctx, string(s)+string(padding))
	}}
}

func predicate(name string, test func(s, sub []byte) bool) scalar {
	return scalar{name: name, min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		sub := []byte(args[1].Text())
		ctx.ResultBool(test(args[0].RawText(), sub))
		return nil
	}}
}

func digest(name string, sum func([]byte) []byte) scalar {
	return scalar{name: name, min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		return text(ctx, hex.EncodeToString(sum(args[0].RawText())))
	}}
}

// oddCase finds the letters outside ASCII that change case into ASCII ones,
// which internal/sqldialect checks before it drops a lower() or upper().
func oddCase(name, one, other string) scalar {
	a, b := []byte(one), []byte(other)
	return scalar{name: name, min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		s := args[0].RawText()
		ctx.ResultBool(bytes.Contains(s, a) || bytes.Contains(s, b))
		return nil
	}}
}

func stringFuncs() []scalar {
	return []scalar{
		oddCase("lowers_to_ascii", "\u0130", "\u212a"), oddCase("uppers_to_ascii", "\u0131", "\u017f"),
		caseFunc("lower", 'A', 'Z', unicode.ToLower),
		caseFunc("upper", 'a', 'z', unicode.ToUpper),
		leftRight("left", false), leftRight("right", true),
		pad("lpad", true), pad("rpad", false),
		predicate("contains", bytes.Contains),
		predicate("starts_with", bytes.HasPrefix), predicate("prefix", bytes.HasPrefix),
		predicate("ends_with", bytes.HasSuffix), predicate("suffix", bytes.HasSuffix),
		digest("md5", func(b []byte) []byte { s := md5.Sum(b); return s[:] }),
		digest("sha256", func(b []byte) []byte { s := sha256.Sum256(b); return s[:] }),
		{name: "split_part", min: 3, max: 3, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			sep, n := args[1].Text(), args[2].Int()
			s := args[0].Text()
			var parts []string
			if sep == "" {
				parts = []string{s}
			} else {
				parts = strings.Split(s, sep)
			}
			if n < 0 {
				n += len(parts) + 1
			}
			if n < 1 || n > len(parts) {
				return text(ctx, "")
			}
			return text(ctx, parts[n-1])
		}},
		splitFunc("string_split"), splitFunc("str_split"), splitFunc("string_to_array"),
		{name: "reverse", min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			r := []rune(args[0].Text())
			for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
				r[i], r[j] = r[j], r[i]
			}
			return text(ctx, string(r))
		}},
		{name: "repeat", min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			n := max(args[1].Int(), 0)
			s := args[0].Text()
			if len(s) > 0 && n > maxText/len(s) {
				return sqlite3.TOOBIG
			}
			return text(ctx, strings.Repeat(s, n))
		}},
	}
}

func splitFunc(name string) scalar {
	return scalar{name: name, min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		sep := args[1].Text()
		return resultJSON(ctx, strings.Split(args[0].Text(), sep))
	}}
}
