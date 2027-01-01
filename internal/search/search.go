package search

import (
	"context"
	"fmt"
	"math"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/query"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// Hit is one matching block.
type Hit struct {
	Score          *float64 `json:"score,omitempty"`
	ConversationID string   `json:"conversation_id"`
	MessageID      string   `json:"message_id"`
	BlockID        string   `json:"block_id"`
	SequenceIndex  int64    `json:"sequence_index"`
	Title          string   `json:"title"`
	Project        string   `json:"project"`
	Source         string   `json:"source"`
	Role           string   `json:"role"`
	Type           string   `json:"type"`
	ToolName       string   `json:"tool_name,omitempty"`
	CreatedAt      string   `json:"created_at"`
	Snippet        string   `json:"snippet"`
}

// Response is what a search returns.
type Response struct {
	Results    []Hit
	Notes      []string
	Truncated  string
	ReadAround string
}

// JSON renders the response with one hit per line.
func (r *Response) JSON() string {
	var b strings.Builder
	field := func(v any) {
		j, err := query.Marshal(v)
		if err != nil {
			j = []byte("null")
		}
		b.Write(j)
	}
	b.WriteString(`{"results":[`)
	for i, h := range r.Results {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
		field(h)
	}
	fmt.Fprintf(&b, "],\n\"result_count\":%d", len(r.Results))
	for _, f := range []struct {
		name  string
		value any
		empty bool
	}{{"notes", r.Notes, len(r.Notes) == 0}, {"truncated", r.Truncated, r.Truncated == ""}, {"read_around", r.ReadAround, r.ReadAround == ""}} {
		if !f.empty {
			b.WriteString(",\n\"" + f.name + "\":")
			field(f.value)
		}
	}
	b.WriteByte('}')
	return b.String()
}

// Run searches a restricted store. A returned error is always a *query.Error.
func Run(ctx context.Context, s *store.Store, p Params) (*Response, error) {
	if err := p.normalize(); err != nil {
		return nil, err
	}
	res, err := run(ctx, s, p)
	if err != nil {
		e := query.Failure(ctx, s, "", err)
		if ctx.Err() != nil {
			e.Hint = "narrow it with project, source, since, until or conversation_id"
		}
		return nil, e
	}
	return res, nil
}

func run(ctx context.Context, s *store.Store, p Params) (*Response, error) {
	f, err := p.where(ctx, s)
	if err != nil {
		return nil, err
	}
	res := &Response{Results: []Hit{}, Notes: f.notes}
	if p.lowered {
		res.Notes = append(res.Notes, fmt.Sprintf("limit was lowered to its maximum, %d", MaxLimit))
	}
	terms := parse(p.Query)
	k, stem, err := cascade(ctx, s, p, f, terms, res)
	if err != nil {
		return nil, err
	}
	more := len(k.hits) > p.Limit
	if more {
		k.hits = k.hits[:p.Limit]
		res.Truncated = fmt.Sprintf("More matches than the %d shown; raise limit (up to %d) or narrow with project, source, since, until.", p.Limit, MaxLimit)
		if p.Limit == MaxLimit {
			res.Truncated = "More matches than the 100 shown; narrow with project, source, since, until, or count them with the query tool."
		}
	}
	if k.folded > 0 {
		note := fmt.Sprintf("%d more matching blocks were folded (at most %d per conversation): pass conversation_id to see all of one conversation's.", k.folded, perTalk)
		if more {
			note = "At least " + note
		}
		res.Notes = append(res.Notes, note)
	}
	if err := fill(ctx, s, res, k.hits, terms, stem); err != nil {
		return nil, err
	}
	if len(res.Results) == 0 {
		advice := "nothing matched. Try fewer or different words"
		if p.In == "messages" {
			advice += `, or in="all" to include commands and tool output`
		}
		res.Notes = append(res.Notes, advice+".")
		return res, nil
	}
	h := res.Results[0]
	res.ReadAround = fmt.Sprintf("SELECT m.sequence_index, m.role, cb.type, cb.tool_name, substr(coalesce(cb.text, cb.payload), 1, 2000) AS text, length(coalesce(cb.text, cb.payload)) AS chars "+
		"FROM messages m JOIN content_blocks cb ON cb.message_id = m.id WHERE m.conversation_id = '%s' AND m.sequence_index BETWEEN %d AND %d "+
		"ORDER BY m.sequence_index, cb.block_index", strings.ReplaceAll(h.ConversationID, "'", "''"), max(0, h.SequenceIndex-5), h.SequenceIndex+5)
	return res, nil
}

// cascade tries all words, then any word, then a substring, and says which one
// answered. stem reports that the matches are words from the index.
func cascade(ctx context.Context, s *store.Store, p Params, f filter, terms []term, res *Response) (*picker, bool, error) {
	withPayload := func(text *picker, terms []term) (*picker, error) {
		if p.In == "messages" {
			return text, nil
		}
		calls, err := inPayload(ctx, s, p, f, terms)
		if err != nil {
			return nil, err
		}
		if p.In == "tools" {
			return merge(p, calls, text), nil
		}
		return merge(p, text, calls), nil
	}
	if all := match(terms, "AND"); all != "" {
		k, err := byWords(ctx, s, p, f, all)
		if err == nil {
			k, err = withPayload(k, terms)
		}
		if err != nil || len(k.hits) > 0 {
			if odd := ignored(terms); len(odd) > 0 {
				res.Notes = append(res.Notes, "the word index ignores punctuation such as + and #, so "+strings.Join(odd, ", ")+" also matches the bare word.")
			}
			return k, true, err
		}
		if strings.Contains(all, " AND ") {
			k, err := byWords(ctx, s, p, f, match(terms, "OR"))
			if err != nil || len(k.hits) > 0 {
				res.Notes = append(res.Notes, "no block has all the words; these match any of them.")
				return k, true, err
			}
		}
	}
	var needles [][]string
	for _, t := range terms {
		needles = append(needles, []string{t.text})
	}
	k, err := bySubstring(ctx, s, p, f, scope[p.In], "cb.text", needles)
	if err == nil {
		k, err = withPayload(k, terms)
	}
	if err == nil && len(k.hits) > 0 {
		res.Notes = append(res.Notes, "no word match; these contain the text as a substring, newest first.")
	}
	return k, false, err
}

const details = `SELECT cb.id, m.id, m.sequence_index, c.id, substr(c.title, 1, 120), c.project, c.source_id, m.role, cb.type,
	cb.tool_name, m.created_at, cb.text, cb.payload
	FROM content_blocks cb ` + joins + ` WHERE cb.block_rowid = ? AND c.id = ?`

// fill reads what each hit shows. A writer may have replaced a conversation
// since it matched and reused its row numbers, hence the second condition.
func fill(ctx context.Context, s *store.Store, res *Response, hits []found, terms []term, stem bool) error {
	for _, h := range hits {
		err := s.Select(ctx, details, []any{h.rowid, h.conversation}, nil, func(r store.Row) (bool, error) {
			str := func(i int) string { return string(r.Text(i)) }
			hit := Hit{
				BlockID: str(0), MessageID: str(1), SequenceIndex: r.Int(2), ConversationID: str(3), Title: str(4),
				Project: str(5), Source: str(6), Role: str(7), Type: str(8), ToolName: str(9), CreatedAt: str(10),
			}
			if h.score != nil {
				score := math.Round(*h.score*100) / 100
				hit.Score = &score
			}
			if h.payload || r.Kind(11) == store.Null {
				hit.Snippet = unescape.Replace(snippet(r.Text(12), payloadNeedles(terms), false))
			} else {
				hit.Snippet = snippet(r.Text(11), needles(terms, stem), stem)
			}
			res.Results = append(res.Results, hit)
			return false, nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}
