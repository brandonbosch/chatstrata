package sqldialect

import (
	"regexp"
	"strings"
	"unicode"
)

func nonASCIILetter(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII && (unicode.ToLower(r) != r || unicode.ToUpper(r) != r) {
			return true
		}
	}
	return false
}

// likeRegexp turns a LIKE pattern into an anchored case-insensitive regexp.
func likeRegexp(pattern, escape string) string {
	var b strings.Builder
	b.WriteString("(?is)^")
	literal := false
	for _, r := range pattern {
		switch {
		case literal:
			b.WriteString(regexp.QuoteMeta(string(r)))
			literal = false
		case escape != "" && string(r) == escape:
			literal = true
		case r == '%':
			b.WriteString(".*")
		case r == '_':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	return b.String()
}

// like translates ILIKE and the PostgreSQL ~~ operators. SQLite's LIKE already
// ignores the case of ASCII letters, and only of those.
func (t *translator) like(seq []*node, i int) ([]*node, int, *Error) {
	n := seq[i]
	insensitive := n.is("ILIKE") || n.op("~~*", "!~~*")
	not := n.op("!~~", "!~~*")
	lit := at(seq, i+1)
	end := primaryEnd(seq, i+1)
	if lit.is("ANY", "ALL") {
		return nil, 0, fail(n.text+" "+lit.up+" (...) is not supported", "join the patterns with OR: x LIKE 'a%' OR x LIKE 'b%'")
	}
	literal := lit.kind == kString && end == i+2 && !at(seq, end).op("||")
	escape := ""
	if at(seq, end).is("ESCAPE") && at(seq, end+1).kind == kString {
		escape = unquote(seq[end+1].text)
	}
	word := "LIKE"
	if not {
		word = "NOT LIKE"
	}
	if literal {
		pattern := unquote(lit.text)
		if escape == "" && (strings.Contains(pattern, `\_`) || strings.Contains(pattern, `\%`)) {
			t.note(`LIKE has no default escape character; add ESCAPE '\' to match _ or % literally`)
		}
		if insensitive && nonASCIILetter(pattern) {
			if not {
				word = "NOT REGEXP"
			} else {
				word = "REGEXP"
			}
			last := i + 2
			if escape != "" {
				last = end + 2
			}
			seq = replace(seq, i, last, build(cUnknown, word+" "+quote(likeRegexp(pattern, escape))))
			return seq, i, nil
		}
		if n.is("LIKE") && escape == "" {
			if out, ok := caseFreeLike(seq, i, pattern); ok {
				return out, primaryStart(out, i-2), nil
			}
		}
		// x ->> 'flag' LIKE 'true' has to match JSON true as well.
		x := i - 1
		if at(seq, x).is("NOT") {
			x--
		}
		if insensitive {
			pattern = strings.ToLower(pattern)
		}
		if from := primaryStart(seq, x); from >= 0 && (pattern == "true" || pattern == "false") {
			lit = build(cUnknown, quote(pattern))
			lit.kind, lit.text = kString, quote(pattern)
			if c := t.classify(seq[from : x+1]); c == cJSONText || c == cWrapText {
				word = "IN"
				if not {
					word = "NOT IN"
				}
				e := build(cUnknown, word+" ("+strings.Join(jsonForms(lit, c), ", ")+")")
				return replace(seq, i, i+2, e), i, nil
			}
		}
	}
	if !n.is("LIKE") {
		seq = replace(seq, i, i+1, build(cUnknown, word))
		if seq[i].pre == "" {
			seq[i].pre = " "
		}
	}
	return seq, i, nil
}

// anchored reports a literal pattern that starts with ^ or ends with $.
func anchored(pattern *node) bool {
	text := pattern.text
	if pattern.kind != kString && len(pattern.kids) > 0 {
		text = pattern.kids[len(pattern.kids)-1].text
	}
	p := strings.TrimPrefix(unquote(strings.TrimSpace(text)), "(?i)")
	return strings.HasPrefix(p, "^") || strings.HasSuffix(p, "$") && !strings.HasSuffix(p, `\$`)
}

// tilde translates the PostgreSQL regexp operators.
func (t *translator) tilde(seq []*node, i int) ([]*node, *Error) {
	n := seq[i]
	end := primaryEnd(seq, i+1)
	if end < 0 {
		return nil, fail("missing pattern after "+n.text, "write x REGEXP 'pattern'")
	}
	word := "REGEXP"
	if strings.HasPrefix(n.text, "!") {
		word = "NOT REGEXP"
	}
	if strings.HasSuffix(n.text, "*") {
		var pattern *node
		if end == i+2 && seq[i+1].kind == kString {
			pattern = build(cUnknown, quote("(?i)"+unquote(seq[i+1].text)))
		} else {
			pattern = build(cUnknown, "('(?i)' || ", seq[i+1:end], ")")
		}
		pattern.pre = " "
		seq = replace(seq, i+1, end, pattern)
		seq[i+1].pre = " "
	}
	seq = replace(seq, i, i+1, build(cUnknown, word))
	if seq[i].pre == "" {
		seq[i].pre = " "
	}
	if at(seq, i+1).pre == "" {
		seq[i+1].pre = " "
	}
	if !anchored(at(seq, i+1)) {
		t.note("~ matches anywhere in the value; anchor with ^ and $ to match the whole value")
	}
	return seq, nil
}

// caseFreeLike drops lower() or upper() around a column in front of LIKE, which
// ignores ASCII case anyway: calling it on every row of a scan costs seconds.
// Four letters outside ASCII change case into ASCII ones, so a pattern that
// could match those keeps the call for the rare rows that hold them.
func caseFreeLike(seq []*node, i int, pattern string) ([]*node, bool) {
	from := primaryStart(seq, i-1)
	if from != i-2 || at(seq, from-1).kind == kOp || !seq[from].is("LOWER", "UPPER") || !seq[i-1].paren() {
		return nil, false
	}
	arg := seq[i-1].kids
	if len(arg) == 0 || primaryStart(arg, len(arg)-1) != 0 || !isName(arg[len(arg)-1]) {
		return nil, false
	}
	for _, r := range pattern {
		if r > unicode.MaxASCII {
			return nil, false
		}
	}
	letters, odd := "ik", "lowers_to_ascii"
	if seq[from].is("UPPER") {
		letters, odd = "is", "uppers_to_ascii"
	}
	lit := quote(pattern)
	if !strings.ContainsAny(strings.ToLower(pattern), letters) {
		return replace(seq, from, i+2, build(cUnknown, arg, " LIKE "+lit)), true
	}
	e := build(cUnknown, "(", arg, " LIKE "+lit+" OR ", odd+"(", arg, ") AND ", seq[from:i], " LIKE "+lit+")")
	return replace(seq, from, i+2, e), true
}
