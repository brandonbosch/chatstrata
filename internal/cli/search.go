package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

func runSearch(e *env, args []string) error {
	fs := newFlagSet(e, "search", `search QUERY [--db PATH] [--source NAME] [--since YYYY-MM-DD] [--until YYYY-MM-DD] [--limit N] [--json]`)
	db := fs.String("db", "", "Override the database path.")
	source := fs.String("source", "", "Filter to a specific source (e.g. claude_code).")
	since := fs.String("since", "", "Only include messages after this date (YYYY-MM-DD).")
	until := fs.String("until", "", "Only include messages before this date (YYYY-MM-DD).")
	limit := fs.Int("limit", 20, "Maximum number of results.")
	asJSON := fs.Bool("json", false, "Output results as JSON.")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usageError{"expected exactly one QUERY"}
	}
	query := positional[0]

	var conditions []string
	var params []any
	if *source != "" {
		conditions = append(conditions, "c.source_id = ?")
		params = append(params, *source)
	}
	for _, bound := range []struct {
		value, op, flag string
	}{{*since, ">=", "--since"}, {*until, "<", "--until"}} {
		if bound.value == "" {
			continue
		}
		t, err := time.Parse("2006-01-02", bound.value)
		if err != nil {
			return usageError{fmt.Sprintf("%s must be YYYY-MM-DD", bound.flag)}
		}
		conditions = append(conditions, "m.created_at "+bound.op+" ?")
		params = append(params, store.TimeOf(&t))
	}

	s, err := openForReading(e, *db)
	if s == nil || err != nil {
		return err
	}
	defer func() { _ = s.Close() }()

	results, err := search(e.ctx, s, query, conditions, params, *limit)
	if err != nil {
		return err
	}

	if len(results) == 0 && !*asJSON {
		_, _ = fmt.Fprintln(e.stdout, "No results.")
		return nil
	}
	if *asJSON {
		out := make([]map[string]any, len(results))
		for i, r := range results {
			var created any
			if r.createdAt.Valid {
				created = r.createdAt.String()
			}
			out[i] = map[string]any{
				"score": r.score, "conversation_id": r.conversationID, "title": nullable(r.title),
				"source": r.source, "project": nullable(r.project), "role": r.role,
				"created_at": created, "snippet": snippet(r.text.String, query),
			}
		}
		enc := json.NewEncoder(e.stdout)
		enc.SetEscapeHTML(false) // as Python's json.dumps
		enc.SetIndent("", "  ")
		return enc.Encode(out)
	}

	_, _ = fmt.Fprintf(e.stdout, "  (keyword search, %d results)\n\n", len(results))
	for i, r := range results {
		if i > 0 {
			_, _ = fmt.Fprintln(e.stdout)
		}
		title := "(untitled)"
		if r.title.Valid && r.title.String != "" {
			title = r.title.String
		}
		ts := "?"
		if r.createdAt.Valid {
			ts = r.createdAt.String()[:19] + "Z"
		}
		_, _ = fmt.Fprintf(e.stdout, "  [%s] %s\n", r.source, title)
		_, _ = fmt.Fprintf(e.stdout, "  %s @ %s  (score: %.2f)\n", r.role, ts, r.score)
		_, _ = fmt.Fprintf(e.stdout, "  %s\n", snippet(r.text.String, query))
	}
	return nil
}

type searchResult struct {
	score          float64
	conversationID string
	title          sql.NullString
	source         string
	project        sql.NullString
	role           string
	createdAt      store.Time
	text           sql.NullString
}

func nullable(s sql.NullString) any {
	if s.Valid {
		return s.String
	}
	return nil
}

// searchColumns are what a result is scanned from, after its score.
const searchColumns = `c.id, c.title, c.source_id, c.project, m.role, m.created_at, cb.text`

// search ranks the blocks containing any of the query's words. A query with no
// word to index, such as punctuation, is matched as a substring.
func search(ctx context.Context, s *store.Store, query string, conditions []string, params []any, limit int) ([]searchResult, error) {
	var terms []string
	for _, word := range strings.Fields(query) {
		if strings.IndexFunc(word, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0 {
			terms = append(terms, `"`+strings.ReplaceAll(word, `"`, `""`)+`"`)
		}
	}
	if len(terms) == 0 {
		where := strings.Join(append([]string{"instr(cb.text, ?) > 0"}, conditions...), " AND ")
		sqlText := `SELECT 1.0, ` + searchColumns + `
			FROM content_blocks cb
			JOIN messages m ON m.id = cb.message_id
			JOIN conversations c ON c.id = m.conversation_id
			WHERE ` + where + ` ORDER BY m.created_at DESC, cb.block_index LIMIT ?`
		return runSearchQuery(ctx, s, sqlText, append(append([]any{query}, params...), limit))
	}
	where := strings.Join(append([]string{"search_index MATCH ?"}, conditions...), " AND ")
	sqlText := `SELECT -bm25(search_index), ` + searchColumns + `
		FROM search_index
		JOIN content_blocks cb ON cb.block_rowid = search_index.rowid
		JOIN messages m ON m.id = cb.message_id
		JOIN conversations c ON c.id = m.conversation_id
		WHERE ` + where + ` ORDER BY rank LIMIT ?`
	return runSearchQuery(ctx, s, sqlText, append(append([]any{strings.Join(terms, " OR ")}, params...), limit))
}

func runSearchQuery(ctx context.Context, s *store.Store, sqlText string, args []any) ([]searchResult, error) {
	rows, err := s.Conn().QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var results []searchResult
	for rows.Next() {
		var r searchResult
		if err := rows.Scan(&r.score, &r.conversationID, &r.title, &r.source, &r.project,
			&r.role, &r.createdAt, &r.text); err != nil {
			return nil, err
		}
		results = append(results, r)
	}
	return results, rows.Err()
}

// snippet returns text around the first occurrence of the query's first term,
// ported from chatstrata/core/search.py. Offsets are in characters.
func snippet(text, query string, contextChars ...int) string {
	n := 120
	if len(contextChars) > 0 {
		n = contextChars[0]
	}
	if text == "" {
		return ""
	}
	first := query
	if fields := strings.Fields(query); len(fields) > 0 {
		first = fields[0]
	}
	runes := []rune(text)
	idx := indexRunesFold(runes, []rune(first))
	if idx == -1 {
		if len(runes) > n*2 {
			return string(runes[:n*2]) + "..."
		}
		return text
	}
	start := max(0, idx-n)
	end := min(len(runes), idx+len([]rune(first))+n)
	prefix, suffix := "", ""
	if start > 0 {
		prefix = "..."
	}
	if end < len(runes) {
		suffix = "..."
	}
	return prefix + string(runes[start:end]) + suffix
}

func indexRunesFold(haystack, needle []rune) int {
	if len(needle) == 0 {
		return 0
	}
outer:
	for i := 0; i+len(needle) <= len(haystack); i++ {
		for j, r := range needle {
			if unicode.ToLower(haystack[i+j]) != unicode.ToLower(r) {
				continue outer
			}
		}
		return i
	}
	return -1
}
