package sqldialect

import (
	"strconv"
	"strings"
)

func isComparison(n *node) bool { return n.op("=", "==", "!=", "<>", "<", ">", "<=", ">=") }

// comparisons translates the operators SQLite would answer differently or does
// not have.
func (t *translator) comparisons(seq []*node) ([]*node, *Error) {
	for i := 0; i < len(seq); i++ {
		n := seq[i]
		var err *Error
		switch {
		case n.kind == kCase:
			err = t.caseOperand(n)
		case isComparison(n):
			seq, i, err = t.compare(seq, i)
		case n.is("BETWEEN"):
			seq = t.between(seq, i)
		case n.is("IN") && at(seq, i+1).paren():
			t.in(seq, i)
		case n.is("ILIKE", "LIKE") && !at(seq, i+1).paren(), n.op("~~", "~~*", "!~~", "!~~*"):
			seq, i, err = t.like(seq, i)
		case n.op("~", "~*", "!~", "!~*") && endsOperand(seq, i-1):
			seq, err = t.tilde(seq, i)
		}
		if err != nil {
			return nil, err
		}
	}
	return seq, nil
}

func (t *translator) compare(seq []*node, i int) ([]*node, int, *Error) {
	from, to := primaryStart(seq, i-1), primaryEnd(seq, i+1)
	if from < 0 || to < 0 {
		return seq, i, nil
	}
	lhs, rhs := seq[from:i], seq[i+1:to]
	l, r := t.classify(lhs), t.classify(rhs)
	// "x" = ... where x is a date: a UTC day the caller may want to know about.
	if (l == cDate || r == cDate) && !temporal(l) && !temporal(r) {
		for _, side := range [][]*node{lhs, rhs} {
			if len(side) == 1 && side[0].kind == kString {
				t.dateLiteral = true
			}
		}
	}
	switch {
	case l == cTS && r == cLocal || l == cLocal && r == cTS:
		return nil, 0, mixedZones(t.original(seq[from:to]))
	case temporal(l):
		if e := t.coerce(l, rhs); e != nil {
			return replace(seq, i+1, to, e), i, nil
		}
	case temporal(r):
		if e := t.coerce(r, lhs); e != nil {
			seq = replace(seq, from, i, e)
			return seq, from + 1, nil
		}
	case l == cJSONText || l == cWrapText:
		return t.jsonCompare(seq, from, i, to, lhs, seq[i], rhs, l)
	case r == cJSONText || r == cWrapText:
		if seq[i].op("=", "==", "!=", "<>") {
			return t.jsonCompare(seq, from, i, to, rhs, seq[i], lhs, r)
		}
	}
	return seq, i, nil
}

// jsonForms returns the SQL values that DuckDB's text comparison with lit would
// match, when ->> can produce something that is not that text.
func jsonForms(lit *node, c class) []string {
	var v string
	switch {
	case lit.kind == kString:
		v = unquote(lit.text)
	case lit.kind == kNumber:
		v = lit.text
	case lit.is("TRUE", "FALSE"):
		v = strings.ToLower(lit.text)
	default:
		return nil
	}
	var number string
	switch v {
	case "true":
		number = "1"
	case "false":
		number = "0"
	default:
		if f, err := strconv.ParseFloat(v, 64); err != nil || strconv.FormatFloat(f, 'f', -1, 64) != v {
			return nil
		}
		number = v
	}
	forms := []string{quote(v), number}
	if c == cWrapText && number != v {
		forms = append(forms, quote(number))
	}
	return forms
}

func (t *translator) jsonCompare(seq []*node, from, i, to int, x []*node, op *node, lit []*node, c class) ([]*node, int, *Error) {
	if len(lit) != 1 {
		return seq, i, nil
	}
	forms := jsonForms(lit[0], c)
	if forms == nil {
		return seq, i, nil
	}
	var word string
	switch op.text {
	case "=", "==":
		word = " IN ("
	case "!=", "<>":
		word = " NOT IN ("
	default:
		if lit[0].kind != kString {
			return seq, i, nil
		}
		return nil, 0, fail("ordering a ->> value against the string "+lit[0].text+" mixes numbers and text in SQLite",
			"compare numbers: CAST("+t.original(x)+" AS REAL) "+op.text+" "+unquote(lit[0].text))
	}
	e := build(cUnknown, x, word+strings.Join(forms, ", ")+")")
	return replace(seq, from, to, e), from, nil
}

func (t *translator) between(seq []*node, i int) []*node {
	x := i - 1
	if at(seq, x).is("NOT") {
		x--
	}
	from, mid := primaryStart(seq, x), primaryEnd(seq, i+1)
	if from < 0 || mid < 0 || !at(seq, mid).is("AND") {
		return seq
	}
	c := t.classify(seq[from : x+1])
	if !temporal(c) {
		return seq
	}
	end := primaryEnd(seq, mid+1)
	if end < 0 {
		return seq
	}
	// The upper bound first: replacing it does not move the lower one.
	if e := t.coerce(c, seq[mid+1:end]); e != nil {
		seq = replace(seq, mid+1, end, e)
	}
	if e := t.coerce(c, seq[i+1:mid]); e != nil {
		seq = replace(seq, i+1, mid, e)
	}
	return seq
}

func (t *translator) in(seq []*node, i int) {
	x := i - 1
	if at(seq, x).is("NOT") {
		x--
	}
	from := primaryStart(seq, x)
	list := seq[i+1]
	if from < 0 || len(list.kids) == 0 || list.kids[0].is("SELECT", "WITH", "VALUES") {
		return
	}
	c := t.classify(seq[from : x+1])
	var out []*node
	changed := false
	for k, item := range split(list.kids) {
		if k > 0 {
			out = append(out, raw(", "))
		}
		switch {
		case temporal(c):
			if e := t.coerce(c, item); e != nil {
				item, changed = []*node{e}, true
			}
		case (c == cJSONText || c == cWrapText) && len(item) == 1:
			if forms := jsonForms(item[0], c); forms != nil {
				item, changed = []*node{build(cUnknown, strings.Join(forms, ", "))}, true
			}
		}
		out = append(out, item...)
	}
	if changed {
		list.kids = out
	}
}

// caseOperand rejects CASE x WHEN 'true' over a JSON value, which would match
// nothing: there is no single IN form to rewrite it to.
func (t *translator) caseOperand(n *node) *Error {
	w := find(n.kids, 0, "WHEN")
	if w <= 0 {
		return nil
	}
	c := t.classify(n.kids[:w])
	if c != cJSONText && c != cWrapText {
		return nil
	}
	for i := w; i < len(n.kids); i++ {
		if n.kids[i].is("WHEN") && jsonForms(at(n.kids, i+1), c) != nil {
			x := t.original(n.kids[:w])
			return fail("CASE "+x+" WHEN "+at(n.kids, i+1).text+" would not match JSON true, false or numbers",
				"write CASE WHEN "+x+" = "+at(n.kids, i+1).text+" THEN ... END")
		}
	}
	return nil
}
