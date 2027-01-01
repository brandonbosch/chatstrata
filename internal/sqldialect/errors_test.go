package sqldialect_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/sqldialect"
)

func TestTranslateErrors(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{``, "empty query"},
		{`DELETE FROM messages`, "DELETE is not allowed"},
		{`ATTACH 'x' AS y`, "ATTACH is not allowed"},
		{`SELECT created_at AT TIME ZONE 'UTC' AT TIME ZONE 'America/Los_Angeles' FROM messages`, "apply it once"},
		{`SELECT TIMESTAMP '2026-01-01' AT TIME ZONE 'Europe/Paris'`, "only for an archive timestamp"},
		{`SELECT 1 FROM messages WHERE created_at AT TIME ZONE 'UTC' > now()`, "both sides"},
		{`SELECT to_char(created_at, 'YYYY-MM') FROM messages`, "strftime(created_at, '%Y-%m')"},
		{`SELECT to_char(created_at, 'Mon FMDD, HH24:MI') FROM messages`, "strftime(created_at, '%b %-d, %H:%M')"},
		{`SELECT to_char(n, '999D99') FROM t`, "printf"},
		{`SELECT role, count(*) AS n FROM messages GROUP BY role QUALIFY row_number() OVER (ORDER BY n DESC) = 1`,
			"row_number() OVER (ORDER BY count(*) DESC) AS rn"},
		{`SELECT 1; SELECT 2`, "only one statement"},
		{`WITH t AS (SELECT 1) DELETE FROM messages`, "read-only"},
		{`SELECT load_extension('x')`, "not allowed"},
		{`SELECT * FROM read_csv('x')`, "only read the archive"},
		{`SELECT * FROM 'x.csv'`, "only read the archive"},
		{`PRAGMA journal_mode = DELETE`, "not allowed"},
		{`SELECT * FROM pragma_journal_mode('off')`, "not available"},
		{`EXPLAIN DELETE FROM messages`, "only on a query"},
		{`DESCRIBE SELECT 1`, "LIMIT 1"},
		{`SELECT ended_at - started_at FROM conversations`, "date_diff('second', started_at, ended_at)"},
		{`SELECT max(ended_at) - min(started_at) FROM conversations`, "date_diff('second', min(started_at), max(ended_at))"},
		{`SELECT now() - created_at < INTERVAL 1 DAY FROM messages`, "ts_add(created_at, n, 'day')"},
		{`SELECT created_at + 1 FROM messages`, "INTERVAL '1 days'"},
		{`SELECT id, row_number() FROM messages QUALIFY row_number() OVER (ORDER BY id) = 1`,
			"SELECT * FROM (SELECT id, row_number(), row_number() OVER (ORDER BY id) AS rn FROM messages) WHERE rn = 1"},
		{`SELECT DISTINCT ON (role) role, id FROM messages ORDER BY role, id DESC`,
			"SELECT * FROM (SELECT role, id, row_number() OVER (PARTITION BY role ORDER BY role, id DESC) AS rn FROM messages) WHERE rn = 1"},
		{`SELECT unnest(json_keys(metadata)) FROM conversations`, "json_each("},
		{`SELECT * FROM generate_series(1, 3)`, "WITH RECURSIVE"},
		{`SELECT * EXCLUDE (id) FROM messages`, "name the columns"},
		{`SELECT COLUMNS('a.*') FROM messages`, "name the columns"},
		{`SELECT [1, 2]`, "json_array(1, 2)"},
		{`SELECT {'a': 1}`, "json_object"},
		{`SELECT title[1:8] FROM conversations`, "substr(title, start, length)"},
		{`SELECT 1 FROM messages WHERE role IN ['a']`, "IN ('a')"},
		{`SELECT list_transform(x, y -> y + 1) FROM t`, "json_each"},
		{`SELECT 'a' SIMILAR TO 'a|b'`, "x REGEXP '^(?:a|b)$'"},
		{`SELECT fts_main_content_blocks.match_bm25(id, 'sync relay') FROM content_blocks`, `MATCH '"sync" OR "relay"'`},
		{`SELECT CASE payload->>'e' WHEN 'true' THEN 1 END FROM content_blocks`, "CASE WHEN payload->>'e' = 'true'"},
		{`SELECT payload->>'n' > '5' FROM content_blocks`, "CAST(payload->>'n' AS REAL) > 5"},
		{`SELECT hash(id) FROM messages`, "md5"},
		{`SELECT 1 = ANY (SELECT 1)`, "IN (SELECT"},
		{`SELECT quantile_cont(x, [0.1, 0.9]) FROM t`, "one column per quantile"},
		{`SELECT x::INTEGER[] FROM t`, "json_each"},
		{`SELECT * FROM t WHERE a = ?`, "parameters"},
		{`SELECT format('{}', 1)`, "printf"},
		{`SELECT 1 FROM t LATERAL JOIN (SELECT 1)`, ""},
		{`SELECT a FROM t USING SAMPLE 5`, "ORDER BY random()"},
		{`SELECT 'abc`, "doubling"},
		{`SELECT (1`, "close every"},
		{`SELECT 1)`, "unbalanced"},
		{`SELECT ` + strings.Repeat("(", 1000), "nested too deeply"},
	} {
		got, err := sqldialect.Translate(c.in)
		if c.want == "" {
			continue // only has to not panic
		}
		var de *sqldialect.Error
		if !errors.As(err, &de) || !strings.Contains(de.Error(), c.want) {
			t.Errorf("%s: got %q, %v; want an error containing %q", c.in, got.SQL, err, c.want)
		}
	}
}

func TestForeignTextIsUntouched(t *testing.T) {
	for _, in := range []string{
		`SELECT 'a::int ILIKE now() QUALIFY' AS x`,
		`SELECT "now()", ` + "`x::y`" + `, [my col] FROM t`,
		"SELECT a,\n\tb  FROM t\nWHERE a LIKE '%x%' ORDER BY 1 NULLS LAST LIMIT 5",
		`SELECT count(*) FROM t WHERE a IS NOT DISTINCT FROM b AND c IS TRUE`,
		`SELECT sum(a) OVER (ORDER BY b RANGE BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) FROM t`,
		`EXPLAIN QUERY PLAN SELECT 1`,
		`SELECT range, offset, sample, top, first, last FROM t`,
		`WITH RECURSIVE n(i) AS (VALUES (1) UNION ALL SELECT i + 1 FROM n WHERE i < 3) SELECT i FROM n`,
		`SELECT * FROM t a LEFT JOIN u b ON (a.x = b.x) AND (a.y = 1)`,
		`PRAGMA index_list(messages)`,
	} {
		got, err := sqldialect.Translate(in)
		if err != nil || got.SQL != in {
			t.Errorf("%s: got %q, %v", in, got.SQL, err)
		}
	}
}

func TestNotes(t *testing.T) {
	for _, c := range []struct {
		in    string
		note  string
		dates bool
	}{
		{`SELECT 1/2`, "truncates", false},
		{`SELECT sum(a) / count(*) FROM t`, "truncates", false},
		{`SELECT 100.0 * a / b, avg(a) / 2, a::double / b FROM t`, "", false},
		{`SELECT 1 FROM messages WHERE created_at > '2026-01-01'`, "", true},
		{`SELECT 1 FROM messages WHERE created_at::date = '2026-01-01'`, "", true},
		{`SELECT 1 FROM messages WHERE created_at > '2026-01-01T00:00:00Z'`, "", false},
		{`SELECT 1 FROM t WHERE a ~ 'x'`, "anchor", false},
		{`SELECT 1 FROM t WHERE a LIKE 'mcp\_%'`, "ESCAPE", false},
	} {
		got, err := sqldialect.Translate(c.in)
		notes := strings.Join(got.Notes, " ")
		if err != nil || got.UsesDateLiteral != c.dates || (c.note == "") != (notes == "") || !strings.Contains(notes, c.note) {
			t.Errorf("%s: notes %q dates %v err %v", c.in, notes, got.UsesDateLiteral, err)
		}
	}
}

func TestExplain(t *testing.T) {
	db := fixture(t)
	tables := map[string][]string{}
	_, out, err := run(db, `SELECT s.name, p.name FROM sqlite_schema s, pragma_table_info(s.name) p`)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range strings.Split(out, ";") {
		table, column, _ := strings.Cut(row, "|")
		tables[table] = append(tables[table], column)
	}
	for _, c := range []struct{ in, want string }{
		{`SELECT conversation FROM messages`, "did you mean conversation_id?"},
		{`SELECT titel FROM conversations`, "did you mean title?"},
		{`SELECT role FROM content_blocks`, "role is a column of messages; join it, for example JOIN messages m"},
		{`SELECT nothing_like_it FROM sources`, "sources has id, name"},
		{`SELECT "Bash" FROM messages`, "single quotes: 'Bash'"},
		{`SELECT foo(1)`, "pragma_function_list"},
		{`SELECT nvl(1, 2)`, "coalesce"},
		{`SELECT medain(1)`, "did you mean median()?"},
		{`SELECT * FROM message`, "did you mean messages?"},
		{`SELECT * FROM fts_main_content_blocks.docs`, "search_index MATCH"},
		{`SELECT id FROM messages, conversations`, "prefix the column"},
		{`SELECT 1 WHERE count(*) > 1`, "HAVING"},
		{`SELECT median('a')`, "epoch(column)"},
	} {
		translated, terr := sqldialect.Translate(c.in)
		if terr != nil {
			t.Errorf("%s: %v", c.in, terr)
			continue
		}
		_, _, err := run(db, translated.SQL)
		if err == nil {
			t.Errorf("%s: ran", c.in)
			continue
		}
		if got := sqldialect.Explain(c.in, err, tables).Error(); !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.in, got, c.want)
		}
	}
}

func TestHintsUseTheCallersStatement(t *testing.T) {
	for sql, want := range map[string]string{
		"SELECT * FROM generate_series(3, 9, 2)":   "VALUES (3) UNION ALL SELECT n + 2 FROM series WHERE n + 2 <= 9",
		"SELECT * FROM range(5)":                   "VALUES (0) UNION ALL SELECT n + 1 FROM series WHERE n + 1 < 5",
		"SELECT * FROM generate_series(10, 1, -3)": "n + -3 >= 1",
		"SELECT * FROM generate_series(DATE '2026-01-01', DATE '2026-02-01', INTERVAL '1 week') t(d)": "SELECT date(n, '+7 day') FROM series WHERE date(n, '+7 day') <= '2026-02-01'",
		"SELECT * FROM generate_series('2026-01-01'::date, '2026-01-03'::date, INTERVAL 1 DAY)":       "date(n, '+1 day') <= '2026-01-03'",
	} {
		_, err := sqldialect.Translate(sql)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", sql, err)
		}
	}
	for sql, want := range map[string]string{
		"SELECT string_agg(DISTINCT a) FROM t":            "group_concat(DISTINCT a)",
		"SELECT string_agg(a) FROM t":                     "group_concat(a)",
		"SELECT string_agg(DISTINCT a ORDER BY a) FROM t": "group_concat(DISTINCT a ORDER BY a",
	} {
		got, err := sqldialect.Translate(sql)
		if err != nil || !strings.Contains(got.SQL, want) {
			t.Errorf("%s: %s %v", sql, got.SQL, err)
		}
	}
	for sql, noted := range map[string]bool{
		"SELECT a ~ 'x' FROM t": true, "SELECT a ~ '^x' FROM t": false, "SELECT a ~* 'x$' FROM t": false,
		`SELECT a ~ 'x\$' FROM t`: true, "SELECT a REGEXP 'x' FROM t": false,
	} {
		got, err := sqldialect.Translate(sql)
		if err != nil || strings.Contains(strings.Join(got.Notes, ""), "anywhere") != noted {
			t.Errorf("%s: %v %v", sql, got.Notes, err)
		}
	}
	for name, want := range map[string]string{
		"levenstein": "levenshtein() doesn't exist here either", "medain": "did you mean median()?", "frobnicate": "pragma_function_list",
	} {
		got := sqldialect.Explain("SELECT "+name+"(1)", errors.New("no such function: "+name), nil)
		if !strings.Contains(got.Hint, want) {
			t.Errorf("%s: %s", name, got.Hint)
		}
	}
}
