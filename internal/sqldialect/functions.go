package sqldialect

import (
	"strconv"
	"strings"
)

type rewrite func(*callSite) ([]*node, *Error)

var rewrites map[string]rewrite

func renamed(name string, c class) rewrite {
	return func(s *callSite) ([]*node, *Error) {
		seq := s.rename(name)
		seq[s.i].class = c
		return seq, nil
	}
}

func classed(c class) rewrite {
	return func(s *callSite) ([]*node, *Error) {
		s.seq[s.i].class = c
		return s.seq, nil
	}
}

func init() {
	rewrites = map[string]rewrite{
		"CAST": func(s *callSite) ([]*node, *Error) { return s.cast(castFull) }, "TRY_CAST": func(s *callSite) ([]*node, *Error) { return s.cast(castTry) },
		"NOW": nowCall, "GET_CURRENT_TIMESTAMP": nowCall, "TRANSACTION_TIMESTAMP": nowCall,
		"TODAY": today, "CURRENT_DATE": today,
		"LEFT": leftCall, "EXTRACT": extract, "POSITION": position, "SUBSTRING": substring, "TRIM": trim,
		"DATE_TRUNC": unitFirst("DATE_TRUNC", cTS), "DATETRUNC": unitFirst("date_trunc", cTS),
		"DATE_PART": unitFirst("DATE_PART", cUnknown), "DATEPART": unitFirst("date_part", cUnknown),
		"DATE_DIFF": unitFirst("DATE_DIFF", cUnknown), "DATEDIFF": unitFirst("date_diff", cUnknown),
		"TIMEZONE": timezoneCall, "TO_CHAR": toChar, "DATE_SUB": shift(true), "DATE_ADD": shift(false),
		"STRFTIME": strftimeCall, "FORMAT": format, "RANDOM": random,
		"EPOCH": epoch("epoch"), "EPOCH_MS": epoch("epoch_ms"),
		"TO_TS": classed(cTS), "TS_ADD": classed(cTS), "TO_TIMESTAMP": classed(cTS), "DATE": classed(cDate),
		"ANY_VALUE": renamed("max", cUnknown), "CHR": renamed("char", cUnknown), "ASCII": renamed("unicode", cUnknown),
		"STRLEN": renamed("octet_length", cUnknown), "LCASE": renamed("lower", cUnknown), "UCASE": renamed("upper", cUnknown),
		"STRPOS": renamed("instr", cUnknown), "APPROX_QUANTILE": renamed("quantile_cont", cReal),
		"LEN": length("length"), "LENGTH": length("length"),
		"ARRAY_LENGTH": listOnly("json_array_length"), "LIST_COUNT": listOnly("json_array_length"),
		"ARRAY_SIZE": listOnly("json_array_length"), "LIST_CONTAINS": listOnly("json_array_contains"),
		"ARRAY_CONTAINS": listOnly("json_array_contains"), "LIST_HAS": listOnly("json_array_contains"),
		"CONTAINS": contains,
		"COUNT_IF": countIf, "COUNTIF": countIf, "APPROX_COUNT_DISTINCT": approxDistinct,
		"STRING_AGG": distinctAgg, "GROUP_CONCAT": distinctAgg, "LISTAGG": distinctAgg,
		"LIST": listAgg, "ARRAY_AGG": listAgg,
		"PERCENTILE_CONT": percentile("quantile_cont"), "PERCENTILE_DISC": percentile("quantile_disc"),
		"QUANTILE_CONT": quantile, "QUANTILE_DISC": quantile, "QUANTILE": quantile,
	}
}

func (c *callSite) cast(form castForm) ([]*node, *Error) {
	e, err := c.t.castCall(c.seq[c.i+1], form)
	if err != nil {
		return nil, err
	}
	return replace(c.seq, c.i, c.end, e), nil
}

func nowCall(c *callSite) ([]*node, *Error) {
	if len(c.args) != 0 {
		return c.seq, nil
	}
	return c.with(cTS, nowSQL), nil
}

func today(c *callSite) ([]*node, *Error) { return c.with(cDate, "current_date"), nil }

func leftCall(c *callSite) ([]*node, *Error) {
	// substr matches left() only for a count that isn't negative.
	if len(c.args) == 2 && len(c.args[1]) == 1 && c.args[1][0].kind == kNumber {
		return c.with(cUnknown, "substr(", c.args[0], ", 1, ", c.args[1], ")"), nil
	}
	return c.seq, nil
}

func extract(c *callSite) ([]*node, *Error) {
	kids := c.joined()
	if len(kids) < 3 || !kids[1].is("FROM") {
		return nil, fail("malformed EXTRACT", "write date_part('year', created_at)")
	}
	field := strings.ToLower(strings.Trim(kids[0].text, "'"))
	if d := difference(kids[2:]); d != nil && field == "epoch" {
		return c.with(cReal, "(epoch(", d.left, ") - epoch(", d.right, "))"), nil
	}
	return c.with(cUnknown, "date_part("+quote(field)+", ", kids[2:], ")"), nil
}

func position(c *callSite) ([]*node, *Error) {
	for k, n := range c.joined() {
		if n.is("IN") {
			return c.with(cUnknown, "instr(", c.joined()[k+1:], ", ", c.joined()[:k], ")"), nil
		}
	}
	return c.seq, nil
}

// substring translates substring(x FROM a FOR b).
func substring(c *callSite) ([]*node, *Error) {
	kids := c.joined()
	from, length := -1, len(kids)
	for k, n := range kids {
		if n.is("FROM") {
			from = k
		}
		if n.is("FOR") {
			length = k
		}
	}
	if from < 0 {
		return c.seq, nil
	}
	parts := []any{"substr(", kids[:from], ", ", kids[from+1 : length]}
	if length < len(kids) {
		parts = append(parts, ", ", kids[length+1:])
	}
	return c.with(cUnknown, append(parts, ")")...), nil
}

func trim(c *callSite) ([]*node, *Error) {
	for k, n := range c.joined() {
		if n.is("FROM") || k == 0 && n.is("BOTH", "LEADING", "TRAILING") && len(c.joined()) > 1 {
			return nil, fail("TRIM(... FROM ...) is not supported", "write trim(text, 'characters'), ltrim(...) or rtrim(...)")
		}
	}
	return c.seq, nil
}

// unitFirst quotes a bare unit name, as in date_trunc(month, x).
func unitFirst(name string, cl class) rewrite {
	return func(c *callSite) ([]*node, *Error) {
		if len(c.args) > 1 && len(c.args[0]) == 1 && c.args[0][0].kind == kWord {
			kids := c.seq[c.i+1].kids
			kids[0] = &node{token: token{kind: kString, text: quote(strings.ToLower(kids[0].text)), pre: kids[0].pre, pos: kids[0].pos, end: kids[0].end}}
		}
		if name != c.name {
			c.rename(name)
		}
		c.seq[c.i].class = cl
		if cl == cTS && len(c.args) == 2 && c.t.classify(c.args[1]) == cLocal {
			c.seq[c.i].class = cLocal
		}
		return c.seq, nil
	}
}

// shift handles date_add(ts, INTERVAL ...) and date_sub(ts, INTERVAL ...).
func shift(negate bool) rewrite {
	return func(c *callSite) ([]*node, *Error) {
		if len(c.args) == 2 && len(c.args[1]) > 0 && c.args[1][0].is("INTERVAL") {
			parts, end, err := interval(c.args[1], 0)
			if err != nil || end != len(c.args[1]) {
				return nil, fail("unsupported INTERVAL form", intervalForms)
			}
			return replace(c.seq, c.i, c.end, c.t.addSpans(c.args[0], parts, negate)), nil
		}
		if len(c.args) == 3 && negate {
			return unitFirst("date_sub", cUnknown)(c)
		}
		return c.seq, nil
	}
}

// strftime format letters that SQLite shares with DuckDB.
func sqliteFormat(f string) bool {
	for i := 0; i < len(f); i++ {
		if f[i] != '%' {
			continue
		}
		i++
		if i >= len(f) || !strings.ContainsRune("YmdHMSj%w", rune(f[i])) {
			return false
		}
	}
	return true
}

// strftimeCall accepts DuckDB's argument order, strftime(timestamp, format).
func strftimeCall(c *callSite) ([]*node, *Error) {
	isFormat := func(a []*node) bool {
		return len(a) == 1 && a[0].kind == kString && strings.Contains(a[0].text, "%")
	}
	if len(c.args) != 2 || isFormat(c.args[0]) || !isFormat(c.args[1]) {
		return c.seq, nil
	}
	if sqliteFormat(unquote(c.args[1][0].text)) {
		return c.with(cUnknown, "strftime(", c.args[1], ", ", c.args[0], ")"), nil
	}
	return c.with(cUnknown, "strftime_duck(", c.args[0], ", ", c.args[1], ")"), nil
}

func format(c *callSite) ([]*node, *Error) {
	if len(c.args) > 0 && len(c.args[0]) == 1 && c.args[0][0].kind == kString && strings.Contains(c.args[0][0].text, "{") {
		return nil, fail("format() with {} placeholders is not supported", "write printf('%s: %d', name, n) or concatenate with ||")
	}
	return c.seq, nil
}

// random gives DuckDB's range [0, 1); SQLite's random() is a 64-bit integer.
func random(c *callSite) ([]*node, *Error) {
	if len(c.args) != 0 {
		return c.seq, nil
	}
	return c.with(cReal, "(random() / 18446744073709551616.0 + 0.5)"), nil
}

// epoch turns epoch(a - b) into the difference of two epochs.
func epoch(name string) rewrite {
	return func(c *callSite) ([]*node, *Error) {
		if len(c.args) == 1 {
			if d := difference(c.args[0]); d != nil {
				return c.with(cReal, "("+name+"(", d.left, ") - "+name+"(", d.right, "))"), nil
			}
		}
		return c.seq, nil
	}
}

func length(name string) rewrite {
	return func(c *callSite) ([]*node, *Error) {
		if len(c.args) == 1 && c.t.classify(c.args[0]) == cList {
			return c.rename("json_array_length"), nil
		}
		if c.name == "LEN" {
			return c.rename(name), nil
		}
		return c.seq, nil
	}
}

func listOnly(name string) rewrite {
	return func(c *callSite) ([]*node, *Error) {
		if len(c.args) > 0 && c.t.classify(c.args[0]) == cList {
			return c.rename(name), nil
		}
		return nil, fail(strings.ToLower(c.name)+"() is not supported: "+c.text(),
			"for a JSON array use "+name+"(value"+map[string]string{"json_array_contains": ", element"}[name]+")")
	}
}

func contains(c *callSite) ([]*node, *Error) {
	if len(c.args) == 2 && c.t.classify(c.args[0]) == cList {
		return c.rename("json_array_contains"), nil
	}
	return c.seq, nil
}

func countIf(c *callSite) ([]*node, *Error) {
	if at(c.seq, c.end).is("FILTER") {
		return nil, fail("count_if() with FILTER is not supported", "write count(*) FILTER (WHERE condition AND other_condition)")
	}
	e := build(cUnknown, "count(*) FILTER (WHERE ", c.joined(), ")")
	e.agg = true
	// OVER must follow the FILTER clause, which this order keeps.
	return replace(c.seq, c.i, c.end, e), nil
}

func approxDistinct(c *callSite) ([]*node, *Error) {
	e := build(cUnknown, "count(DISTINCT ", c.joined(), ")")
	e.agg = true
	return replace(c.seq, c.i, c.end, e), nil
}

// distinctAgg handles string_agg(DISTINCT x, separator), which SQLite lacks.
func distinctAgg(c *callSite) ([]*node, *Error) {
	kids := c.joined()
	if len(c.args) < 2 || len(kids) == 0 || !kids[0].is("DISTINCT") {
		// With no separator DuckDB joins with a comma, as group_concat does.
		if c.name == "LISTAGG" || c.name == "STRING_AGG" && len(c.args) == 1 {
			return c.rename("group_concat"), nil
		}
		return c.seq, nil
	}
	e := build(cUnknown, "string_agg_distinct(", kids[1:], ")")
	e.agg = true
	return replace(c.seq, c.i, c.end, e), nil
}

func listAgg(c *callSite) ([]*node, *Error) {
	e := build(cList, "json_group_array(", c.joined(), ")")
	e.agg = true
	return replace(c.seq, c.i, c.end, e), nil
}

func fraction(a []*node) (float64, bool) {
	if len(a) != 1 || a[0].kind != kNumber {
		return 0, false
	}
	f, err := strconv.ParseFloat(a[0].text, 64)
	return f, err == nil && f >= 0 && f <= 1
}

func quantile(c *callSite) ([]*node, *Error) {
	if len(c.args) != 2 {
		return c.seq, nil
	}
	c.seq[c.i].class = cReal
	return c.seq, nil
}

// percentile translates p(q) WITHIN GROUP (ORDER BY x).
func percentile(name string) rewrite {
	return func(c *callSite) ([]*node, *Error) {
		if !at(c.seq, c.end).is("WITHIN") {
			return c.rename(name), nil
		}
		hint := "write " + name + "(x, 0.9)"
		group := at(c.seq, c.end+2)
		q, ok := fraction(c.joined())
		if !ok || !at(c.seq, c.end+1).is("GROUP") || !group.paren() || len(group.kids) < 3 || !group.kids[0].is("ORDER") || !group.kids[1].is("BY") {
			return nil, fail("unsupported WITHIN GROUP", hint)
		}
		x, frac := group.kids[2:], compact(c.joined())
		if last := x[len(x)-1]; last.is("ASC") {
			x = x[:len(x)-1]
		} else if last.is("DESC") {
			if name != "quantile_cont" {
				return nil, fail("percentile_disc with ORDER BY ... DESC is not supported", hint+" using ascending order")
			}
			x, frac = x[:len(x)-1], strconv.FormatFloat(1-q, 'f', -1, 64)
		}
		c.end += 3
		e := build(cReal, name+"(", x, ", "+frac+")")
		e.agg = true
		return replace(c.seq, c.i, c.end, e), nil
	}
}

// difference returns the timestamp subtraction that is the whole of seq.
func difference(seq []*node) *node {
	for len(seq) == 1 && seq[0].paren() {
		seq = seq[0].kids
	}
	if len(seq) == 1 && seq[0].class == cTSDiff {
		return seq[0]
	}
	return nil
}
