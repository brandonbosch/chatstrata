package sqldialect

import "strings"

const allowedForms = "only read-only queries run here: SELECT, WITH ... SELECT, VALUES, EXPLAIN [QUERY PLAN], " +
	"DESCRIBE table, SHOW TABLES and metadata PRAGMAs"

// statement checks the statement's form and translates it.
func (t *translator) statement(seq []*node) ([]*node, *Error) {
	if len(seq) == 0 {
		return nil, fail("empty query", allowedForms)
	}
	first := seq[0]
	switch {
	case first.is("SELECT", "VALUES"), first.paren():
	case first.is("FROM"):
	case first.is("WITH"):
		for _, n := range seq {
			if n.is("INSERT", "UPDATE", "DELETE") || n.is("REPLACE") && at(seq, 1) != n && !containsCall(seq, n) {
				return nil, fail("WITH ... "+n.up+" would change the archive, which is read-only", allowedForms)
			}
		}
	case first.is("EXPLAIN"):
		i := 1
		if at(seq, 1).is("QUERY") && at(seq, 2).is("PLAN") {
			i = 3
		}
		if !at(seq, i).is("SELECT", "WITH") {
			return nil, fail("EXPLAIN works only on a query", "write EXPLAIN QUERY PLAN SELECT ...")
		}
		rest, err := t.statement(seq[i:])
		if err != nil {
			return nil, err
		}
		return append(seq[:i:i], rest...), nil
	case first.is("DESCRIBE", "DESC", "SHOW", "PRAGMA"):
		return t.metadata(seq)
	default:
		word := first.up
		if word == "" {
			word = first.text
		}
		return nil, fail(word+" is not allowed", allowedForms)
	}
	return t.transform(seq)
}

// containsCall reports whether n is used as a function name.
func containsCall(seq []*node, n *node) bool {
	for i, s := range seq {
		if s == n {
			return at(seq, i+1).paren()
		}
	}
	return false
}

// functionError rejects calls that have no exact translation.
func functionError(name string) *Error {
	lower := strings.ToLower(name)
	switch {
	case lower == "load_extension" || lower == "readfile" || lower == "writefile" || lower == "edit" || lower == "fts3_tokenizer":
		return fail(lower+"() is not allowed", "queries can only read the archive")
	case strings.HasPrefix(lower, "read_") || lower == "parquet_scan" || lower == "sniff_csv":
		return fail(lower+"() is not available: queries can only read the archive",
			"select from the archive tables (SHOW TABLES lists them)")
	}
	return nil
}
