package cli

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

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

// Validation is a statement/metadata allowlist, backed by a read-only
// connection with an authorizer (store.Restrict). Mask strings and comments first so SQL
// punctuation inside a search term is not mistaken for another statement.
var dollarQuote = regexp.MustCompile(`^\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$`)

func validateReadOnly(query string) error {
	clean, err := statementText(query)
	if err != nil {
		return err
	}
	if clean == "" {
		return errors.New("empty query")
	}
	keyword := func(s string) string {
		i := 0
		for i < len(s) && (s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] == '_') {
			i++
		}
		return strings.ToUpper(s[:i])
	}
	first := keyword(clean)
	switch first {
	case "SELECT", "WITH", "DESCRIBE", "SHOW":
		return nil
	case "PRAGMA":
		switch keyword(strings.TrimSpace(clean[len(first):])) {
		case "TABLE_INFO", "SHOW_TABLES", "DATABASE_LIST", "VERSION", "FUNCTIONS", "COLLATIONS", "STORAGE_INFO":
			return nil
		}
		return errors.New("only read-only metadata PRAGMAs are permitted (table_info, show_tables, database_list, version, functions, collations, storage_info)")
	default:
		return fmt.Errorf("%s queries are not allowed; only SELECT/WITH/DESCRIBE/SHOW/PRAGMA are permitted", first)
	}
}

func statementText(query string) (string, error) {
	var clean strings.Builder
	ended := false
	for i := 0; i < len(query); {
		switch {
		case strings.HasPrefix(query[i:], "--"):
			end := strings.IndexByte(query[i:], '\n')
			if end < 0 {
				i = len(query)
			} else {
				i += end + 1
			}
			clean.WriteByte(' ')
		case strings.HasPrefix(query[i:], "/*"):
			i += 2
			depth := 1
			for i < len(query) && depth > 0 {
				switch {
				case strings.HasPrefix(query[i:], "/*"):
					depth++
					i += 2
				case strings.HasPrefix(query[i:], "*/"):
					depth--
					i += 2
				default:
					i++
				}
			}
			if depth != 0 {
				return "", errors.New("unterminated SQL comment")
			}
			clean.WriteByte(' ')
		case query[i] == ' ' || query[i] == '\t' || query[i] == '\n' || query[i] == '\r':
			clean.WriteByte(' ')
			i++
		case ended:
			return "", errors.New("multi-statement queries are not allowed")
		case query[i] == ';':
			ended = true
			i++
		case query[i] == '\'' || query[i] == '"':
			quote := query[i]
			i++
			closed := false
			for i < len(query) {
				if query[i] != quote {
					i++
				} else if i+1 < len(query) && query[i+1] == quote {
					i += 2
				} else {
					i++
					closed = true
					break
				}
			}
			if !closed {
				return "", errors.New("unterminated SQL string or identifier")
			}
			clean.WriteString(" ? ")
		default:
			if tag := dollarQuote.FindString(query[i:]); tag != "" {
				end := strings.Index(query[i+len(tag):], tag)
				if end < 0 {
					return "", errors.New("unterminated SQL string")
				}
				i += len(tag)*2 + end
				clean.WriteString(" ? ")
			} else {
				clean.WriteByte(query[i])
				i++
			}
		}
	}
	return strings.TrimSpace(clean.String()), nil
}

const (
	queryTimeout   = 30 * time.Second
	maxRows        = 500
	maxResultBytes = 512_000
)

func runQuery(e *env, args []string) error {
	fs := newFlagSet(e, "query", `query SQL [--db PATH] [--json]`)
	db := fs.String("db", "", "Override the database path.")
	asJSON := fs.Bool("json", false, "Output rows as JSON.")
	positional, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usageError{"expected exactly one SQL argument"}
	}
	if err := validateReadOnly(positional[0]); err != nil {
		return usageError{err.Error()}
	}
	s, err := openForReading(e, *db)
	if s == nil || err != nil {
		return err
	}
	defer func() { _ = s.Close() }()

	cols, values, truncated, err := selectRows(e.ctx, s, positional[0])
	if err != nil {
		return err
	}

	if *asJSON {
		return writeJSONRows(e.stdout, cols, values)
	}
	if len(cols) > 0 {
		_, _ = fmt.Fprintln(e.stdout, strings.Join(cols, "\t"))
		dashes := make([]string, len(cols))
		for i, c := range cols {
			dashes[i] = strings.Repeat("-", max(3, len([]rune(c))))
		}
		_, _ = fmt.Fprintln(e.stdout, strings.Join(dashes, "\t"))
	}
	for _, row := range values {
		cells := make([]string, len(row))
		for i, v := range row {
			cells[i] = formatValue(v)
		}
		_, _ = fmt.Fprintln(e.stdout, strings.Join(cells, "\t"))
	}
	if truncated {
		_, _ = fmt.Fprintln(e.stdout, "\nResults truncated. Refine the query or add LIMIT.")
	}
	return nil
}

// selectRows runs SQL from outside against a read-only store, within the time
// and memory limits.
func selectRows(ctx context.Context, s *store.Store, query string) (cols []string, values [][]any, truncated bool, err error) {
	if err := s.Restrict(); err != nil {
		return nil, nil, false, err
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	// SQLite panics when a connection reaches its memory cap. The query runs
	// inside Raw, which discards the connection when that happens; a panic
	// through database/sql's own methods would leave it locked forever.
	defer func() {
		if r := recover(); r != nil {
			cols, values, truncated = nil, nil, false
			err = fmt.Errorf("the query needed more memory than a reader may use (%v); add a LIMIT, select fewer or shorter columns (substr), or narrow the WHERE clause", r)
		}
	}()
	err = s.Conn().Raw(func(dc any) error {
		cols, values, truncated, err = queryDriver(ctx, dc.(driver.ConnPrepareContext), query)
		return err
	})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("query exceeded %s timeout; narrow the WHERE clause or add a LIMIT", queryTimeout)
		}
		return nil, nil, false, err
	}
	return cols, values, truncated, nil
}

func queryDriver(ctx context.Context, conn driver.ConnPrepareContext, query string) ([]string, [][]any, bool, error) {
	stmt, err := conn.PrepareContext(ctx, query)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = stmt.Close() }()
	q, ok := stmt.(driver.StmtQueryContext)
	if !ok {
		return nil, nil, false, errors.New("the SQLite driver can't run queries with a deadline")
	}
	rows, err := q.QueryContext(ctx, nil)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = rows.Close() }()
	return collect(&driverRows{rows: rows, values: make([]driver.Value, len(rows.Columns()))})
}

// driverRows reads driver rows the way collect reads rows.
type driverRows struct {
	rows   driver.Rows
	values []driver.Value
	err    error
}

func (r *driverRows) Columns() ([]string, error) { return r.rows.Columns(), nil }

func (r *driverRows) Next() bool {
	err := r.rows.Next(r.values)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return err == nil
}

// Scan copies the current row into dest, which are all *any.
func (r *driverRows) Scan(dest ...any) error {
	for i, v := range r.values {
		if b, ok := v.([]byte); ok {
			v = bytes.Clone(b) // the driver's buffer is reused
		}
		p, ok := dest[i].(*any)
		if !ok {
			return fmt.Errorf("scan column %d into %T", i, dest[i])
		}
		*p = v
	}
	return nil
}

func (r *driverRows) Err() error { return r.err }

// collect reads up to maxRows rows and trims the result to maxResultBytes,
// the same limits the MCP server applies.
func collect(rows interface {
	Columns() ([]string, error)
	Next() bool
	Scan(...any) error
	Err() error
}) ([]string, [][]any, bool, error) {
	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, false, err
	}
	// Reserve space for the MCP envelope and column names. Count escaped,
	// indented JSON bytes while reading; a huge single row must not bypass
	// the cap, and collecting must stop before retaining hundreds of them.
	header, err := marshalReadable(cols)
	if err != nil {
		return nil, nil, false, err
	}
	size := len(header)*2 + 2048
	if size > maxResultBytes {
		return nil, nil, false, errors.New("query column names exceed the result limit; use shorter aliases")
	}
	var values [][]any
	truncated := false
	for rows.Next() {
		if len(values) == maxRows {
			truncated = true
			break
		}
		row := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range row {
			ptrs[i] = &row[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, false, err
		}
		obj, err := orderedRow(cols, row)
		if err != nil {
			return nil, nil, false, err
		}
		encoded, err := marshalReadable(obj)
		if err != nil {
			return nil, nil, false, err
		}
		rowSize := len(encoded) + 4*(bytes.Count(encoded, []byte("\n"))+1) + 2
		if size+rowSize > maxResultBytes {
			truncated = true
			break
		}
		size += rowSize
		values = append(values, row)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, false, err
	}
	return cols, values, truncated, nil
}

func writeJSONRows(w io.Writer, cols []string, values [][]any) error {
	// Build each object by hand to keep the query's column order.
	var b strings.Builder
	b.WriteString("[")
	for i, row := range values {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString("\n  {")
		for j, col := range cols {
			if j > 0 {
				b.WriteString(",")
			}
			key, _ := marshalCompact(col)
			val, err := marshalCompact(jsonValue(row[j]))
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(&b, "\n    %s: %s", key, val)
		}
		b.WriteString("\n  }")
	}
	if len(values) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("]\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// jsonValue turns values JSON would encode badly into strings.
func jsonValue(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

// formatValue renders a cell the way Python's str() does.
func formatValue(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case float64:
		return pyFloat(x)
	case bool:
		if x {
			return "True"
		}
		return "False"
	case []byte:
		return string(x)
	}
	return fmt.Sprint(v)
}

// pyFloat formats like repr(float).
func pyFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	if abs := math.Abs(f); abs != 0 && (abs < 1e-4 || abs >= 1e16) {
		return strconv.FormatFloat(f, 'e', -1, 64)
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}
