// Package search finds conversations by what was said or done in them.
package search

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/query"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// Limits on the number of hits.
const (
	DefaultLimit = 20
	MaxLimit     = 100
	perTalk      = 3
)

// Params is one search.
type Params struct {
	Query          string `json:"query"`
	Source         string `json:"source"`
	Project        string `json:"project"`
	Role           string `json:"role"`
	ConversationID string `json:"conversation_id"`
	Since          string `json:"since"`
	Until          string `json:"until"`
	In             string `json:"in"`
	Limit          int    `json:"limit"`

	lowered bool // Limit was above the maximum
}

// filter is the WHERE clause the parameters ask for.
type filter struct {
	sql   string
	args  []any
	notes []string
}

var timeLayouts = []string{"2006-01-02", time.RFC3339Nano, "2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999",
	"2006-01-02T15:04:05.999999999", "2006-01-02 15:04", "2006-01-02T15:04"}

func bound(name, value string) (string, error) {
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC().Format("2006-01-02 15:04:05.000000Z"), nil
		}
	}
	return "", &query.Error{Msg: fmt.Sprintf("%s %q is not a date", name, value),
		Hint: "use YYYY-MM-DD or 'YYYY-MM-DD HH:MM:SS' (UTC unless it has an offset)"}
}

func (p *Params) normalize() error {
	if strings.TrimSpace(p.Query) == "" || len(parse(p.Query)) == 0 {
		return &query.Error{Msg: "query is empty", Hint: `pass words to look for, e.g. {"query": "disk full postgres"}; to list conversations use the query tool`}
	}
	switch {
	case p.Limit == 0:
		p.Limit = DefaultLimit
	case p.Limit < 0:
		return &query.Error{Msg: "limit can't be negative", Hint: "omit it for 20 hits"}
	case p.Limit > MaxLimit:
		p.Limit, p.lowered = MaxLimit, true
	}
	switch p.In {
	case "":
		p.In = "messages"
	case "messages", "tools", "all":
	default:
		return &query.Error{Msg: fmt.Sprintf("in=%q is not a scope", p.In), Hint: "use messages, tools or all"}
	}
	return nil
}

// where checks the filter values against the archive, so that a mistyped one
// is an error rather than an empty result.
func (p Params) where(ctx context.Context, s *store.Store) (filter, error) {
	var f filter
	var conditions []string
	add := func(cond string, arg any) { conditions = append(conditions, cond); f.args = append(f.args, arg) }
	for _, e := range []struct{ name, value, table, column, cond string }{
		{"source", p.Source, "conversations", "source_id", "c.source_id = ?"},
		{"role", p.Role, "messages", "role", "m.role = ?"},
		{"conversation_id", p.ConversationID, "conversations", "id", "c.id = ?"},
	} {
		if e.value == "" {
			continue
		}
		found, err := query.Strings(ctx, s, fmt.Sprintf("SELECT 1 FROM %s WHERE %s = ? LIMIT 1", e.table, e.column), e.value)
		if err != nil {
			return f, err
		}
		if len(found) == 0 {
			hint := "take the full id from a search hit or from conversations.id"
			if e.name != "conversation_id" {
				hint = "values are " + query.Quoted(query.Suggest(ctx, s, e.table, e.column, e.value))
			}
			return f, &query.Error{Msg: fmt.Sprintf("no %s %q in the archive", e.name, e.value), Hint: hint}
		}
		add(e.cond, e.value)
	}
	if p.Project != "" {
		add("instr(lower(c.project), lower(?)) > 0", p.Project)
		found, err := query.Strings(ctx, s, "SELECT 1 FROM conversations WHERE instr(lower(project), lower(?)) > 0 LIMIT 1", p.Project)
		if err != nil {
			return f, err
		}
		if len(found) == 0 {
			projects := query.Suggest(ctx, s, "conversations", "project", p.Project)
			f.notes = append(f.notes, fmt.Sprintf("no project contains %q; projects include %s", p.Project, query.Quoted(projects[:min(len(projects), 6)])))
		}
	}
	for _, b := range []struct{ name, value, cond string }{{"since", p.Since, "m.created_at >= ?"}, {"until", p.Until, "m.created_at < ?"}} {
		if b.value == "" {
			continue
		}
		t, err := bound(b.name, b.value)
		if err != nil {
			return f, err
		}
		add(b.cond, t)
	}
	f.sql = strings.Join(append(slices.Clip(conditions), "1"), " AND ")
	return f, nil
}
