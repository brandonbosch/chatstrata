package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/query"
)

// synthetic writes Claude Code sessions, one per project, and returns an
// ingested archive. Each entry of said is a user message; one starting with
// "$ " is an assistant Bash call instead.
func synthetic(t *testing.T, sessions map[string][]string) string {
	t.Helper()
	dir := t.TempDir()
	root, db := filepath.Join(dir, "projects"), filepath.Join(dir, "archive.sqlite")
	session := 0
	for project, said := range sessions {
		session++
		var lines []string
		for i, s := range said {
			role, content := "user", any(s)
			if cmd, ok := strings.CutPrefix(s, "$ "); ok {
				role, content = "assistant", []any{map[string]any{"type": "tool_use", "id": fmt.Sprintf("c%d-%d", session, i), "name": "Bash", "input": map[string]any{"command": cmd}}}
			}
			line, err := json.Marshal(map[string]any{"type": role, "uuid": fmt.Sprintf("m%d-%d", session, i),
				"timestamp": fmt.Sprintf("2026-03-%02dT10:%02d:00Z", session, i%60), "cwd": "/work/" + project,
				"message": map[string]any{"role": role, "content": content}})
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, string(line))
		}
		folder := filepath.Join(root, "-work-"+project)
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, fmt.Sprintf("s%d.jsonl", session)), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run(t, "ingest", "claude_code", "--path", root, "--db", db)
	return db
}

type response struct {
	Columns   []string         `json:"columns"`
	Rows      []map[string]any `json:"rows"`
	RowCount  int              `json:"row_count"`
	Notes     []string         `json:"notes"`
	Truncated struct {
		Rows  string `json:"rows"`
		Cells string `json:"cells"`
	} `json:"truncated"`
	Error string `json:"error"`
	Hint  string `json:"hint"`
}

func numbers(n int) string {
	return fmt.Sprintf("WITH RECURSIVE r(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM r WHERE i < %d) ", n)
}

func TestQueryResponses(t *testing.T) {
	db := synthetic(t, map[string][]string{"alpha": {"hello", "$ ls"}})
	cs := connectMCP(t, db)
	ask := func(t *testing.T, args map[string]any) (response, string) {
		t.Helper()
		out := callText(t, cs, "query", args)
		var r response
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v: %.300s", err, out)
		}
		return r, out
	}
	sql := func(s string) map[string]any { return map[string]any{"sql": s} }
	has := func(t *testing.T, got string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%.400q lacks %q", got, w)
			}
		}
	}

	t.Run("one row per line in column order", func(t *testing.T) {
		_, out := ask(t, sql("SELECT 'b' AS b, 1 AS a UNION ALL SELECT '<x>', 2"))
		has(t, out, "\n{\"b\":\"b\",\"a\":1},\n{\"b\":\"<x>\",\"a\":2}],\n\"row_count\":2}")
	})
	t.Run("row limit", func(t *testing.T) {
		r, _ := ask(t, sql(numbers(600)+"SELECT i FROM r"))
		if r.RowCount != 500 {
			t.Errorf("rows = %d", r.RowCount)
		}
		has(t, r.Truncated.Rows, "Stopped at 500 rows; more exist", "LIMIT 500 OFFSET 500")
		if r, _ := ask(t, sql(numbers(500)+"SELECT i FROM r")); r.Truncated.Rows != "" {
			t.Errorf("exactly 500 rows marked cut: %s", r.Truncated.Rows)
		}
		r, _ = ask(t, map[string]any{"sql": numbers(9) + "SELECT i FROM r", "max_rows": 3})
		if r.RowCount != 3 || r.Truncated.Rows == "" {
			t.Errorf("max_rows: %+v", r)
		}
		r, _ = ask(t, map[string]any{"sql": "SELECT 1", "max_rows": 9999})
		has(t, strings.Join(r.Notes, " "), "lowered to its maximum, 5000")
	})
	t.Run("byte limit", func(t *testing.T) {
		r, out := ask(t, sql(numbers(400)+"SELECT printf('%.1000c', 'x') AS v FROM r"))
		if len(out) > 100_000 || r.RowCount < 90 || r.RowCount > 99 {
			t.Errorf("%d bytes, %d rows", len(out), r.RowCount)
		}
		has(t, r.Truncated.Rows, fmt.Sprintf("Stopped after %d rows at the 100 KB response limit", r.RowCount), fmt.Sprintf("OFFSET %d", r.RowCount), "max_bytes")
	})
	t.Run("cells are cut by characters", func(t *testing.T) {
		long := "SELECT replace(printf('%.5000c', 'x'), 'x', 'é') AS body"
		r, _ := ask(t, sql(long))
		if got := r.Rows[0]["body"].(string); got != strings.Repeat("é", 4000)+"…[+1000 chars]" {
			t.Errorf("cell ends %q", got[len(got)-40:])
		}
		has(t, r.Truncated.Cells, "1 cell cut to 4000 chars in column body", "selecting substr(replace(printf('%.5000c', 'x'), 'x', 'é'), 4001) in place of column body", "max_cell_chars")
		r, _ = ask(t, map[string]any{"sql": long, "max_cell_chars": 0})
		if r.Truncated.Cells != "" || len([]rune(r.Rows[0]["body"].(string))) != 5000 {
			t.Errorf("whole cell: %s", r.Truncated.Cells)
		}
	})
	t.Run("text after a NUL is kept and counted", func(t *testing.T) {
		r, _ := ask(t, map[string]any{"sql": "SELECT 'ab' || char(0) || 'cdefgh' AS v", "max_cell_chars": 4})
		if r.Rows[0]["v"] != "ab\x00c…[+5 chars]" {
			t.Errorf("%q", r.Rows[0]["v"])
		}
	})
	t.Run("a huge first row is cut to fit, not dropped", func(t *testing.T) {
		for _, args := range []map[string]any{
			{"sql": "SELECT printf('%.600000c', 'x') AS value", "max_cell_chars": 0},
			{"sql": "SELECT replace(printf('%.300000c', 'x'), 'x', char(34)) AS a, printf('%.300000c', 'y') AS b", "max_cell_chars": 0},
		} {
			r, out := ask(t, args)
			if r.RowCount != 1 || len(out) > 100_000 {
				t.Errorf("%d rows, %d bytes", r.RowCount, len(out))
			}
			has(t, r.Truncated.Cells, "first row alone exceeded max_bytes")
		}
	})
	t.Run("repeated names, blobs, booleans, infinities", func(t *testing.T) {
		r, _ := ask(t, sql("SELECT 1 AS id, 2 AS id, 3 AS id_2, zeroblob(7) AS b, 9e999 AS f"))
		if len(r.Rows[0]) != 5 || r.Rows[0]["b"] != "<blob 7 bytes>" || r.Rows[0]["f"] != nil {
			t.Errorf("%v", r.Rows[0])
		}
		has(t, strings.Join(r.Notes, " "), "renamed", "shown as null")
		r, _ = ask(t, sql("SELECT legacy FROM observations LIMIT 1"))
		if r.Rows[0]["legacy"] != false {
			t.Errorf("boolean = %v", r.Rows[0]["legacy"])
		}
	})
	t.Run("empty results explain an unknown value", func(t *testing.T) {
		for _, q := range []string{
			"SELECT * FROM tool_calls WHERE tool_name = 'bash'",
			"SELECT count(*) FROM conversations WHERE source_id IN ('claude', 'codex')",
		} {
			r, _ := ask(t, sql(q))
			has(t, strings.Join(r.Notes, " "), "no row has", "values include")
		}
		r, _ := ask(t, sql("SELECT * FROM messages WHERE role = 'user' AND id = 'x'"))
		if len(r.Notes) != 0 {
			t.Errorf("notes for a value that exists: %v", r.Notes)
		}
	})
	t.Run("escaped payload characters", func(t *testing.T) {
		r, _ := ask(t, sql("SELECT 1 FROM content_blocks WHERE payload LIKE '%a && b%'"))
		has(t, strings.Join(r.Notes, " "), `\u0026`)
	})
	t.Run("errors carry a hint", func(t *testing.T) {
		for q, want := range map[string]string{
			"DELETE FROM conversations":                "DELETE is not allowed",
			"SELECT 1; SELECT 2":                       "only one statement",
			"SELECT * FROM conversation":               "did you mean conversations",
			"SELECT content FROM content_blocks":       "did you mean text",
			"SELECT started FROM conversations":        "conversations has",
			"SELECT nope(1)":                           "no such function",
			"SELECT match_bm25(id, 'x') FROM messages": "search tool",
		} {
			r, out := ask(t, sql(q))
			if r.Error == "" || r.Hint == "" || !strings.Contains(out, want) {
				t.Errorf("%q: %s", q, out)
			}
		}
		for _, args := range []map[string]any{{"query": "SELECT 1"}, {"sql": "SELECT 1", "limit": 5}, {"sql": 3}} {
			if r, out := ask(t, args); r.Error == "" || r.Hint == "" {
				t.Errorf("%v: %s", args, out)
			}
		}
	})
	t.Run("syntax errors show where", func(t *testing.T) {
		r, _ := ask(t, sql("SELECT id FROM conversations WHERE ORDER BY id"))
		has(t, r.Hint, "<<here>>ORDER", "WHERE ")
	})
	t.Run("timeout", func(t *testing.T) {
		defer func(d time.Duration) { query.Timeout = d }(query.Timeout)
		query.Timeout = 200 * time.Millisecond
		r, _ := ask(t, sql(numbers(1000000000)+"SELECT count(*) FROM r"))
		has(t, r.Error+r.Hint, "exceeded 200ms", "nothing was returned", "conversation_id")
		if strings.Contains(r.Hint, "join conditions") {
			t.Errorf("one table: %s", r.Hint)
		}
		r, _ = ask(t, sql(numbers(100000)+"SELECT count(*) FROM r a, r b"))
		has(t, r.Hint, "first check the join conditions")
	})
	t.Run("command line", func(t *testing.T) {
		var stdout, stderr strings.Builder
		code := Run(context.Background(), []string{"query", numbers(9) + "SELECT i FROM r", "--max-rows", "2", "--json", "--db", db}, &stdout, &stderr)
		var rows []map[string]any
		if code != 0 || json.Unmarshal([]byte(stdout.String()), &rows) != nil || len(rows) != 2 {
			t.Errorf("exit %d: %s", code, stdout.String())
		}
		has(t, stderr.String(), "Truncated: Stopped at 2 rows")
		_, err := runErr("query", "SELECT content FROM content_blocks", "--db", db)
		if err == nil || !strings.Contains(err.Error(), "Hint:") {
			t.Errorf("CLI error: %v", err)
		}
	})
}
