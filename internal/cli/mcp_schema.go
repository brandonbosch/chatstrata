package cli

import (
	"context"
	"fmt"
	"strings"
)

// schema describes every table and view with its row count, as the Python
// chatstrata://schema resource does.
func (a archiveReader) schema(ctx context.Context) (string, error) {
	s, err := a.open(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = s.Close() }()
	conn := s.Conn()
	rows, err := conn.QueryContext(ctx, `SELECT name, type FROM sqlite_schema
		WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'search\_index%' ESCAPE '\'
		ORDER BY type, name`)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	type table struct{ name, kind string }
	var tables []table
	for rows.Next() {
		var t table
		if err := rows.Scan(&t.name, &t.kind); err != nil {
			return "", err
		}
		tables = append(tables, t)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}

	columnLines := func(table string) ([]string, error) {
		cols, err := conn.QueryContext(ctx, `SELECT name, type, "notnull" FROM pragma_table_info(?) ORDER BY cid`, table)
		if err != nil {
			return nil, err
		}
		defer func() { _ = cols.Close() }()
		var lines []string
		for cols.Next() {
			var name, dtype string
			var notNull bool
			if err := cols.Scan(&name, &dtype, &notNull); err != nil {
				return nil, err
			}
			line := fmt.Sprintf("    %-30s %s", name, dtype)
			if !notNull {
				line += " (nullable)"
			}
			lines = append(lines, line)
		}
		if err := cols.Err(); err != nil {
			return nil, err
		}
		return lines, nil
	}

	var schemaParts, statsParts []string
	for _, t := range tables {
		label := "TABLE"
		if t.kind == "view" {
			label = "VIEW"
		}
		lines, err := columnLines(t.name)
		if err != nil {
			return "", err
		}
		schemaParts = append(schemaParts, fmt.Sprintf("%s %s:\n%s", label, t.name, strings.Join(lines, "\n")))

		var n int64
		if err := conn.QueryRowContext(ctx, fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, t.name)).Scan(&n); err != nil {
			statsParts = append(statsParts, fmt.Sprintf("  %s: (unable to count)", t.name))
		} else {
			statsParts = append(statsParts, fmt.Sprintf("  %s: %s rows", t.name, thousands(n)))
		}
	}
	return fmt.Sprintf(`# ChatStrata Database Schema

%s

## Row Counts
%s

## Key Relationships
- conversations.source_id -> sources.id
- messages.conversation_id -> conversations.id
- content_blocks.message_id -> messages.id
- attachments.message_id -> messages.id
- tool_calls is a VIEW over content_blocks WHERE type = 'tool_use'
- labels.target_id -> conversations.id (conversation), messages.id (message), or content_blocks.id (tool_call)
- labels.run_id -> label_runs.id
- git_evidence.conversation_id -> conversations.id
- git_evidence.block_id -> content_blocks.id (the tool_use that ran git commit)

## Full-Text Search (FTS5)
search_index indexes content_blocks.text; its rowid is content_blocks.block_rowid.
FROM search_index JOIN content_blocks cb ON cb.block_rowid = search_index.rowid
WHERE search_index MATCH 'search terms' ORDER BY rank

## Example Queries
%s
`, strings.Join(schemaParts, "\n\n"), strings.Join(statsParts, "\n"), exampleQueries), nil
}

// thousands formats n with comma separators, like Python's f"{n:,}".
func thousands(n int64) string {
	s := fmt.Sprint(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}
