package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/store"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestQueriesCannotReadOutsideArchive(t *testing.T) {
	root, db := fixture(t)
	run(t, "ingest", "claude_code", "--path", root, "--db", db)
	cs := connectMCP(t, db)
	sentinel := filepath.Join(t.TempDir(), "private.txt")
	const secret = "SYNTHETIC_FILE_MUST_NOT_REACH_AGENT"
	if err := os.WriteFile(sentinel, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"SELECT readfile('" + sentinel + "')",
		"SELECT load_extension('" + sentinel + "')",
		"ATTACH '" + sentinel + "' AS other",
	} {
		out := callText(t, cs, "query", map[string]any{"sql": sql})
		var result map[string]any
		if err := json.Unmarshal([]byte(out), &result); err != nil || result["error"] == nil || strings.Contains(out, secret) {
			t.Errorf("MCP permitted %q: %s", sql, out)
		}
		if out, err := runErr("query", sql, "--db", db); err == nil || strings.Contains(out, secret) {
			t.Errorf("CLI permitted %q: %s", sql, out)
		}
	}
	// Enforcement must survive bypassing the SQL keyword validator entirely.
	s, err := store.OpenReadOnly(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Restrict(); err != nil {
		t.Fatal(err)
	}
	copyTo := filepath.Join(t.TempDir(), "copy.sqlite")
	for _, sql := range []string{
		"PRAGMA query_only = OFF",
		"PRAGMA journal_mode = DELETE",
		"ATTACH '" + copyTo + "' AS other",
		"VACUUM INTO '" + copyTo + "'",
		"DELETE FROM conversations",
		"CREATE TEMP TABLE t (x)",
		"BEGIN IMMEDIATE",
		"SELECT load_extension('x')",
	} {
		if _, err := s.Conn().ExecContext(context.Background(), sql); err == nil {
			t.Errorf("read connection allowed %q", sql)
		}
	}
	if _, err := os.Stat(copyTo); err == nil {
		t.Error("read connection wrote another file")
	}
	out := callText(t, cs, "query", map[string]any{"sql": "PRAGMA table_info('conversations')"})
	if !strings.Contains(out, `"row_count"`) || strings.Contains(out, `"error"`) {
		t.Errorf("safe metadata query failed: %s", out)
	}
}

// A query that reaches the reader's memory cap is an error, not a crash.
func TestQueryBeyondMemoryCap(t *testing.T) {
	root, db := fixture(t)
	run(t, "ingest", "claude_code", "--path", root, "--db", db)
	cs := connectMCP(t, db)
	const hog = "SELECT zeroblob(120000000) AS a, zeroblob(120000000) AS b, zeroblob(120000000) AS c"
	out := callText(t, cs, "query", map[string]any{"sql": hog})
	if !strings.Contains(out, "more memory than a reader may use") {
		t.Errorf("MCP: %.300s", out)
	}
	if _, err := runErr("query", hog, "--db", db); err == nil || !strings.Contains(err.Error(), "memory") {
		t.Errorf("CLI: %v", err)
	}
	if out := callText(t, cs, "query", map[string]any{"sql": "SELECT 1 AS n"}); !strings.Contains(out, `"n": 1`) {
		t.Errorf("server after the cap: %s", out)
	}
}

func TestMCPResponseBudget(t *testing.T) {
	root, db := fixture(t)
	run(t, "ingest", "claude_code", "--path", root, "--db", db)
	cs := connectMCP(t, db)
	for _, tc := range []struct {
		name, sql string
		wantRows  int
	}{
		{"huge single row", "SELECT printf('%.600000c', 'x') AS value", 0},
		{"escaped single row", "SELECT replace(printf('%.300000c', 'x'), 'x', char(34)) AS value", 0},
		{"keep small prefix", "WITH RECURSIVE r(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM r WHERE i < 1) " +
			"SELECT CASE WHEN i = 0 THEN 'small' ELSE printf('%.600000c', 'x') END AS value FROM r ORDER BY i", 1},
		{"row limit", "WITH RECURSIVE r(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM r WHERE i < 500) SELECT i FROM r", 500},
		{"cumulative bytes", "WITH RECURSIVE r(i) AS (SELECT 0 UNION ALL SELECT i+1 FROM r WHERE i < 499) SELECT printf('%.2000c', 'x') AS value FROM r", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := callText(t, cs, "query", map[string]any{"sql": tc.sql})
			var result queryResult
			if err := json.Unmarshal([]byte(out), &result); err != nil {
				t.Fatal(err)
			}
			if len(out) > maxResultBytes || !result.Truncated || result.Note == "" {
				t.Fatalf("budget not enforced: %d bytes, %d rows, truncated=%v", len(out), result.RowCount, result.Truncated)
			}
			if tc.wantRows >= 0 && result.RowCount != tc.wantRows {
				t.Errorf("rows=%d, want %d", result.RowCount, tc.wantRows)
			}
			if tc.wantRows < 0 && (result.RowCount == 0 || result.RowCount >= 500) {
				t.Errorf("did not retain bounded row prefix: %d", result.RowCount)
			}
			cli := run(t, "query", tc.sql, "--db", db, "--json")
			if len(cli) > maxResultBytes || !json.Valid([]byte(cli)) {
				t.Errorf("CLI response not bounded valid JSON: %d bytes", len(cli))
			}
		})
	}
}

func TestConcurrentMCPQueries(t *testing.T) {
	root, db := fixture(t)
	run(t, "ingest", "claude_code", "--path", root, "--db", db)
	cs := connectMCP(t, db)
	var wg sync.WaitGroup
	errors := make(chan error, 12)
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "query", Arguments: map[string]any{"sql": "SELECT count(*) AS n FROM conversations"}})
			if err != nil {
				errors <- err
				return
			}
			if len(res.Content) != 1 {
				errors <- fmt.Errorf("unexpected query content")
				return
			}
			text, ok := res.Content[0].(*mcp.TextContent)
			if !ok || !strings.Contains(text.Text, `"n": 2`) || strings.Contains(text.Text, `"error"`) {
				errors <- fmt.Errorf("concurrent query failed: %v", res.Content)
			}
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		t.Error(err)
	}
}
