// Package catalog describes the archive to agents: its tables for error hints
// and the text get_schema returns.
package catalog

import (
	"context"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// listColumns skips the full-text index's shadow tables.
const listColumns = `SELECT s.name, p.name, p.type FROM sqlite_schema s, pragma_table_info(s.name) p
	WHERE s.type IN ('table', 'view') AND s.name NOT LIKE 'sqlite\_%' ESCAPE '\' AND s.name NOT LIKE 'search\_index\_%' ESCAPE '\'
	ORDER BY s.name, p.cid`

type column struct{ table, name, kind string }

func columns(ctx context.Context, s *store.Store) ([]column, error) {
	var out []column
	err := s.Select(ctx, listColumns, nil, nil, func(r store.Row) (bool, error) {
		out = append(out, column{string(r.Text(0)), string(r.Text(1)), string(r.Text(2))})
		return true, nil
	})
	return out, err
}

// Tables maps each table and view to its column names.
func Tables(ctx context.Context, s *store.Store) (map[string][]string, error) {
	cols, err := columns(ctx, s)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, c := range cols {
		out[c.table] = append(out[c.table], c.name)
	}
	return out, nil
}

// typeName drops the TEXT that stored timestamps and JSON carry (ADR 0016).
func typeName(declared string) string {
	t := strings.TrimSuffix(declared, " TEXT")
	return strings.ToLower(t)
}
