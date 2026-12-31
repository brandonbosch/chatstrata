package sqldialect

import "strings"

func word(text string) *node {
	return &node{token: token{kind: kWord, text: text, pre: " ", pos: -1, end: -1}, up: strings.ToUpper(text)}
}

func find(seq []*node, from int, words ...string) int {
	for i := max(from, 0); i < len(seq); i++ {
		if seq[i].is(words...) && !at(seq, i-1).punct(".") && !at(seq, i-1).is("DISTINCT") {
			return i
		}
	}
	return -1
}

func insert(seq []*node, i int, nodes ...*node) []*node {
	return append(seq[:i:i], append(nodes, seq[i:]...)...)
}

// selectStar is inserted before a DuckDB FROM-first query.
func selectStar(seq []*node, i int) []*node {
	sel, star := word("SELECT"), word("*")
	star.kind, star.up = kOp, ""
	sel.pre, seq[i].pre = seq[i].pre, " "
	return insert(seq, i, sel, star)
}

// clauses translates or rejects the forms that shape a whole query.
func (t *translator) clauses(seq []*node) ([]*node, *Error) {
	first := at(seq, 0)
	if first.is("FROM", "WITH") {
		from, sel := find(seq, 0, "FROM"), find(seq, 0, "SELECT", "VALUES")
		switch {
		case first.is("WITH") && (sel >= 0 || from < 0):
		case sel >= 0:
			return nil, fail("FROM before SELECT is not supported", "write SELECT columns FROM table ...")
		default:
			seq = selectStar(seq, from)
		}
	}
	for i := 0; i < len(seq); i++ {
		n, next := seq[i], at(seq, i+1)
		var err *Error
		switch {
		case n.punct(",") && next.is("FROM"):
			seq = append(seq[:i:i], seq[i+1:]...)
		case n.kind == kWord:
			seq, err = t.clauseWord(seq, i)
		case n.text == "*" && next.is("EXCLUDE", "REPLACE"):
			err = fail("SELECT * "+next.up+" is not supported", "name the columns you want; DESCRIBE table lists them")
		case n.paren() && !at(seq, i-1).is("IN", "EXISTS"):
			seq, err = columnAliases(seq, i)
		}
		if err != nil {
			return nil, err
		}
	}
	return seq, nil
}

func (t *translator) clauseWord(seq []*node, i int) ([]*node, *Error) {
	n, next, prev := seq[i], at(seq, i+1), at(seq, i-1)
	source := prev.is("FROM", "JOIN") || prev.punct(",")
	switch n.up {
	case "INFORMATION_SCHEMA", "PG_CATALOG":
		if out, ok := catalogTable(seq, i); ok {
			return out, nil
		}
		if next.punct(".") && source {
			return nil, fail("unknown catalog table "+n.text+"."+at(seq, i+2).text,
				"use information_schema.tables, information_schema.columns or SHOW TABLES")
		}
	case "QUALIFY":
		if i > 1 && !prev.is("AS", "SELECT") && !prev.punct(".") && !prev.punct(",") && next.kind != kOp {
			return nil, t.qualifyError(seq, i)
		}
	case "FILTER":
		// DuckDB allows FILTER (condition); SQLite needs the WHERE.
		if next.paren() && len(next.kids) > 0 && !next.kids[0].is("WHERE") && at(seq, i-1).paren() {
			next.kids = insert(next.kids, 0, raw("WHERE "))
		}
	case "ANY", "ALL", "SOME":
		if isComparison(prev) && next.paren() {
			return nil, fail(prev.text+" "+n.up+" (...) is not supported", "use x IN (SELECT ...) or compare with (SELECT max(y) ...)")
		}
	case "DISTINCT":
		if next.is("ON") && at(seq, i+2).paren() {
			return nil, t.distinctOnError(seq, i)
		}
	case "FROM":
		if next.kind == kString && !prev.is("DISTINCT") && find(seq, 0, "SELECT") >= 0 {
			return nil, fail("reading files is not available: queries can only read the archive", "name a table (SHOW TABLES lists them)")
		}
	case "LATERAL":
		if source && (next.paren() || at(seq, i+2).paren()) {
			return nil, fail("LATERAL is not supported", "join json_each(column) directly, or use a subquery in the SELECT list")
		}
	case "PIVOT", "UNPIVOT":
		if i == 0 || next.paren() || at(seq, i+2).is("ON") {
			return nil, fail(n.up+" is not supported", "use one aggregate per column: count(*) FILTER (WHERE role = 'user') AS users")
		}
	case "SAMPLE", "TABLESAMPLE":
		if prev.is("USING") || n.up == "TABLESAMPLE" {
			return nil, fail("sampling is not supported", "write ORDER BY random() LIMIT n")
		}
	case "ASOF", "POSITIONAL", "SEMI", "ANTI":
		if next.is("JOIN") {
			return nil, fail(n.up+" JOIN is not supported", "use WHERE [NOT] EXISTS (SELECT 1 ...) or a join on a row_number() column")
		}
	case "GROUPING", "ROLLUP", "CUBE":
		if prev.is("BY") && (next.paren() || next.is("SETS")) {
			return nil, fail(n.up+" is not supported", "combine one SELECT per grouping with UNION ALL")
		}
	case "BY":
		if next.is("NAME") && prev.is("UNION", "ALL") {
			return nil, fail("UNION BY NAME is not supported", "list the columns in the same order on both sides of UNION ALL")
		}
	case "SIMILAR":
		if next.is("TO") {
			pattern := at(seq, i+2)
			hint := "use x REGEXP '^(?:pattern)$'"
			if pattern.kind == kString {
				hint = "use x REGEXP " + quote("^(?:"+unquote(pattern.text)+")$")
			}
			return nil, fail("SIMILAR TO is not supported", hint)
		}
	case "TOP":
		if prev.is("SELECT") && next.kind == kNumber {
			return nil, fail("SELECT TOP is not supported", "end the query with LIMIT "+next.text)
		}
	case "FETCH":
		if next.is("FIRST", "NEXT") {
			return nil, fail("FETCH FIRST is not supported", "use LIMIT n")
		}
	case "OFFSET":
		if (next.kind == kNumber || next.paren()) && find(seq, 0, "LIMIT") < 0 && find(seq, 0, "SELECT") >= 0 && !prev.is("SELECT") && prev.kind != kOp {
			limit, all := word("LIMIT"), raw("-1")
			limit.pre, all.pre, n.pre = n.pre, " ", " "
			return insert(seq, i, limit, all), nil
		}
	}
	return seq, nil
}

// columnAliases translates (VALUES ...) AS t(a, b), which SQLite lacks.
func columnAliases(seq []*node, i int) ([]*node, *Error) {
	g, k := seq[i], i+1
	if at(seq, k).is("AS") {
		k++
	}
	name, cols := at(seq, k), at(seq, k+1)
	if len(g.kids) == 0 || !g.kids[0].is("VALUES", "SELECT", "WITH") || !isName(name) || !cols.paren() {
		return seq, nil
	}
	var list []string
	for j, c := range split(cols.kids) {
		if !g.kids[0].is("VALUES") {
			return nil, fail("column names after a subquery alias are not supported: "+name.text+compact(seq[k+1:k+2]),
				"name the columns inside the subquery (SELECT x AS "+compact(c)+") AS "+name.text)
		}
		list = append(list, "column"+itoa(j+1)+" AS "+compact(c))
	}
	e := build(cUnknown, "(SELECT "+strings.Join(list, ", ")+" FROM ", g, ") AS "+name.text)
	return replace(seq, i, k+2, e), nil
}

// tail is where the ORDER BY, LIMIT or set operator after seq[from] begins.
func tail(seq []*node, from int) int {
	if i := find(seq, from, "ORDER", "LIMIT", "OFFSET", "UNION", "INTERSECT", "EXCEPT"); i >= 0 {
		return i
	}
	return len(seq)
}

// qualifyError writes the subquery that replaces the agent's QUALIFY.
func (t *translator) qualifyError(seq []*node, q int) *Error {
	msg := "QUALIFY is not supported"
	generic := "put the window function in a subquery column and filter it outside: SELECT * FROM (SELECT ..., row_number() OVER (...) AS rn FROM ...) WHERE rn = 1"
	sel, from, end := find(seq, 0, "SELECT"), find(seq, 0, "FROM"), tail(seq, q)
	over := find(seq[:end], q, "OVER")
	if sel < 0 || from < sel || over < 0 || !at(seq, over+1).paren() && !isName(at(seq, over+1)) {
		return fail(msg, generic)
	}
	start := primaryStart(seq, over+1)
	if start != q+1 {
		return fail(msg, generic)
	}
	test := t.original(seq[over+2 : end])
	if over+2 == end {
		test = ""
	}
	window := t.expandAliases(seq, sel, t.original(seq[start:over+2]))
	hint := "SELECT * FROM (SELECT " + t.original(seq[sel+1:from]) + ", " + window + " AS rn " +
		t.original(seq[from:q]) + ") WHERE rn " + test
	if end < len(seq) {
		hint += " " + t.original(seq[end:]) + " (name result columns, not table aliases, outside the subquery)"
	}
	return fail(msg, "write "+hint)
}

func (t *translator) distinctOnError(seq []*node, i int) *Error {
	msg := "DISTINCT ON is not supported"
	keys, from := t.original(seq[i+2].kids), find(seq, i, "FROM")
	if from < 0 {
		return fail(msg, "keep the row where row_number() OVER (PARTITION BY "+keys+" ORDER BY ...) = 1 in a subquery")
	}
	order, end := find(seq, from, "ORDER"), tail(seq, from)
	by, after := keys, ""
	if order >= 0 && at(seq, order+1).is("BY") {
		stop := find(seq, order, "LIMIT", "OFFSET")
		if stop < 0 {
			stop = len(seq)
		}
		by = t.original(seq[order+2 : stop])
		if stop < len(seq) {
			after = " " + t.original(seq[stop:])
		}
	}
	window := t.expandAliases(seq, find(seq, 0, "SELECT"), "row_number() OVER (PARTITION BY "+keys+" ORDER BY "+by+")")
	return fail(msg, "write SELECT * FROM (SELECT "+t.original(seq[i+3:from])+", "+window+" AS rn "+t.original(seq[from:end])+") WHERE rn = 1"+after)
}

// expandAliases replaces the names of result columns in a window with their
// expressions: DuckDB lets a window use them, and SQLite's subquery cannot.
func (t *translator) expandAliases(seq []*node, sel int, window string) string {
	if sel < 0 {
		return window
	}
	aliases := map[string]string{}
	for _, r := range itemRanges(seq, sel) {
		item := seq[r[0]:r[1]]
		if len(item) > 1 && item[0].is("ON") {
			item = item[2:]
		}
		if len(item) < 2 || !hasAlias(item) {
			continue
		}
		name := strings.ToLower(strings.Trim(item[len(item)-1].text, "\"`"))
		expr := item[:len(item)-1]
		if expr[len(expr)-1].is("AS") {
			expr = expr[:len(expr)-1]
		}
		// A real column of the same name takes precedence over the alias.
		if !archiveColumns[name] {
			aliases[name] = t.original(expr)
		}
	}
	toks, err := lex(window)
	if err != nil {
		return window
	}
	var b strings.Builder
	for i, tok := range toks {
		text := tok.text
		qualified := i > 0 && toks[i-1].text == "." || i+1 < len(toks) && (toks[i+1].text == "." || toks[i+1].text == "(")
		expr, ok := aliases[strings.ToLower(strings.Trim(text, "\"`"))]
		if ok && !qualified && (tok.kind == kWord || tok.kind == kQuoted) {
			text = expr
			if strings.ContainsAny(expr, " +-*/|") && !strings.HasSuffix(expr, ")") {
				text = "(" + expr + ")"
			}
		}
		b.WriteString(tok.pre + text)
	}
	return b.String()
}

var archiveColumns = set(`id source_id source_native_id title project started_at ended_at message_count conversation_id
	role model created_at sequence_index metadata message_id block_index type text tool_name tool_use_id payload name`)
