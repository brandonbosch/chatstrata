package sqldialect

import "strings"

// class is what a rewrite needs to know about an expression's value.
type class uint8

const (
	cUnknown  class = iota
	cTS             // archive timestamp text
	cDate           // 'YYYY-MM-DD'
	cJSONText       // a scalar pulled out of JSON with ->>
	cWrapText       // cJSONText that has been converted to text
	cList           // JSON array standing in for a DuckDB list
	cReal
	cTSDiff // timestamp minus timestamp, only valid inside epoch()
	cLocal  // wall time in a named zone: timestamp text without Z
	cTime   // time of day, 'HH:MM:SS[.ffffff]'
)

var tsColumns = map[string]bool{
	"created_at": true, "started_at": true, "ended_at": true, "observed_at": true,
	"ingested_at": true, "first_seen": true, "last_ingested": true, "finished_at": true,
}

// reserved words cannot end an operand or name a function.
var reserved = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`SELECT FROM WHERE GROUP BY ORDER HAVING LIMIT OFFSET AND OR NOT IN IS LIKE ILIKE
		GLOB REGEXP BETWEEN ON AS JOIN INNER OUTER CROSS FULL NATURAL USING UNION INTERSECT EXCEPT ALL DISTINCT WITH
		RECURSIVE VALUES THEN ELSE WHEN QUALIFY WINDOW ESCAPE COLLATE EXPLAIN SIMILAR TO INTERVAL LATERAL`) {
		m[w] = true
	}
	return m
}()

func isName(n *node) bool { return n.kind == kQuoted || n.kind == kWord && !reserved[n.up] }

// primaryStart returns where the operand that ends at seq[i] begins, or -1.
// A -> or ->> chain belongs to the operand, as agents mean it to.
func primaryStart(seq []*node, i int) int {
	if i < 0 || i >= len(seq) {
		return -1
	}
	n, start := seq[i], i
	switch {
	case n.paren():
		if f := at(seq, i-1); f.is("OVER", "FILTER") {
			return primaryStart(seq, i-2)
		} else if isName(f) || f.is("IN", "LIKE", "GLOB") && at(seq, i-2).punct(".") {
			start = i - 1
		}
	case n.kind == kWord || n.kind == kQuoted:
		if reserved[n.up] {
			return -1
		}
		if at(seq, i-1).is("OVER") {
			return primaryStart(seq, i-2)
		}
	case n.kind == kGroup || n.kind == kPunct || n.kind == kOp:
		if !n.bracket() {
			return -1
		}
		if s := primaryStart(seq, i-1); s >= 0 {
			return s
		}
	}
	for start >= 2 && seq[start-1].punct(".") {
		start -= 2
	}
	if start >= 2 && seq[start-1].op("->", "->>") {
		return primaryStart(seq, start-2)
	}
	return start
}

// primaryEnd returns the offset after the operand that starts at seq[i], or -1.
func primaryEnd(seq []*node, i int) int {
	if i < 0 || i >= len(seq) {
		return -1
	}
	if seq[i].op("-", "+", "~") {
		return primaryEnd(seq, i+1)
	}
	n := seq[i]
	if n.kind == kPunct || n.kind == kOp || n.kind == kWord && reserved[n.up] && !n.is("INTERVAL") {
		return -1
	}
	j := i + 1
	for at(seq, j).punct(".") && j+1 < len(seq) {
		j += 2
	}
	if (seq[j-1].kind == kWord || seq[j-1].kind == kQuoted) && at(seq, j).paren() {
		j++
	}
	for at(seq, j).is("FILTER", "OVER") && j+1 < len(seq) {
		j += 2
	}
	if at(seq, j).op("->", "->>") {
		if k := primaryEnd(seq, j+1); k > 0 {
			return k
		}
	}
	return j
}

// classify says what kind of value the operand holds.
func (t *translator) classify(seq []*node) class {
	if len(seq) == 0 {
		return cUnknown
	}
	for i := len(seq) - 2; i > 0; i-- {
		if seq[i].op("->>") {
			return cJSONText
		}
		if seq[i].op("->") {
			return cUnknown
		}
	}
	for len(seq) > 2 && at(seq, len(seq)-2).is("OVER", "FILTER") {
		seq = seq[:len(seq)-2]
	}
	n := seq[len(seq)-1]
	if n.class != cUnknown {
		return n.class
	}
	if n.paren() && len(seq) == 2 {
		return t.classifyCall(seq[0].up, split(n.kids))
	}
	if n.paren() && len(seq) == 1 {
		if s := primaryStart(n.kids, len(n.kids)-1); s == 0 {
			return t.classify(n.kids)
		}
		return cUnknown
	}
	switch n.kind {
	case kWord, kQuoted:
		name := strings.ToLower(strings.Trim(n.text, "\"`"))
		if c, ok := t.aliases[name]; ok {
			return c
		}
		if tsColumns[name] {
			return cTS
		}
		if name == "current_date" {
			return cDate
		}
	case kNumber:
		if strings.ContainsAny(n.text, ".eE") && !strings.HasPrefix(n.text, "0x") {
			return cReal
		}
	}
	return cUnknown
}

func (t *translator) classifyCall(name string, args [][]*node) class {
	switch name {
	case "DATE_TRUNC", "TS_ADD":
		// Both keep a wall time a wall time.
		for _, a := range args {
			if t.classify(a) == cLocal {
				return cLocal
			}
		}
		return cTS
	case "TO_TS", "TO_TIMESTAMP":
		return cTS
	case "DATE":
		return cDate
	case "JSON_KEYS", "STRING_SPLIT", "STR_SPLIT", "REGEXP_SPLIT_TO_ARRAY", "REGEXP_EXTRACT_ALL", "JSON_GROUP_ARRAY", "JSON_ARRAY":
		return cList
	case "JSON_EXTRACT":
		return cJSONText
	case "AVG", "TOTAL", "JULIANDAY", "STDDEV", "MEDIAN":
		return cReal
	case "MAX", "MIN", "COALESCE", "IFNULL", "NULLIF", "ANY_VALUE", "LOWER", "UPPER", "TRIM":
		var out class
		for _, a := range args {
			c := t.classify(a)
			if c == cUnknown {
				if len(a) == 1 && (a[0].kind == kString || a[0].kind == kNumber) {
					continue
				}
				if name == "MAX" || name == "MIN" || name == "COALESCE" {
					return cUnknown
				}
				continue
			}
			out = c
		}
		if out == cJSONText && (name == "LOWER" || name == "UPPER" || name == "TRIM") {
			return cWrapText
		}
		return out
	}
	return cUnknown
}
