package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hits struct {
	Results []struct {
		Score          *float64 `json:"score"`
		ConversationID string   `json:"conversation_id"`
		BlockID        string   `json:"block_id"`
		SequenceIndex  int      `json:"sequence_index"`
		Project        string   `json:"project"`
		Type           string   `json:"type"`
		Snippet        string   `json:"snippet"`
	} `json:"results"`
	Notes      []string `json:"notes"`
	Truncated  string   `json:"truncated"`
	ReadAround string   `json:"read_around"`
	Error      string   `json:"error"`
	Hint       string   `json:"hint"`
}

func TestSearch(t *testing.T) {
	alpha := []string{
		"the disk filled up while running the migrations",
		"$ git push --force-with-lease origin main && echo done",
		strings.Repeat("padding ", 100) + "see main.go for v2.1 of E1234 in C++ and foo-bar, a:b",
	}
	for i := range 6 {
		alpha = append(alpha, fmt.Sprintf("zebra sighting number %d", i))
	}
	db := synthetic(t, map[string][]string{"alpha": alpha, "beta": {"a zebra ran past the disk"}})
	cs := connectMCP(t, db)
	ask := func(t *testing.T, args map[string]any) (hits, string) {
		t.Helper()
		out := callText(t, cs, "search", args)
		var r hits
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v: %.300s", err, out)
		}
		return r, out
	}
	q := func(s string) map[string]any { return map[string]any{"query": s} }
	notes := func(r hits) string { return strings.Join(r.Notes, " ") }

	t.Run("words, stems and snippet", func(t *testing.T) {
		r, out := ask(t, q("migration disk"))
		if len(r.Results) != 1 || r.Results[0].Score == nil || !strings.Contains(r.Results[0].Snippet, "«disk» filled up while running the «migrations»") {
			t.Fatalf("%s", out)
		}
		read := callText(t, cs, "query", map[string]any{"sql": r.ReadAround})
		if !strings.Contains(read, "disk filled") || strings.Contains(read, `"error"`) || !strings.Contains(read, `"chars":`) {
			t.Errorf("read_around: %s", read)
		}
	})
	t.Run("punctuation never fails", func(t *testing.T) {
		for _, s := range []string{"foo-bar", "v2.1", "main.go", "C++", "E1234", "a:b", `"main.go" E12*`, `un"balanced`, "NEAR( OR *", "->", `""x`, "^$"} {
			r, out := ask(t, q(s))
			if r.Error != "" {
				t.Errorf("%q: %s", s, out)
			}
		}
		r, out := ask(t, q("main.go E12*"))
		if len(r.Results) != 1 || !strings.Contains(r.Results[0].Snippet, "«main»") || len(r.Results[0].Snippet) > 320 {
			t.Errorf("%s", out)
		}
	})
	t.Run("falls back to any word, then substring", func(t *testing.T) {
		r, out := ask(t, q("migrations unicorn"))
		if len(r.Results) != 1 || !strings.Contains(notes(r), "any of them") {
			t.Errorf("%s", out)
		}
		r, out = ask(t, q("igration"))
		if len(r.Results) != 1 || r.Results[0].Score != nil || !strings.Contains(notes(r), "substring") {
			t.Errorf("%s", out)
		}
		r, out = ask(t, q("unicorn"))
		if len(r.Results) != 0 || !strings.Contains(notes(r), `in="all"`) {
			t.Errorf("%s", out)
		}
	})
	t.Run("tool calls", func(t *testing.T) {
		r, _ := ask(t, q("force-with-lease"))
		if len(r.Results) != 0 {
			t.Errorf("messages scope found a command")
		}
		for _, args := range []map[string]any{
			{"query": "force-with-lease", "in": "tools"},
			{"query": `"main && echo"`, "in": "all"},
		} {
			r, out := ask(t, args)
			if len(r.Results) != 1 || r.Results[0].Type != "tool_use" || !strings.Contains(r.Results[0].Snippet, "&&") {
				t.Errorf("%v: %s", args, out)
			}
		}
	})
	t.Run("folding, limits and filters", func(t *testing.T) {
		r, out := ask(t, q("zebra"))
		if len(r.Results) != 4 || !strings.Contains(notes(r), "3 more matching blocks were folded") || r.Truncated != "" {
			t.Errorf("%s", out)
		}
		r, _ = ask(t, map[string]any{"query": "zebra", "limit": 2})
		if len(r.Results) != 2 || !strings.Contains(r.Truncated, "raise limit") {
			t.Errorf("limit: %+v", r)
		}
		r, _ = ask(t, map[string]any{"query": "zebra", "limit": 101})
		if !strings.Contains(notes(r), "lowered to its maximum, 100") {
			t.Errorf("limit 101: %v", r.Notes)
		}
		one := map[string]any{"query": "zebra", "project": "ALPHA"}
		r, _ = ask(t, one)
		one["conversation_id"] = r.Results[0].ConversationID
		if r, out := ask(t, one); len(r.Results) != 6 {
			t.Errorf("one conversation: %s", out)
		}
		if r, out := ask(t, map[string]any{"query": "zebra", "since": "2026-03-01", "until": "2026-03-01"}); len(r.Results) != 0 {
			t.Errorf("empty range: %s", out)
		}
		if r, out := ask(t, map[string]any{"query": "zebra", "project": "gamma"}); !strings.Contains(notes(r), "projects include") {
			t.Errorf("unknown project: %s", out)
		}
	})
	t.Run("errors", func(t *testing.T) {
		for want, args := range map[string]map[string]any{
			"'claude_code'":   {"query": "x", "source": "claude"},
			"'user'":          {"query": "x", "role": "human"},
			"YYYY-MM-DD":      {"query": "x", "since": "last week"},
			"full id":         {"query": "x", "conversation_id": "abc"},
			"messages, tools": {"query": "x", "in": "code"},
			"pass words":      {"query": "  "},
			"search takes":    {"sql": "x"},
		} {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "search", Arguments: args})
			if err != nil {
				t.Fatal(err)
			}
			out := res.Content[0].(*mcp.TextContent).Text
			if !res.IsError || !strings.Contains(out, want) || !strings.Contains(out, `"hint"`) {
				t.Errorf("%v: %s", args, out)
			}
		}
	})
	t.Run("command line", func(t *testing.T) {
		out := run(t, "search", "disk migrations", "--db", db)
		if !strings.Contains(out, "«disk»") || !strings.Contains(out, "(1 results)") {
			t.Errorf("%s", out)
		}
		var r hits
		if err := json.Unmarshal([]byte(run(t, "search", "force-with-lease", "--in", "tools", "--json", "--db", db)), &r); err != nil || len(r.Results) != 1 {
			t.Errorf("--json: %v %+v", err, r)
		}
	})
}
