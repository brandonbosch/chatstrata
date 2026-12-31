package sqldialect

import "strings"

const nowSQL = "strftime('%Y-%m-%d %H:%M:%f000Z', 'now')"

// primaries translates the forms that stand for one value: typed literals,
// bare keywords, bracketed names and function calls.
func (t *translator) primaries(seq []*node) ([]*node, *Error) {
	for i := 0; i < len(seq); i++ {
		n := seq[i]
		next := at(seq, i+1)
		var err *Error
		switch {
		case n.kind == kParam:
			return nil, fail("query parameters are not supported: "+n.text, "write the value into the SQL, quoting strings with '...'")
		case n.op(":="):
			return nil, fail("named arguments (:=) are not supported", "pass the arguments by position")
		case n.bracket():
			err = bracketName(seq, i)
		case n.is("TIME") && next.kind == kString && !at(seq, i-1).punct(".") && !at(seq, i-2).is("AT"):
			if canon, ok := canonicalClock(unquote(next.text)); ok {
				seq = replace(seq, i, i+2, build(cTime, quote(canon)))
			}
		case n.is("DATE", "TIMESTAMP", "TIMESTAMPTZ") && next.kind == kString && !at(seq, i-1).punct("."):
			var e *node
			if e, err = typedLiteral(n.up, next.text); err == nil {
				seq = replace(seq, i, i+2, e)
			}
		case n.kind == kWord && next.paren():
			seq, err = t.call(seq, i)
		case n.kind == kQuoted && next.paren():
			if e := functionError(strings.Trim(n.text, "\"`")); e != nil {
				return nil, e
			}
		case n.kind == kWord && strings.HasPrefix(n.up, "PRAGMA_") && !pragmas[strings.ToLower(n.text[len("pragma_"):])] && !at(seq, i-1).is("AS"):
			return nil, fail(n.text+" is not available", "use SHOW TABLES, DESCRIBE table or pragma_table_info('table')")
		case n.is("CURRENT_TIMESTAMP", "CURRENT_DATE") && !at(seq, i-1).punct(".") && !at(seq, i-1).is("AS"):
			if n.up == "CURRENT_DATE" {
				n.class = cDate
			} else {
				seq = replace(seq, i, i+1, build(cTS, nowSQL))
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return seq, nil
}

// bracketName allows [quoted name] and rejects lists and subscripts.
func bracketName(seq []*node, i int) *Error {
	b := seq[i]
	if len(b.kids) == 0 {
		return fail("array types and empty lists don't exist here", "keep lists as JSON (json_array()) and read them with json_each(value)")
	}
	if at(seq, i-1).punct(",") && b.kids[0].kind == kNumber {
		return fail("list literals are not supported: ["+compact(b.kids)+"]",
			"for several quantiles select one column per quantile: quantile_cont(x, 0.5), quantile_cont(x, 0.9); otherwise use json_array(...)")
	}
	if endsOperand(seq, i-1) {
		x := compact(seq[primaryStart(seq, i-1):i])
		return fail("indexing and slicing with [...] is not supported: "+x+compact(seq[i:i+1]),
			"for text use substr("+x+", start, length); for a JSON list use json_extract("+x+", '$[0]') (positions start at 0)")
	}
	if !at(seq, i-1).is("IN") {
		name := true
		for _, k := range b.kids {
			name = name && (k.kind == kWord || k.kind == kQuoted)
		}
		if name {
			return nil
		}
	}
	items := compact(b.kids)
	if at(seq, i-1).is("IN") {
		return fail("list literals are not supported: ["+items+"]", "write IN ("+items+")")
	}
	return fail("list literals are not supported: ["+items+"]",
		"write json_array("+items+"); to get one row per value, FROM json_each(json_array("+items+")) and select value")
}

// callSite is a function call being translated: seq[i] is the name and
// seq[i+1] the argument group.
type callSite struct {
	t    *translator
	seq  []*node
	i    int
	name string
	args [][]*node
	end  int // offset after the call
}

func (c *callSite) text() string { return c.t.original(c.seq[c.i:c.end]) }

// with replaces the whole call.
func (c *callSite) with(cl class, parts ...any) []*node {
	return replace(c.seq, c.i, c.end, build(cl, parts...))
}

// rename replaces only the function name.
func (c *callSite) rename(name string) []*node {
	c.seq[c.i] = &node{token: token{kind: kWord, text: name, pre: c.seq[c.i].pre, pos: c.seq[c.i].pos, end: c.seq[c.i].end}, up: strings.ToUpper(name)}
	return c.seq
}

// joined is the arguments with their commas.
func (c *callSite) joined() []*node { return c.seq[c.i+1].kids }

func (t *translator) call(seq []*node, i int) ([]*node, *Error) {
	name := seq[i].up
	if at(seq, i-1).punct(".") {
		return t.qualifiedCall(seq, i)
	}
	// AS t(x), WITH t(x) AS and "count(*) filter" are not calls.
	if at(seq, i-1).is("AS", "WITH", "RECURSIVE") || at(seq, i+2).is("AS") && at(seq, i+3).paren() {
		return seq, nil
	}
	c := &callSite{t: t, seq: seq, i: i, name: name, args: split(seq[i+1].kids), end: i + 2}
	if e := functionError(name); e != nil {
		return nil, e
	}
	if rewrite := rewrites[name]; rewrite != nil {
		return rewrite(c)
	}
	lower := strings.ToLower(name)
	if msg := unsupported[name]; msg != "" {
		return nil, fail(lower+"() is not supported: "+c.text(), msg)
	}
	for _, prefix := range []string{"list_", "array_", "struct_", "map_"} {
		if strings.HasPrefix(lower, prefix) {
			return nil, fail(lower+"() is not supported: lists here are JSON arrays",
				"read elements with json_each(value) or json_extract(value, '$[0]'); json_array_length(value) counts them")
		}
	}
	if strings.HasPrefix(lower, "pragma_") && !pragmas[strings.TrimPrefix(lower, "pragma_")] {
		return nil, fail(lower+"() is not available", "use SHOW TABLES, DESCRIBE table or pragma_table_info('table')")
	}
	if name == "DUCKDB_TABLES" {
		return duckdbTables(c)
	}
	if strings.HasPrefix(lower, "duckdb_") {
		return nil, fail(lower+"() is DuckDB's catalog; this archive is SQLite", "use SHOW TABLES, DESCRIBE table or information_schema.columns")
	}
	return seq, nil
}

var unsupported = map[string]string{
	"UNNEST":                    "join json_each() instead: SELECT j.value FROM t, json_each(t.list_column) AS j",
	"GENERATE_SERIES":           "write WITH RECURSIVE n(i) AS (VALUES (1) UNION ALL SELECT i + 1 FROM n WHERE i < 10) SELECT i FROM n",
	"RANGE":                     "write WITH RECURSIVE n(i) AS (VALUES (0) UNION ALL SELECT i + 1 FROM n WHERE i < 9) SELECT i FROM n",
	"COLUMNS":                   "name the columns; DESCRIBE table lists them",
	"HASH":                      "there is no hash(); use md5(text) or sha256(text), over group_concat(x, ',' ORDER BY x) for many rows",
	"BIT_XOR":                   "compare sets with md5(group_concat(x, ',' ORDER BY x))",
	"CURRENT_SETTING":           "there are no DuckDB settings; the archive is a read-only SQLite database",
	"STRPTIME":                  "timestamps are ISO text already; use to_ts(text) for an ISO date or time",
	"DATE_FORMAT":               "use strftime('%Y-%m-%d', timestamp)",
	"AGE":                       "use date_diff('day', earlier, later)",
	"TO_JSON":                   "use json_quote(value) for a scalar, or json(value) for JSON text",
	"ARRAY_TO_STRING":           "use (SELECT group_concat(value, ', ') FROM json_each(list))",
	"STRUCT_PACK":               "use json_object('key', value, ...)",
	"PRODUCT":                   "use exp(sum(ln(x))) for positive values",
	"FIRST":                     "use arg_min(value, order_column), for example arg_min(role, sequence_index)",
	"LAST":                      "use arg_max(value, order_column), for example arg_max(role, sequence_index)",
	"MAKE_DATE":                 "write DATE '2026-01-31'",
	"MAKE_TIMESTAMP":            "write TIMESTAMP '2026-01-31 14:00:00'",
	"APPROX_TOP_K":              "use GROUP BY value ORDER BY count(*) DESC LIMIT n",
	"HISTOGRAM":                 "use GROUP BY value with count(*)",
	"FAVG":                      "use avg(x)",
	"FSUM":                      "use total(x)",
	"MATCH_BM25":                matchHint,
	"BM25_SCORE":                matchHint,
	"REGEXP_SUBSTR":             "use regexp_extract(text, pattern)",
	"GETVARIABLE":               "there are no variables; write the value",
	"QUANTILE_APPROX":           "use quantile_cont(x, 0.9)",
	"RESERVOIR_SAMPLE":          "use ORDER BY random() LIMIT n",
	"LEVENSHTEIN":               "there is no fuzzy match; use LIKE or REGEXP",
	"STRIP_ACCENTS":             "search_index MATCH ignores accents; otherwise use REGEXP",
	"DATABASE_SIZE":             "there is no database_size; count rows per table instead",
	"PRAGMA_VERSION":            "use sqlite_version()",
	"VERSION":                   "use sqlite_version()",
	"JSON_STRUCTURE":            "use json_type(value) and json_each(value)",
	"JSON_TRANSFORM":            "read fields with ->> '$.field'",
	"JSON_CONTAINS":             "use value ->> '$.field' = 'x', or EXISTS (SELECT 1 FROM json_each(value) WHERE value = 'x')",
	"REGEXP_EXTRACT_ALL_GROUPS": "use regexp_extract_all(text, pattern, group)",
}
