package sqldialect

import "strings"

// pragmas are the metadata pragmas that pass through.
var pragmas = map[string]bool{
	"table_info": true, "table_xinfo": true, "index_list": true, "index_info": true,
	"table_list": true, "function_list": true, "compile_options": true,
}

func metaQuery(sql string) []*node { return []*node{raw(sql)} }

func describe(table string) []*node {
	return metaQuery(`SELECT name AS column_name, type AS column_type, CASE WHEN "notnull" OR pk THEN 'NO' ELSE 'YES' END AS "null", ` +
		`CASE WHEN pk THEN 'PRI' END AS "key" FROM pragma_table_info(` + quote(table) + `) ORDER BY cid`)
}

func showTables() []*node {
	return metaQuery(`SELECT name FROM sqlite_schema WHERE type IN ('table', 'view') AND ` + userTables + ` ORDER BY name`)
}

func tableName(n *node) (string, bool) {
	switch n.kind {
	case kWord:
		return n.text, true
	case kQuoted:
		return n.text[1 : len(n.text)-1], true
	case kString:
		return unquote(n.text), true
	}
	return "", false
}

// metadata translates DESCRIBE, SHOW and PRAGMA.
func (t *translator) metadata(seq []*node) ([]*node, *Error) {
	first, rest := seq[0], seq[1:]
	switch {
	case first.is("DESCRIBE", "DESC"), first.is("SHOW") && at(rest, 0).is("COLUMNS") && at(rest, 1).is("FROM"):
		if first.is("SHOW") {
			rest = rest[2:]
		}
		if at(rest, 0).is("SELECT", "WITH") {
			return nil, fail("DESCRIBE of a query is not supported", "run the query with LIMIT 1 to see its columns, or DESCRIBE a table")
		}
		if len(rest) == 3 && rest[1].punct(".") {
			rest = rest[2:]
		}
		if name, ok := tableName(at(rest, 0)); ok && len(rest) == 1 {
			return describe(name), nil
		}
		return nil, fail("DESCRIBE takes one table name", "write DESCRIBE content_blocks")
	case first.is("SHOW"):
		if len(rest) == 1 && rest[0].is("TABLES") || len(rest) == 2 && rest[0].is("ALL") && rest[1].is("TABLES") {
			return showTables(), nil
		}
		return nil, fail("unsupported SHOW", "use SHOW TABLES or DESCRIBE table")
	}
	name := strings.ToLower(at(rest, 0).text)
	if name == "show_tables" && len(rest) == 1 {
		return showTables(), nil
	}
	if !pragmas[name] {
		return nil, fail("PRAGMA "+name+" is not allowed", "allowed: table_info, table_xinfo, index_list, index_info, table_list, function_list, compile_options")
	}
	var arg string
	if len(rest) == 2 && rest[1].paren() && len(rest[1].kids) == 1 {
		arg, _ = tableName(rest[1].kids[0])
	}
	if len(rest) != 1 && arg == "" {
		return nil, fail("malformed PRAGMA", "write PRAGMA "+name+"(table)")
	}
	if name == "table_info" {
		if arg == "" {
			return nil, fail("PRAGMA table_info needs a table", "write PRAGMA table_info(content_blocks)")
		}
		return describe(arg), nil
	}
	return seq, nil
}
