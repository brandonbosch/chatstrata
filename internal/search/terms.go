package search

import (
	"strings"
	"unicode"
)

// term is one word or quoted phrase of a search.
type term struct {
	text   string
	prefix bool
}

// parse splits a query into words and "quoted phrases"; a trailing * marks a
// prefix.
func parse(q string) []term {
	var out []term
	add := func(text string, prefix bool) {
		if strings.HasSuffix(text, "*") {
			text, prefix = strings.TrimRight(text, "*"), true
		}
		if strings.TrimSpace(text) != "" {
			out = append(out, term{text, prefix})
		}
	}
	for q = strings.TrimSpace(q); q != ""; q = strings.TrimSpace(q) {
		if q[0] == '"' {
			if end := strings.IndexByte(q[1:], '"'); end >= 0 {
				phrase := q[1 : end+1]
				q = q[end+2:]
				prefix := strings.HasPrefix(q, "*")
				q = strings.TrimPrefix(q, "*")
				add(phrase, prefix)
				continue
			}
			q = q[1:]
			continue
		}
		end := strings.IndexFunc(q, unicode.IsSpace)
		if end < 0 {
			end = len(q)
		}
		add(q[:end], false)
		q = q[end:]
	}
	return out
}

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

func indexable(t term) bool { return strings.IndexFunc(t.text, wordRune) >= 0 }

// match writes the FTS5 expression, every term quoted so that no character in
// it is read as syntax. It is empty if no term has a word to look up.
func match(terms []term, op string) string {
	var parts []string
	for _, t := range terms {
		if !indexable(t) {
			continue
		}
		p := `"` + strings.ReplaceAll(strings.ReplaceAll(t.text, "\x00", " "), `"`, `""`) + `"`
		if t.prefix {
			p += "*"
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, " "+op+" ")
}

// ignored are terms whose punctuation the word index drops in a way that
// changes what they match, as C++ matching C.
func ignored(terms []term) []string {
	var out []string
	for _, t := range terms {
		if indexable(t) && (strings.HasSuffix(t.text, "+") || strings.HasSuffix(t.text, "#")) {
			out = append(out, t.text)
		}
	}
	return out
}
