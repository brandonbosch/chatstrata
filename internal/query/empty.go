package query

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// filtered are the columns whose values come from a small known set, with the
// table that says which exist.
var filtered = map[string]string{
	"source_id": "conversations", "role": "messages", "type": "content_blocks", "tool_name": "content_blocks",
}

var equality = regexp.MustCompile(`(?i)\b(source_id|role|type|tool_name)\s*(?:==?\s*('(?:[^']|'')*')|IN\s*\(\s*('(?:[^']|'')*'(?:\s*,\s*'(?:[^']|'')*')*)\s*\))`)
var literal = regexp.MustCompile(`'((?:[^']|'')*)'`)

// emptyReasons says which = or IN filters name a value no row has, the usual
// reason a query finds nothing. It is cheap: each value is an index lookup.
func emptyReasons(ctx context.Context, s *store.Store, sqlText string) []string {
	lower := strings.ToLower(sqlText)
	if !slices.ContainsFunc([]string{"conversations", "messages", "content_blocks", "tool_calls"}, func(t string) bool {
		return strings.Contains(lower, t)
	}) {
		return nil
	}
	var notes []string
	seen := map[string]bool{}
	for _, m := range equality.FindAllStringSubmatch(sqlText, 8) {
		column := strings.ToLower(m[1])
		table := filtered[column]
		for _, v := range literal.FindAllStringSubmatch(m[2]+m[3], 8) {
			value := strings.ReplaceAll(v[1], "''", "'")
			if seen[column+"\x00"+value] {
				continue
			}
			seen[column+"\x00"+value] = true
			found, err := Strings(ctx, s, fmt.Sprintf("SELECT 1 FROM %s WHERE %s = ? LIMIT 1", table, column), value)
			if err != nil || len(found) > 0 {
				continue
			}
			if values := Suggest(ctx, s, table, column, value); len(values) > 0 {
				notes = append(notes, fmt.Sprintf("no row has %s = '%s'; values include %s", column, value, Quoted(values)))
			}
		}
	}
	return notes
}

// Strings returns the first column of each row.
func Strings(ctx context.Context, s *store.Store, sqlText string, args ...any) ([]string, error) {
	var out []string
	err := s.Select(ctx, sqlText, args, nil, func(r store.Row) (bool, error) {
		out = append(out, string(r.Text(0)))
		return len(out) < 1000, nil
	})
	return out, err
}

// Suggest lists values of a column, those resembling wanted first and then the
// most common.
func Suggest(ctx context.Context, s *store.Store, table, column, wanted string) []string {
	all, err := Strings(ctx, s, fmt.Sprintf("SELECT %[1]s FROM %[2]s WHERE %[1]s IS NOT NULL GROUP BY 1 ORDER BY count(*) DESC", column, table))
	if err != nil {
		return nil
	}
	w := strings.ToLower(wanted)
	var like, rest []string
	for _, v := range all {
		l := strings.ToLower(v)
		if w != "" && (strings.Contains(l, w) || strings.Contains(w, l)) {
			like = append(like, v)
		} else {
			rest = append(rest, v)
		}
	}
	out := append(like, rest...)
	return out[:min(len(out), 12)]
}

// Quoted writes values as SQL strings.
func Quoted(values []string) string {
	q := make([]string, len(values))
	for i, v := range values {
		q[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return strings.Join(q, ", ")
}
