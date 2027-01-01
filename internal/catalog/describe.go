package catalog

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// main are the tables agents read, in the order they are described, with what
// each holds. Other tables are only named.
var main = []struct{ name, about string }{
	{"conversations", "one session; project is its working directory or workspace"},
	{"messages", "sequence_index orders them within a conversation"},
	{"content_blocks", "the parts of a message, ordered by block_index; text is message, thinking or tool output (NULL for tool_use)"},
	{"tool_calls", "view of the tool_use blocks; input is the payload"},
	{"attachments", ""},
	{"git_evidence", "git commits, pushes and PRs seen in transcripts; not verified against a repository"},
	{"check_runs", "test and check commands and how they ended"},
	{"labels", "classifier answers; target_id is a conversation, message or content_blocks id"},
	{"label_runs", ""},
	{"divergences", "conversations continued differently on two devices"},
	{"sources", ""},
}

// TypedText is the condition that leaves what a person typed, of the text in
// user messages. The rest of role 'user' is tool results and inserted text.
const TypedText = `m.role = 'user' AND cb.type = 'text' AND cb.text NOT REGEXP '^\s*(<|\[(Request|Image|IMPORTANT: Background)|# AGENTS\.md|This session is being continued|Base directory for this skill|Another Claude session|The following is the Codex agent history)'`

const notes = `## Traps
- role 'user' is mostly not the person: it holds tool results and text the harness inserted (and prompts one agent wrote for another). What was typed: ` + TypedText + `
- Failed tool results: payload->>'is_error' = 1 (claude_code, claude_export: always set; codex_cli: on about 60% of results; opencode: only when the tool itself failed, not for a non-zero shell exit) or payload->>'isError' = 1 (omp; payload->>'$.details.__synthetic' = 1 means the call never ran). hermes_agent has no flag: CASE WHEN json_valid(cb.text) THEN cb.text->>'exit_code' END <> 0. codex_cli without a flag: look in text for 'exited with code N' or '"exit_code":N'.
- tool_use_id repeats across conversations: pair a result with its call on tool_use_id AND conversation_id. Most claude_export results have none.
- opencode results carry the call's timestamp, so durations come out 0.
- conversations.ended_at can be later than the last message; use max(messages.created_at).
- now() and current_date are UTC.

## Reading tool calls
payload differs by source: {"input":{...}} (claude_code, claude_export, opencode), {"arguments":{...}} (omp), {"arguments":"<JSON string>"} (codex_cli exec_command, hermes_agent), {"input":"<JavaScript>"} (codex_cli exec).
Shell commands (keep both filters: other rows have no command, and a few argument strings aren't JSON):
    SELECT coalesce(payload->'input'->>'command', payload->>'arguments'->>'command', payload->>'arguments'->>'cmd') AS command
    FROM content_blocks WHERE type = 'tool_use' AND tool_name IN ('Bash', 'bash', 'terminal', 'exec_command')   -- exec's script: payload->>'input'
File paths: payload->'input'->>'file_path' (claude_code), ->>'filePath' (opencode), payload->'arguments'->>'path' (omp).
Some sources set tool_name on results too: count calls in tool_calls.
payload is JSON text with < > & stored as \u003c \u003e \u0026: filter the extracted value.

## SQL dialect
SQLite. These DuckDB/PostgreSQL forms work: ILIKE, x::type, ~ and regexp_*, date_trunc, date_part, date_diff, INTERVAL, string_agg, median, quantile_cont, arg_max, bool_or, window functions, FROM-first, GROUP BY ALL. QUALIFY, unnest, DISTINCT ON, list literals and [i] indexing don't; the error names the replacement.
- Timestamps are UTC text 'YYYY-MM-DD HH:MM:SS.ffffffZ'; text order is time order; datetime(x, 'localtime') converts. Subtract with date_diff.
- 1/2 is 0. LIKE ignores ASCII case. NULLs sort first ascending. A selected column missing from GROUP BY takes an arbitrary row.
- Text search: search_index MATCH '"a phrase" OR term' joined on content_blocks.block_rowid = search_index.rowid, ORDER BY rank. The search tool does the quoting for you.

## Examples
    -- recent conversations in a project
    SELECT id, source_id, title, started_at, message_count FROM conversations WHERE project LIKE '%myrepo%' ORDER BY started_at DESC LIMIT 20
    -- read a stretch of one conversation
    SELECT m.sequence_index, m.role, cb.type, cb.tool_name, substr(coalesce(cb.text, cb.payload), 1, 1000) AS text
    FROM messages m JOIN content_blocks cb ON cb.message_id = m.id
    WHERE m.conversation_id = '<id>' AND m.sequence_index BETWEEN 0 AND 20 ORDER BY m.sequence_index, cb.block_index
`

// Describe is the text of get_schema: what is in the archive and how to read it.
func Describe(ctx context.Context, s *store.Store, now time.Time) (string, error) {
	cols, err := columns(ctx, s)
	if err != nil {
		return "", err
	}
	d := describer{ctx: ctx, s: s}
	byTable := map[string][]string{}
	var others []string
	for _, c := range cols {
		if _, ok := byTable[c.table]; !ok && !slices.ContainsFunc(main, func(m struct{ name, about string }) bool { return m.name == c.table }) && c.table != "search_index" {
			others = append(others, c.table)
		}
		// Only types that change how a column is read are worth their tokens.
		name := c.name
		if k := typeName(c.kind); k == "json" || k == "boolean" || k == "timestamp" && !strings.HasSuffix(name, "_at") {
			name += " " + k
		}
		byTable[c.table] = append(byTable[c.table], name)
	}
	d.b.WriteString("# chatstrata archive\n\n## Tables\n")
	for _, t := range main {
		if byTable[t.name] == nil {
			continue
		}
		fmt.Fprintf(&d.b, "%s(%s)", t.name, strings.Join(byTable[t.name], ", "))
		if t.name != "tool_calls" {
			fmt.Fprintf(&d.b, " [%s rows]", d.one("SELECT count(*) FROM "+t.name))
		}
		if t.about != "" {
			d.b.WriteString(": " + t.about)
		}
		d.b.WriteByte('\n')
	}
	d.b.WriteString("search_index: FTS5 over content_blocks.text\nInternal: " + strings.Join(others, ", ") + "\n")
	d.b.WriteString("Joins: conversations.source_id = sources.id; messages.conversation_id = conversations.id; content_blocks.message_id = messages.id; columns ending _at are UTC timestamps.\n")

	d.b.WriteString("\n## Contents\n")
	d.counts("sources", "SELECT source_id, count(*) FROM conversations GROUP BY 1 ORDER BY 2 DESC")
	d.counts("roles", "SELECT role, count(*) FROM messages GROUP BY 1 ORDER BY 2 DESC")
	d.counts("block types", "SELECT type, count(*) FROM content_blocks GROUP BY 1 ORDER BY 2 DESC")
	// Only calls: some sources also name the tool on its result.
	d.counts("top tool_name by calls", "SELECT tool_name, count(*) FROM content_blocks WHERE type = 'tool_use' AND tool_name IS NOT NULL GROUP BY 1 ORDER BY 2 DESC LIMIT 30")
	fmt.Fprintf(&d.b, "messages from %s to %s\nThis machine is UTC%s.\n\n",
		d.one("SELECT min(created_at) FROM messages"), d.one("SELECT max(created_at) FROM messages"), now.Format("-07:00"))
	d.b.WriteString(notes)
	return d.b.String(), d.err
}

// describer keeps the first error so the description reads straight through.
type describer struct {
	ctx context.Context
	s   *store.Store
	b   strings.Builder
	err error
}

func (d *describer) pairs(sqlText string) (out [][2]string) {
	if d.err != nil {
		return nil
	}
	d.err = d.s.Select(d.ctx, sqlText, nil, func(names []string) error { return nil }, func(r store.Row) (bool, error) {
		var p [2]string
		p[0] = string(r.Text(0))
		if strings.Contains(sqlText, ", count(*)") {
			p[1] = string(r.Text(1))
		}
		out = append(out, p)
		return true, nil
	})
	return out
}

func (d *describer) one(sqlText string) string {
	if p := d.pairs(sqlText); len(p) > 0 {
		return p[0][0]
	}
	return ""
}

func (d *describer) counts(label, sqlText string) {
	var parts []string
	for _, p := range d.pairs(sqlText) {
		parts = append(parts, p[0]+" "+p[1])
	}
	fmt.Fprintf(&d.b, "%s: %s\n", label, strings.Join(parts, ", "))
}
