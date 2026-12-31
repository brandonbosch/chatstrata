package sqldialect

import "strings"

const matchHint = `use the search tool, or join the FTS5 index: SELECT cb.id, snippet(search_index, 0, '[', ']', '…', 20) FROM search_index ` +
	`JOIN content_blocks cb ON cb.block_rowid = search_index.rowid WHERE search_index MATCH '"exact phrase" OR term' ORDER BY rank LIMIT 20 ` +
	`(a lower rank is a better match)`

// matchError fills the hint with the terms the agent searched for.
func matchError(args *node) *Error {
	terms := "term"
	if a := split(args.kids); len(a) >= 2 && len(a[1]) == 1 && a[1][0].kind == kString {
		var quoted []string
		for _, w := range strings.Fields(unquote(a[1][0].text)) {
			quoted = append(quoted, `"`+strings.ReplaceAll(w, `"`, `""`)+`"`)
		}
		if len(quoted) > 0 {
			terms = strings.Join(quoted, " OR ")
		}
	}
	return fail("match_bm25 is DuckDB's full-text search and does not exist here",
		strings.Replace(matchHint, `'"exact phrase" OR term'`, quote(terms), 1))
}

func (t *translator) qualifiedCall(seq []*node, i int) ([]*node, *Error) {
	if seq[i].up == "MATCH_BM25" {
		return nil, matchError(seq[i+1])
	}
	return nil, fail("schema-qualified functions are not supported: "+at(seq, i-2).text+"."+seq[i].text, "call the function without a prefix")
}

const (
	schemaTables = `(SELECT 'main' AS table_catalog, 'main' AS table_schema, name AS table_name, ` +
		`CASE type WHEN 'view' THEN 'VIEW' ELSE 'BASE TABLE' END AS table_type FROM sqlite_schema ` +
		`WHERE type IN ('table', 'view') AND ` + userTables + `)`
	schemaColumns = `(SELECT 'main' AS table_catalog, 'main' AS table_schema, s.name AS table_name, p.name AS column_name, ` +
		`p.cid + 1 AS ordinal_position, p.type AS data_type, CASE WHEN p."notnull" OR p.pk THEN 'NO' ELSE 'YES' END AS is_nullable, ` +
		`p.dflt_value AS column_default FROM sqlite_schema s, pragma_table_info(s.name) p WHERE s.type IN ('table', 'view') AND ` +
		`s.name NOT LIKE 'sqlite\_%' ESCAPE '\' AND s.name NOT LIKE 'search\_index\_%' ESCAPE '\')`
	pgTables   = `(SELECT 'main' AS schemaname, name AS tablename FROM sqlite_schema WHERE type = 'table' AND ` + userTables + `)`
	userTables = `name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'search\_index\_%' ESCAPE '\'`
)

// catalog replaces a catalog table named at seq[i] with a query of the SQLite
// schema, keeping its name as the alias when the agent gave none.
func catalog(seq []*node, i, to int, query, name string) []*node {
	next := at(seq, to)
	parts := []any{query}
	if !next.is("AS") && !isName(next) || next.is("POSITIONAL", "ASOF", "SEMI", "ANTI") {
		parts = append(parts, " AS "+name)
	}
	return replace(seq, i, to, build(cUnknown, parts...))
}

func duckdbTables(c *callSite) ([]*node, *Error) {
	query := `(SELECT 'main' AS schema_name, name AS table_name, (SELECT count(*) FROM pragma_table_info(s.name)) AS column_count, sql ` +
		`FROM sqlite_schema s WHERE type = 'table' AND ` + userTables + `)`
	return catalog(c.seq, c.i, c.end, query, "duckdb_tables"), nil
}

func catalogTable(seq []*node, i int) ([]*node, bool) {
	schema, table := strings.ToLower(at(seq, i).text), strings.ToLower(at(seq, i+2).text)
	if !at(seq, i+1).punct(".") || !at(seq, i-1).is("FROM", "JOIN") && !at(seq, i-1).punct(",") {
		return seq, false
	}
	switch {
	case schema == "information_schema" && table == "tables":
		return catalog(seq, i, i+3, schemaTables, "tables"), true
	case schema == "information_schema" && table == "columns":
		return catalog(seq, i, i+3, schemaColumns, "columns"), true
	case schema == "pg_catalog" && table == "pg_tables":
		return catalog(seq, i, i+3, pgTables, "pg_tables"), true
	}
	return seq, false
}
