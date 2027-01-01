package cli

import "encoding/json"

// What an agent reads to use the server. Tool descriptions are in every
// session's context, so each sentence has to earn its tokens.

const mcpInstructions = `chatstrata is a read-only archive of the user's past AI chat and coding-agent sessions (Claude Code, claude.ai, Codex CLI, Oh My Pi, OpenCode, Hermes). To find where something was said or done, call search; to list, count or read conversations, call query with SQL. The database is SQLite, not DuckDB: common DuckDB/PostgreSQL forms (ILIKE, ::casts, date_trunc, regexp_*, INTERVAL) are translated, and an error names the replacement for the rest. Times are UTC text ('2026-12-31 08:15:30.123456Z'); datetime(x, 'localtime') converts. 1/2 is 0 and LIKE ignores ASCII case.`

const queryDescription = `Run one read-only SQL SELECT on the archive.
Tables: conversations(id, source_id, title, project, started_at, ended_at, message_count); messages(id, conversation_id, sequence_index, role, model, created_at); content_blocks(id, message_id, block_index, type, text, tool_name, payload JSON), type being text, thinking, tool_use or tool_result; view tool_calls(call_id, tool_name, input, conversation_id, project, source_id, created_at). Tool arguments are in payload/input, shaped differently per source: get_schema shows how to read them.
Returns {columns, rows, row_count, notes?, truncated?}. Whatever was cut is listed in truncated with how to get the rest. Queries stop after 30 s.`

const searchDescription = `Find past conversations by what was said or done; use this before query when you don't know which conversation. Words are ANDed; "quoted phrases" and prefix* work; punctuation (main.go, v2.1, foo-bar) is safe. Falls back to any word, then substring, and says so. Each hit has conversation_id, sequence_index, title, project and a snippet, and the response includes SQL to read around a hit.`

const schemaDescription = `Tables and columns, row counts, the sources, roles, block types and tool names present, date range, how to read tool payloads, SQL dialect notes and example queries. Call once before writing non-trivial SQL.`

var querySchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["sql"],"properties":{
"sql":{"type":"string"},
"max_rows":{"type":"integer","description":"default 500, max 5000"},
"max_cell_chars":{"type":"integer","description":"longer text cells are cut; default 4000, 0 = whole"},
"max_bytes":{"type":"integer","description":"response size; default 100000, max 500000"}}}`)

var searchSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["query"],"properties":{
"query":{"type":"string","description":"words to find"},
"in":{"type":"string","enum":["messages","tools","all"],"description":"messages (default): what was written and thought; tools: commands, file edits, tool output; all: both"},
"source":{"type":"string","description":"e.g. claude_code"},
"project":{"type":"string","description":"substring of the project path"},
"role":{"type":"string","description":"user, assistant, tool or system"},
"conversation_id":{"type":"string"},
"since":{"type":"string","description":"UTC date or time, inclusive"},
"until":{"type":"string","description":"UTC date or time, exclusive"},
"limit":{"type":"integer","description":"default 20, max 100"}}}`)

var emptySchema = json.RawMessage(`{"type":"object","additionalProperties":false}`)
