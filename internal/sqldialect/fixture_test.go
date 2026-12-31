package sqldialect_test

import (
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3"

	"github.com/brandonbosch/chatstrata/v2/internal/sqlfunc"
)

const fixtureSQL = `
CREATE TABLE sources (id TEXT PRIMARY KEY, name TEXT, adapter_version TEXT, first_seen TEXT, last_ingested TEXT, config TEXT);
CREATE TABLE conversations (id TEXT PRIMARY KEY, source_id TEXT, source_native_id TEXT, title TEXT, project TEXT,
  started_at TEXT, ended_at TEXT, message_count INTEGER, content_hash TEXT, raw_path TEXT, metadata TEXT, ingested_at TEXT);
CREATE TABLE messages (id TEXT PRIMARY KEY, conversation_id TEXT, source_native_id TEXT, parent_message_id TEXT,
  role TEXT, model TEXT, created_at TEXT, sequence_index INTEGER, metadata TEXT);
CREATE TABLE content_blocks (block_rowid INTEGER PRIMARY KEY, id TEXT, message_id TEXT, block_index INTEGER,
  type TEXT, text TEXT, tool_name TEXT, tool_use_id TEXT, payload TEXT);
CREATE VIEW tool_calls AS SELECT id AS call_id, tool_name, payload AS input FROM content_blocks WHERE type = 'tool_use';
CREATE TABLE search_index_data (id INTEGER);
INSERT INTO sources VALUES ('cc', 'Claude Code', '1', '2026-01-01 00:00:00.000000Z', NULL, NULL);
INSERT INTO conversations VALUES
  ('c1', 'cc', 'n1', 'Fix the Build', '/a', '2026-01-31 10:00:00.000000Z', '2026-01-31 11:30:00.000000Z', 7, 'h', NULL, '{"version":"2"}', '2026-02-01 00:00:00.000000Z'),
  ('c2', 'cc', 'n2', 'Über migration', '/b', '2026-02-15 23:59:59.500000Z', '2026-02-17 00:00:00.000000Z', 3, 'h', NULL, NULL, '2026-02-17 00:00:00.000000Z'),
  ('c3', 'codex', 'n3', NULL, NULL, NULL, NULL, 2, 'h', NULL, NULL, '2026-02-17 00:00:00.000000Z');
INSERT INTO messages VALUES
  ('m1', 'c1', NULL, NULL, 'user', NULL, '2026-01-31 10:00:00.000000Z', 0, NULL),
  ('m2', 'c1', NULL, NULL, 'assistant', 'opus', '2026-01-31 10:05:00.000000Z', 1, NULL),
  ('m3', 'c2', NULL, NULL, 'user', 'sonnet', '2026-02-15 23:59:59.500000Z', 0, NULL);
INSERT INTO content_blocks VALUES
  (1, 'b1', 'm1', 0, 'text', 'please fix error[E0308] NOW', NULL, NULL, NULL),
  (2, 'b2', 'm2', 0, 'tool_use', NULL, 'Bash', 't1', '{"input":{"command":"go test","timeout":90},"T":"2026-01-31T10:05:00Z"}'),
  (3, 'b3', 'm2', 1, 'tool_result', 'ok', 'Bash', 't1', '{"is_error":true,"code":0,"s":"true"}'),
  (4, 'b4', 'm3', 0, 'tool_result', 'no', 'Read', 't2', '{"is_error":false,"code":1}');
`

func fixture(t testing.TB) *sqlite3.Conn {
	t.Helper()
	c, err := sqlite3.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := sqlfunc.Register(c); err != nil {
		t.Fatal(err)
	}
	if err := c.Exec(fixtureSQL); err != nil {
		t.Fatal(err)
	}
	return c
}

// run renders a result as rows joined by ";" and columns by "|".
func run(c *sqlite3.Conn, sql string) (names []string, out string, err error) {
	s, _, err := c.Prepare(sql)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = s.Close() }()
	for i := range s.ColumnCount() {
		names = append(names, s.ColumnName(i))
	}
	var rows []string
	for s.Step() {
		var cells []string
		for i := range s.ColumnCount() {
			v := "NULL"
			if s.ColumnType(i) != sqlite3.NULL {
				v = s.ColumnText(i)
			}
			cells = append(cells, v)
		}
		rows = append(rows, strings.Join(cells, "|"))
	}
	return names, strings.Join(rows, ";"), s.Err()
}
