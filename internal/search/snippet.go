package search

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const snippetChars = 240

type span struct{ from, to, needle int }

// needles are the lower-case strings to mark: each term, and for word search
// its words with common endings removed so that "running" marks "run".
func needles(terms []term, stem bool) []string {
	var out []string
	for _, t := range terms {
		if !stem || !indexable(t) {
			out = append(out, strings.ToLower(t.text))
			continue
		}
		for _, w := range strings.FieldsFunc(strings.ToLower(t.text), func(r rune) bool { return !wordRune(r) }) {
			for _, suffix := range []string{"ing", "ed", "es", "s"} {
				if s, ok := strings.CutSuffix(w, suffix); ok && len(s) >= 3 {
					w = s
					break
				}
			}
			out = append(out, w)
		}
	}
	return out
}

// payloadNeedles also mark the whole query where payload has it as written.
func payloadNeedles(terms []term) []string {
	words := needles(terms, false)
	if len(words) < 2 {
		return words
	}
	return append([]string{strings.Join(words, " ")}, words...)
}

// foldPrefix returns how many bytes of text match needle ignoring case.
func foldPrefix(text []byte, needle string) (int, bool) {
	n := 0
	for _, want := range needle {
		r, size := utf8.DecodeRune(text[n:])
		if size == 0 || unicode.ToLower(r) != want {
			return 0, false
		}
		n += size
	}
	return n, true
}

// find locates needles in text. With stems, a match starts a word and runs to
// its end.
func find(text []byte, needles []string, stem bool) []span {
	var out []span
	var per = make([]int, len(needles))
	prev := rune(' ')
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRune(text[i:])
		if !stem || !wordRune(prev) {
			for k, needle := range needles {
				if needle == "" || per[k] >= 100 {
					continue
				}
				n, ok := foldPrefix(text[i:], needle)
				if !ok {
					continue
				}
				end := i + n
				for stem && end < len(text) {
					next, s := utf8.DecodeRune(text[end:])
					if !wordRune(next) {
						break
					}
					end += s
				}
				per[k]++
				out = append(out, span{i, end, k})
				break
			}
		}
		prev, i = r, i+size
	}
	return out
}

// snippet is about 240 characters of text around the place where most terms
// occur together, with the matches marked « ». Only that part is copied.
func snippet(text []byte, needles []string, stem bool) string {
	spans := find(text, needles, stem)
	best, most := 0, 0
	for i := range spans {
		seen := map[int]bool{}
		for _, s := range spans[i:] {
			if s.from-spans[i].from > snippetChars*3/4 {
				break
			}
			seen[s.needle] = true
		}
		if len(seen) > most {
			best, most = i, len(seen)
		}
	}
	at := 0
	if len(spans) > 0 {
		at = spans[best].from
	}
	from := at
	for n := 0; n < snippetChars/3 && from > 0; n++ {
		_, size := utf8.DecodeLastRune(text[:from])
		from -= size
	}
	to := from
	for n := 0; n < snippetChars && to < len(text); n++ {
		_, size := utf8.DecodeRune(text[to:])
		to += size
	}
	var b strings.Builder
	if from > 0 {
		b.WriteString("…")
	}
	pos := from
	for _, s := range spans {
		if s.from < pos || s.from >= to {
			continue
		}
		end := min(s.to, to)
		b.Write(text[pos:s.from])
		b.WriteString("«")
		b.Write(text[s.from:end])
		b.WriteString("»")
		pos = end
	}
	b.Write(text[pos:max(pos, to)])
	if to < len(text) {
		b.WriteString("…")
	}
	return flatten(b.String())
}

// flatten puts text on one line.
func flatten(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

// unescape undoes the JSON escapes most common in payload text.
var unescape = strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&", `\n`, " ", `\t`, " ", `\"`, `"`)

func unique(s []string) []string {
	slices.Sort(s)
	return slices.Compact(s)
}
