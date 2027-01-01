package sqldialect

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

var (
	noSuch   = regexp.MustCompile(`no such (column|function|table): ("?)([^\s"]+)`)
	nearWord = regexp.MustCompile(`near "([^"]*)": syntax error`)
)

// Explain adds a hint to an error SQLite returned for sqlText, the statement
// the agent wrote. tables maps table and view names to their columns.
func Explain(sqlText string, err error, tables map[string][]string) *Error {
	if err == nil {
		return nil
	}
	msg := strings.TrimPrefix(err.Error(), "sqlite3: SQL logic error: ")
	out := &Error{Msg: msg}
	if m := noSuch.FindStringSubmatch(msg); m != nil {
		name := strings.TrimRight(m[3], ",;:")
		switch m[1] {
		case "column":
			out.Hint = columnHint(sqlText, name, m[2] != "", tables)
		case "function":
			out.Hint = functionHint(name)
		case "table":
			out.Hint = tableHint(name, tables)
		}
		return out
	}
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "syntax error") || strings.Contains(lower, "incomplete input"):
		out.Hint = syntaxHint(msg)
	case strings.Contains(lower, "ambiguous column name"):
		out.Hint = "prefix the column with its table or alias, for example m.id"
	case strings.Contains(lower, "misuse of aggregate") || strings.Contains(lower, "misuse of window"):
		out.Hint = "aggregate in a subquery or CTE first, or filter aggregates with HAVING rather than WHERE"
	case strings.Contains(lower, "distinct aggregates"):
		out.Hint = "DISTINCT works with one argument only: deduplicate in a subquery first"
	case strings.Contains(lower, "wrong number of arguments"):
		out.Hint = "check the arguments; SQLite's form of this function may differ from DuckDB's"
	case strings.Contains(lower, "may not be used as a window function"):
		out.Hint = "compute it with GROUP BY in a CTE and join the result back"
	case strings.Contains(lower, "out of memory") || strings.Contains(lower, "too big"):
		out.Hint = "read less at once: filter with WHERE, select substr(text, 1, 500), add LIMIT"
	case strings.Contains(lower, "interrupted"):
		out.Hint = "the query ran too long: filter by created_at, type or conversation_id, or use search_index MATCH"
	case strings.Contains(lower, "fts5") || strings.Contains(lower, "unterminated string"):
		out.Hint = `quote MATCH terms: search_index MATCH '"foo-bar" OR "main.go"'`
	case strings.Contains(lower, "malformed json"):
		out.Hint = "guard with json_valid(value) before reading it as JSON"
	}
	return out
}

// distance is the Levenshtein distance between two short names.
func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diag := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			next := diag
			if a[i-1] != b[j-1] {
				next++
			}
			diag = row[j]
			row[j] = min(next, row[j]+1, row[j-1]+1)
		}
	}
	return row[len(b)]
}

func nearest(name string, choices []string) string {
	best, score := "", 1+len(name)/2
	sorted := slices.Sorted(slices.Values(choices))
	for _, c := range sorted {
		d := distance(strings.ToLower(name), strings.ToLower(c))
		if strings.HasPrefix(c, name+"_") || strings.HasSuffix(c, "_"+name) || name == c+"s" || c == name+"s" {
			d = 1
		}
		if d < score {
			best, score = c, d
		}
	}
	return best
}

// synonyms are names agents guess for the archive's columns and tables.
var synonyms = map[string]string{
	"conversation": "conversation_id", "session_id": "conversation_id", "message": "message_id",
	"content": "text", "body": "text", "timestamp": "created_at", "ts": "created_at", "time": "created_at",
	"date": "created_at", "source": "source_id", "name": "tool_name", "tool": "tool_name", "seq": "sequence_index",
	"sequence": "sequence_index", "position": "sequence_index", "cwd": "project", "path": "project",
	"sessions": "conversations", "blocks": "content_blocks", "tools": "tool_calls", "msgs": "messages",
}

// joins reach a column's table from one the statement already names.
var joins = []struct{ from, to, clause string }{
	{"content_blocks", "messages", "JOIN messages m ON m.id = content_blocks.message_id"},
	{"content_blocks", "conversations", "JOIN messages m ON m.id = content_blocks.message_id JOIN conversations c ON c.id = m.conversation_id"},
	{"messages", "content_blocks", "JOIN content_blocks cb ON cb.message_id = messages.id"},
	{"messages", "conversations", "JOIN conversations c ON c.id = messages.conversation_id"},
	{"conversations", "messages", "JOIN messages m ON m.conversation_id = conversations.id"},
	{"conversations", "content_blocks", "JOIN messages m ON m.conversation_id = conversations.id JOIN content_blocks cb ON cb.message_id = m.id"},
}

func joinTo(used, owners []string) string {
	for _, j := range joins {
		if slices.Contains(used, j.from) && slices.Contains(owners, j.to) {
			return j.clause
		}
	}
	return ""
}

// referenced returns the archive tables the statement names.
func referenced(sqlText string, tables map[string][]string) []string {
	toks, err := lex(sqlText)
	if err != nil {
		return nil
	}
	var out []string
	for _, t := range toks {
		name := strings.ToLower(strings.Trim(t.text, "\"`"))
		if _, ok := tables[name]; ok && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func columnHint(sqlText, name string, quoted bool, tables map[string][]string) string {
	if quoted {
		return `"..." names a column; write a string in single quotes: '` + name + `'`
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	name = strings.ToLower(name)
	if name == "estimated_size" {
		return "SQLite keeps no row estimates; use SELECT count(*) FROM the table"
	}
	used := referenced(sqlText, tables)
	var available, lists []string
	for _, t := range used {
		available = append(available, tables[t]...)
		lists = append(lists, t+" has "+strings.Join(tables[t], ", "))
	}
	var parts []string
	var owners []string
	for t, cols := range tables {
		if slices.Contains(cols, name) {
			owners = append(owners, t)
		}
	}
	slices.Sort(owners)
	switch {
	case len(owners) > 0:
		hint := name + " is a column of " + strings.Join(owners, ", ")
		if slices.ContainsFunc(used, func(u string) bool { return slices.Contains(owners, u) }) {
			hint += "; check which table alias you put before it (an alias from the SELECT list cannot be used by another result column)"
		} else if join := joinTo(used, owners); join != "" {
			hint += "; join it, for example " + join
		}
		parts = append(parts, hint)
	case synonyms[name] != "" && (len(available) == 0 || slices.Contains(available, synonyms[name])):
		parts = append(parts, "did you mean "+synonyms[name]+"?")
	default:
		if n := nearest(name, available); n != "" {
			parts = append(parts, "did you mean "+n+"?")
		}
	}
	parts = append(parts, lists...)
	if len(parts) == 0 {
		return "DESCRIBE a table to see its columns"
	}
	return strings.ReplaceAll(strings.Join(parts, ". "), "?. ", "? ")
}

var replacements = map[string]string{
	"first_value": "first_value() needs OVER (...)", "percentile_cont": "use quantile_cont(x, 0.9)",
	"percentile_disc": "use quantile_disc(x, 0.9)", "listagg": "use group_concat(x, ',')",
	"nvl": "use coalesce(x, y)", "isnull": "use x IS NULL or coalesce(x, y)", "decode": "use CASE WHEN",
	"datetime_trunc": "use date_trunc('day', ts)", "timestamp_trunc": "use date_trunc('day', ts)",
	"dateadd": "use ts_add(ts, n, 'day')", "regexp_count": "use json_array_length(regexp_extract_all(text, pattern))",
	"size": "use length() for text or json_array_length() for a JSON array", "cardinality": "use json_array_length(value)",
	"json_length": "use json_array_length(value)", "array_position": "use (SELECT key FROM json_each(list) WHERE value = x)",
}

// functions lists names an agent may have meant.
var functions = strings.Fields(`count sum avg min max total median quantile_cont quantile_disc mode stddev stddev_pop variance
	arg_max arg_min bool_or bool_and group_concat string_agg json_group_array coalesce nullif ifnull iif round abs ceil floor
	mod pow sqrt ln log10 exp length lower upper trim ltrim rtrim substr replace instr printf concat concat_ws left right
	split_part string_split contains starts_with ends_with prefix suffix reverse repeat lpad rpad md5 sha256 regexp_matches
	regexp_extract regexp_extract_all regexp_replace regexp_full_match regexp_escape date datetime julianday unixepoch strftime
	date_trunc date_part date_diff date_sub date_add ts_add to_ts to_timestamp epoch epoch_ms year month day hour minute second
	quarter week dayofweek isodow dayofyear dayname monthname to_bool json json_extract json_extract_string json_keys json_type
	json_valid json_array_length json_array_contains json_object json_array json_each row_number rank dense_rank lag lead
	first_value last_value greatest least`)

func functionHint(name string) string {
	name = strings.ToLower(name)
	if r := replacements[name]; r != "" {
		return r
	}
	// A suggestion that merely shares letters sends the agent the wrong way.
	near := func(c string) bool { return distance(name, c) <= min(2, max(1, len(name)-3)) }
	for _, c := range slices.Sorted(maps.Keys(unsupported)) {
		if known := strings.ToLower(c); near(known) {
			return known + "() doesn't exist here either: " + unsupported[c]
		}
	}
	if n := nearest(name, functions); n != "" && near(n) {
		return "did you mean " + n + "()?"
	}
	return "SELECT DISTINCT name FROM pragma_function_list lists the functions that exist"
}

func tableHint(name string, tables map[string][]string) string {
	if strings.ContainsAny(name, "/\\") || strings.HasSuffix(name, ".csv") || strings.HasSuffix(name, ".json") {
		return "queries can only read the archive"
	}
	if strings.HasPrefix(name, "fts_main_") {
		return "there is no DuckDB full-text schema; " + matchHint
	}
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		name = name[i+1:]
	}
	var names []string
	for t := range tables {
		names = append(names, t)
	}
	slices.Sort(names)
	hint := "tables are " + strings.Join(names, ", ")
	if n := synonyms[strings.ToLower(name)]; n != "" && tables[n] != nil {
		return "did you mean " + n + "? " + hint
	}
	if n := nearest(name, names); n != "" {
		return "did you mean " + n + "? " + hint
	}
	return hint
}

func syntaxHint(msg string) string {
	general := "the dialect is SQLite; check for a trailing clause or a DuckDB form such as list literals, PIVOT or QUALIFY"
	m := nearWord.FindStringSubmatch(msg)
	if m == nil {
		return general
	}
	switch strings.ToUpper(m[1]) {
	case "ANY", "ALL", "SOME":
		return "SQLite has no ANY/ALL: use x IN (SELECT ...) or compare with (SELECT max(y) ...)"
	case "FROM":
		return "a comma or expression is missing or extra just before FROM"
	case "(":
		return "something before this ( is not supported; table aliases cannot list columns, and json_each(x) AS t exposes t.key and t.value"
	}
	return general + "; the problem is near " + m[1]
}
