package sqldialect

import "strings"

// SelectList returns the expressions of the statement's result columns, as
// written and without aliases; a * stays as it is. It reports false for what
// has no single list, such as a UNION.
func SelectList(sql string) ([]string, bool) {
	toks, err := lex(sql)
	if err != nil {
		return nil, false
	}
	seq, err := parse(toks)
	if err != nil {
		return nil, false
	}
	at := -1
	for i, n := range seq {
		switch {
		case n.is("UNION", "INTERSECT", "EXCEPT"):
			return nil, false
		case n.is("SELECT") && at < 0:
			at = i
		}
	}
	if at < 0 {
		return nil, false
	}
	var out []string
	for _, r := range itemRanges(seq, at) {
		item := seq[r[0]:r[1]]
		if len(item) == 0 {
			return nil, false
		}
		if hasAlias(item) {
			item = item[:len(item)-1]
			if len(item) > 1 && item[len(item)-1].is("AS") {
				item = item[:len(item)-1]
			}
		}
		if item[len(item)-1].text == "*" {
			out = append(out, "*")
			continue
		}
		out = append(out, strings.TrimSpace((&translator{src: sql}).original(item)))
	}
	return out, true
}
