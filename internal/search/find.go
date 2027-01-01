package search

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// found is a matching block. score is nil for substring matches, which have
// no ranking.
type found struct {
	rowid        int64
	conversation string
	score        *float64
	payload      bool
}

// picker takes matches in order, at most perTalk from a conversation, until it
// holds one more than asked for (which shows that more exist).
type picker struct {
	want, per int
	hits      []found
	talks     map[string]int
	blocks    map[int64]bool
	folded    int
}

func newPicker(p Params) *picker {
	per := perTalk
	if p.ConversationID != "" {
		per = p.Limit + 1
	}
	return &picker{want: p.Limit + 1, per: per, talks: map[string]int{}, blocks: map[int64]bool{}}
}

// take reports whether more are wanted.
func (k *picker) take(h found) bool {
	if k.blocks[h.rowid] {
		return true
	}
	k.blocks[h.rowid] = true
	if k.talks[h.conversation] >= k.per {
		k.folded++
		return true
	}
	k.talks[h.conversation]++
	k.hits = append(k.hits, h)
	return len(k.hits) < k.want
}

const joins = `JOIN messages m ON m.id = cb.message_id JOIN conversations c ON c.id = m.conversation_id`

// scope restricts the block types searched in message text.
var scope = map[string]string{
	"messages": "cb.type NOT IN ('tool_use', 'tool_result')",
	"tools":    "cb.type IN ('tool_use', 'tool_result')",
	"all":      "1",
}

func collect(ctx context.Context, s *store.Store, p Params, sqlText string, args []any, payload, ranked bool) (*picker, error) {
	k := newPicker(p)
	err := s.Select(ctx, sqlText, args, nil, func(r store.Row) (bool, error) {
		h := found{rowid: r.Int(0), conversation: string(r.Text(1)), payload: payload}
		if ranked {
			score := -r.Float(2)
			h.score = &score
		}
		return k.take(h), nil
	})
	return k, err
}

// byWords ranks blocks whose text matches an FTS5 expression.
func byWords(ctx context.Context, s *store.Store, p Params, f filter, expr string) (*picker, error) {
	sqlText := `SELECT cb.block_rowid, c.id, bm25(search_index) FROM search_index
		CROSS JOIN content_blocks cb ON cb.block_rowid = search_index.rowid
		CROSS JOIN messages m ON m.id = cb.message_id CROSS JOIN conversations c ON c.id = m.conversation_id
		WHERE search_index MATCH ? AND ` + scope[p.In] + ` AND ` + f.sql + ` ORDER BY rank`
	return collect(ctx, s, p, sqlText, append([]any{expr}, f.args...), false, true)
}

// bySubstring finds blocks containing every needle in a column, newest first.
func bySubstring(ctx context.Context, s *store.Store, p Params, f filter, types, column string, needles [][]string) (*picker, error) {
	var conds []string
	var args []any
	for _, forms := range needles {
		var any []string
		for _, n := range forms {
			any = append(any, "instr(lower("+column+"), lower(?)) > 0")
			args = append(args, n)
		}
		conds = append(conds, "("+strings.Join(any, " OR ")+")")
	}
	// CROSS JOIN keeps messages outermost: its index yields newest first, so
	// the scan stops as soon as enough is found.
	sqlText := `SELECT cb.block_rowid, c.id FROM messages m INDEXED BY idx_messages_created
		CROSS JOIN content_blocks cb ON cb.message_id = m.id CROSS JOIN conversations c ON c.id = m.conversation_id
		WHERE ` + types + ` AND ` + strings.Join(conds, " AND ") + ` AND ` + f.sql + ` ORDER BY m.created_at DESC`
	return collect(ctx, s, p, sqlText, append(args, f.args...), column == "cb.payload", false)
}

// inPayload finds tool calls whose payload contains the query as written, then
// those that contain every term. Results are left to the text index, which has
// their output. payload is JSON, so each string is looked for as JSON would
// write it, also inside an argument string that is itself JSON.
func inPayload(ctx context.Context, s *store.Store, p Params, f filter, terms []term) (*picker, error) {
	var words [][]string
	var phrase []string
	for _, t := range terms {
		words = append(words, jsonForms(t.text))
		phrase = append(phrase, t.text)
	}
	const calls = "cb.type = 'tool_use'"
	whole, err := bySubstring(ctx, s, p, f, calls, "cb.payload", [][]string{jsonForms(strings.Join(phrase, " "))})
	if err != nil || len(terms) < 2 || len(whole.hits) >= whole.want {
		return whole, err
	}
	each, err := bySubstring(ctx, s, p, f, calls, "cb.payload", words)
	if err != nil {
		return nil, err
	}
	for _, h := range each.hits {
		if len(whole.hits) >= whole.want {
			break
		}
		whole.take(h)
	}
	return whole, nil
}

// jsonForms are the ways a string can appear in stored payload.
func jsonForms(s string) []string {
	html := encoded(s, true)
	return unique([]string{s, html, encoded(s, false), encoded(html, true), encoded(encoded(s, false), false)})
}

func encoded(s string, escapeHTML bool) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(escapeHTML)
	if enc.Encode(s) != nil {
		return s
	}
	return strings.TrimSuffix(strings.TrimPrefix(b.String(), `"`), "\"\n")
}

// merge alternates between ranked text matches and payload matches.
func merge(p Params, a, b *picker) *picker {
	k := newPicker(p)
	for i := 0; i < len(a.hits) || i < len(b.hits); i++ {
		for _, list := range [][]found{a.hits, b.hits} {
			if i < len(list) && len(k.hits) < k.want {
				k.take(list[i])
			}
		}
	}
	k.folded += a.folded + b.folded
	return k
}
