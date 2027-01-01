package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/query"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// openForReading opens the archive read-only. A missing archive is reported
// once, as Python does for an empty one, and yields a nil store.
func openForReading(e *env, db string) (*store.Store, error) {
	dbPath, err := store.ResolvePath(db)
	if err != nil {
		return nil, err
	}
	s, err := store.OpenReadOnly(e.ctx, dbPath)
	if errors.Is(err, store.ErrNoArchive) {
		_, _ = fmt.Fprintf(e.stdout, "No archive at %s yet. Try `chatstrata ingest claude_code`.\n", dbPath)
		return nil, nil
	}
	return s, err
}

// openRestricted opens the archive for SQL or search terms from outside.
func openRestricted(e *env, db string) (*store.Store, error) {
	s, err := openForReading(e, db)
	if err == nil && s != nil {
		if err = s.Restrict(); err == nil {
			return s, nil
		}
		_ = s.Close()
	}
	if err != nil {
		path, _ := store.ResolvePath(db)
		return nil, query.ArchiveError(path, err)
	}
	return nil, nil
}

// limitFlags adds the response limits the MCP query tool takes.
func limitFlags(fs *flag.FlagSet) *query.Options {
	o := query.Defaults()
	fs.IntVar(&o.Rows, "max-rows", o.Rows, fmt.Sprintf("Most rows to return (up to %d).", query.MaxRows))
	fs.IntVar(&o.CellChars, "max-cell-chars", o.CellChars, "Characters of a text cell to show; 0 for all of it.")
	fs.IntVar(&o.Bytes, "max-bytes", o.Bytes, fmt.Sprintf("Response size limit (up to %d).", query.MaxBytes))
	return &o
}

func runQuery(e *env, args []string) error {
	fs := newFlagSet(e, "query", `query SQL [--db PATH] [--json] [--max-rows N] [--max-cell-chars N] [--max-bytes N]`)
	db := fs.String("db", "", "Override the database path.")
	asJSON := fs.Bool("json", false, "Output rows as a JSON array; notes and truncation go to stderr.")
	limits := limitFlags(fs)
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usageError{"expected exactly one SQL argument"}
	}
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
	res, err := query.Run(ctx, s, positional[0], *limits)
	if err != nil {
		return err
	}
	var remarks []string
	for _, note := range res.Notes {
		remarks = append(remarks, "Note: "+note)
	}
	for _, cut := range []string{res.TruncatedRows, res.TruncatedCell} {
		if cut != "" {
			remarks = append(remarks, "Truncated: "+cut)
		}
	}
	values := res.Values()
	if *asJSON {
		if err := writeJSONRows(e.stdout, res.Columns, values); err != nil {
			return err
		}
		for _, r := range remarks {
			_, _ = fmt.Fprintln(e.stderr, r)
		}
		return nil
	}
	writeTabbed(e.stdout, res.Columns, values)
	if len(remarks) > 0 {
		_, _ = fmt.Fprintln(e.stdout, "\n"+strings.Join(remarks, "\n"))
	}
	return nil
}

// writeTabbed prints the header and rows separated by tabs.
func writeTabbed(w io.Writer, cols []string, values [][]any) {
	if len(cols) == 0 {
		return
	}
	dashes := make([]string, len(cols))
	for i, c := range cols {
		dashes[i] = strings.Repeat("-", max(3, len([]rune(c))))
	}
	_, _ = fmt.Fprintln(w, strings.Join(cols, "\t"))
	_, _ = fmt.Fprintln(w, strings.Join(dashes, "\t"))
	for _, row := range values {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = formatValue(v)
		}
		_, _ = fmt.Fprintln(w, strings.Join(cells, "\t"))
	}
}
