# Search and SQL

Agents use the MCP tools `search`, `query` and `get_schema` ([setup](mcp.md)).
The CLI runs the same code.

## Start here

1. `get_schema` once: tables, columns, sources, tool names, date range.
2. `search` to find a conversation by what was said.
3. `query` to count, aggregate, or read around a hit.

## search

```json
{"query": "auth \"token refresh\" migrat*", "source": "claude_code", "since": "2026-03-01", "limit": 10}
```

- Words are ANDed. `"quoted phrases"` stay together. A trailing `*` is a
  prefix. Punctuation is safe: `foo-bar`, `main.go`, `C++`, `a:b`.
- If nothing has all the words, it tries any word, then a substring match, and
  says so in a note.
- Filters: `source`, `project` (substring), `role`, `conversation_id`,
  `since` (inclusive), `until` (exclusive), as `YYYY-MM-DD` or a timestamp, UTC.
- `in`: `messages` (default, what was written and thought), `tools` (commands,
  file edits, tool output) or `all`.
- `limit`: 20 by default, at most 100. At most 3 hits per conversation are
  shown; the response says how many were folded and whether more exist.
- Each hit has `conversation_id`, `message_id`, `sequence_index`, a snippet
  with matches in `« »`, and the response has ready SQL for reading around it.

```sh
chatstrata search "auth refactor" --source claude_code --since 2026-03-01 --limit 5
chatstrata search "go test" --in tools --project myproj --role assistant
chatstrata search "auth refactor" --json     # the same objects as the MCP tool
```

## query

```json
{"sql": "SELECT role, count(*) AS n FROM messages GROUP BY role", "max_rows": 500, "max_cell_chars": 4000, "max_bytes": 100000}
```

Only `sql` is required. One `SELECT` or `WITH` statement, or `DESCRIBE t`,
`SHOW TABLES`, `PRAGMA table_info(t)`.

Read the messages around a hit:

```sql
SELECT m.sequence_index, m.role, cb.type, cb.tool_name, substr(cb.text, 1, 2000) AS text
FROM messages m
JOIN content_blocks cb ON cb.message_id = m.id
WHERE m.conversation_id = 'CONVERSATION_ID' AND m.sequence_index BETWEEN 7 AND 17
ORDER BY m.sequence_index, cb.block_index;
```

Tool calls, with their input:

```sql
SELECT project, input->'input'->>'command' AS command, count(*) AS n
FROM tool_calls
WHERE tool_name = 'Bash' AND source_id = 'claude_code'
GROUP BY project, command ORDER BY n DESC LIMIT 20;
```

`tool_calls.input` is `content_blocks.payload`, so the arguments are under
`'input'`; their shape varies by source, and `get_schema` shows it. Tool output is a `tool_result` block: its `text`, joined to the call
by `tool_use_id`.

## Reading the data correctly

Role `user` also holds tool results and text the harness inserted, failure flags
differ between sources, and `tool_use_id` repeats across conversations.
`get_schema` gives the conditions to use.

## Dates are UTC

Timestamps are text like `2026-03-14 10:00:05.000000Z`, and date literals mean
UTC midnight.

```sql
-- One whole day. BETWEEN '2026-03-14' AND '2026-03-14' matches nothing.
SELECT count(*) FROM messages WHERE created_at >= '2026-03-14' AND created_at < '2026-03-15';

-- The last 7 days.
SELECT count(*) FROM messages WHERE created_at > now() - INTERVAL '7 days';

-- Local time: the machine's zone, or a named one.
SELECT datetime(created_at, 'localtime'), created_at AT TIME ZONE 'America/New_York' FROM messages LIMIT 5;
```

## Dialect

SQLite, plus the DuckDB and PostgreSQL forms agents usually write.

Translated: `ILIKE`, `x::type`, `INTERVAL` arithmetic, `now()`, `date_trunc`,
`date_part`, `extract(... from ...)`, `date_diff`, `strftime` with either
argument order, `AT TIME ZONE`, `GROUP BY ALL`, `ORDER BY ALL`, `string_agg`,
`median`, `quantile_cont`, `arg_max`, `bool_or`, `split_part`,
`regexp_matches`, `regexp_extract`, `~`, `information_schema`.

Rejected, with the replacement in the hint: `QUALIFY`, `DISTINCT ON`, list
literals such as `['a']`, `unnest`, `generate_series`, `SELECT * EXCLUDE`,
`match_bm25`, subtracting timestamps (use `date_diff`).

Different from DuckDB without an error:

- `7/2` is `3`. Multiply by `1.0` for a fraction.
- `LIKE` ignores ASCII case.
- NULLs sort first ascending, last descending.
- A selected column missing from `GROUP BY` takes an arbitrary row.
- `"double quotes"` are names; strings take single quotes.
- `~` matches anywhere in the value. Anchor with `^` and `$`.

Full-text search from SQL (a lower `rank` is better; words are stemmed):

```sql
SELECT m.conversation_id, snippet(search_index, 0, '[', ']', '…', 20) AS hit
FROM search_index
JOIN content_blocks cb ON cb.block_rowid = search_index.rowid
JOIN messages m ON m.id = cb.message_id
WHERE search_index MATCH '"token refresh" OR oauth'
ORDER BY rank LIMIT 20;
```

## Limits and truncation

| Limit | Default | Maximum |
|---|---|---|
| Rows (`max_rows`) | 500 | 5000 |
| Characters per cell (`max_cell_chars`) | 4000 | `0` returns the whole cell |
| Response bytes (`max_bytes`) | 100000 | 500000 |
| Time | 30 s | |

Nothing is cut silently. The response has `truncated.rows` or
`truncated.cells` saying what was left out and how to get it. A cut cell ends
in `…[+12345 chars]`, and the message gives the expression to select in that
column's place to read on, such as `substr(cb.text, 4001)`. A query that times
out returns no rows.

## Errors

A failed call returns `{"error": "...", "hint": "..."}`, with the hint where one
is known. For example, `SELECT contnt FROM content_blocks` fails with
`no such column: contnt` and a hint listing the table's columns.

## From the shell

```sh
chatstrata query "SELECT model, count(*) AS messages FROM messages GROUP BY model ORDER BY messages DESC" --json
chatstrata analyze activity --by month
chatstrata analyze tools
chatstrata analyze models
chatstrata analyze projects
chatstrata analyze conversations --longest 10
```

`query --json` prints a bare array of rows; truncation and notes go to stderr.
The limits are the flags `--max-rows`, `--max-cell-chars` and `--max-bytes`.

Queries never wait for the collector, and it never waits for them.
