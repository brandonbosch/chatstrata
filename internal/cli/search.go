package cli

import (
	"fmt"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/query"
	"github.com/brandonbosch/chatstrata/v2/internal/search"
)

func runSearch(e *env, args []string) error {
	fs := newFlagSet(e, "search", `search QUERY [--db PATH] [--source NAME] [--project TEXT] [--role ROLE] [--conversation-id ID] [--since DATE] [--until DATE] [--in messages|tools|all] [--limit N] [--json]`)
	db := fs.String("db", "", "Override the database path.")
	var p search.Params
	fs.StringVar(&p.Source, "source", "", "Filter to a specific source (e.g. claude_code).")
	fs.StringVar(&p.Project, "project", "", "Filter to projects containing this text.")
	fs.StringVar(&p.Role, "role", "", "Filter to a role: user, assistant, tool or system.")
	fs.StringVar(&p.ConversationID, "conversation-id", "", "Search one conversation.")
	fs.StringVar(&p.Since, "since", "", "Only messages from this UTC date or time on.")
	fs.StringVar(&p.Until, "until", "", "Only messages before this UTC date or time.")
	fs.StringVar(&p.In, "in", "messages", "Where to look: messages, tools or all.")
	fs.IntVar(&p.Limit, "limit", search.DefaultLimit, fmt.Sprintf("Maximum number of results (up to %d).", search.MaxLimit))
	asJSON := fs.Bool("json", false, "Output results as JSON.")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usageError{"expected exactly one QUERY"}
	}
	p.Query = positional[0]

	s, err := openRestricted(e, *db)
	if s == nil || err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	ctx, done, err := query.Begin(e.ctx)
	if err != nil {
		return err
	}
	defer done()
	res, err := search.Run(ctx, s, p)
	if err != nil {
		return err
	}
	if *asJSON {
		_, _ = fmt.Fprintln(e.stdout, res.JSON())
		return nil
	}
	writeHits(e, res)
	return nil
}

func writeHits(e *env, res *search.Response) {
	if len(res.Results) == 0 {
		_, _ = fmt.Fprintln(e.stdout, "No results.")
	} else {
		_, _ = fmt.Fprintf(e.stdout, "  (%d results)\n", len(res.Results))
	}
	for _, note := range res.Notes {
		_, _ = fmt.Fprintf(e.stdout, "Note: %s\n", note)
	}
	for _, r := range res.Results {
		title := r.Title
		if title == "" {
			title = "(untitled)"
		}
		ts := "?"
		if len(r.CreatedAt) >= 19 {
			ts = r.CreatedAt[:19] + "Z"
		}
		score := ""
		if r.Score != nil {
			score = fmt.Sprintf("  (score: %.2f)", *r.Score)
		}
		_, _ = fmt.Fprintf(e.stdout, "\n  [%s] %s\n", r.Source, strings.ReplaceAll(title, "\n", " "))
		_, _ = fmt.Fprintf(e.stdout, "  %s @ %s%s  conversation %s #%d\n", r.Role, ts, score, r.ConversationID, r.SequenceIndex)
		_, _ = fmt.Fprintf(e.stdout, "  %s\n", r.Snippet)
	}
	if res.Truncated != "" {
		_, _ = fmt.Fprintf(e.stdout, "\nTruncated: %s\n", res.Truncated)
	}
}
