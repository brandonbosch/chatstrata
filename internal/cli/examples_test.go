package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/analysis"
	"github.com/brandonbosch/chatstrata/v2/internal/catalog"
	"github.com/brandonbosch/chatstrata/v2/internal/query"
)

// Every query agents are shown must run as written.
func TestShownQueriesRun(t *testing.T) {
	db := synthetic(t, map[string][]string{"alpha": {"grandma", "$ ls"}})
	s, err := query.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	file, err := analysis.Queries.ReadFile("queries/example_queries.sql")
	if err != nil {
		t.Fatal(err)
	}
	schema, err := catalog.Describe(context.Background(), s, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	var shown []string
	for _, q := range strings.SplitAfter(string(file), ";\n") {
		if strings.Contains(q, "SELECT") {
			shown = append(shown, q)
		}
	}
	// In get_schema, SQL is indented and a comment starts each example.
	var example []string
	flush := func() {
		if len(example) > 0 {
			shown = append(shown, strings.ReplaceAll(strings.Join(example, "\n"), "'<id>'", "'x'"))
		}
		example = nil
	}
	for _, line := range strings.Split(schema, "\n") {
		code, indented := strings.CutPrefix(line, "    ")
		if !indented || strings.HasPrefix(code, "--") || strings.HasPrefix(code, "SELECT") {
			flush()
		}
		if indented && !strings.HasPrefix(code, "--") && !strings.HasPrefix(code, "coalesce") {
			example = append(example, code)
		}
	}
	flush()
	if len(shown) < 10 {
		t.Fatalf("found %d queries", len(shown))
	}
	for _, q := range shown {
		if _, err := query.Run(context.Background(), s, q, query.Defaults()); err != nil {
			t.Errorf("%s\n%v", q, err)
		}
	}
}
