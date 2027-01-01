package query

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/sqldialect"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// Response limits: the defaults, and the most a caller may ask for.
const (
	DefaultRows  = 500
	MaxRows      = 5000
	DefaultCell  = 4000
	DefaultBytes = 100_000
	MaxBytes     = 500_000
	// envelope is room kept for columns' notes and truncation messages.
	envelope = 1500
)

// Options are the limits of one request. Zero Rows or Bytes take the default;
// a zero CellChars means whole cells.
type Options struct {
	Rows, CellChars, Bytes int
}

// Defaults are the limits used when the caller gives none.
func Defaults() Options {
	return Options{Rows: DefaultRows, CellChars: DefaultCell, Bytes: DefaultBytes}
}

func (o Options) normalize() (Options, []string, error) {
	var notes []string
	if o.Rows < 0 || o.CellChars < 0 || o.Bytes < 0 {
		return o, nil, &Error{"max_rows, max_cell_chars and max_bytes can't be negative", "omit them for the defaults"}
	}
	limit := func(v *int, def, most int, name string) {
		switch {
		case *v == 0:
			*v = def
		case *v > most:
			*v = most
			notes = append(notes, fmt.Sprintf("%s was lowered to its maximum, %d", name, most))
		}
	}
	limit(&o.Rows, DefaultRows, MaxRows, "max_rows")
	limit(&o.Bytes, DefaultBytes, MaxBytes, "max_bytes")
	o.Bytes = max(o.Bytes, 2*envelope)
	return o, notes, nil
}

// Result is what a query returned, and what it left out.
type Result struct {
	Columns       []string
	Notes         []string
	TruncatedRows string
	TruncatedCell string
	rows          [][]cell
	encoded       [][]byte
}

// Values returns the rows as they are shown.
func (r *Result) Values() [][]any {
	out := make([][]any, len(r.rows))
	for i, row := range r.rows {
		out[i] = make([]any, len(row))
		for j, c := range row {
			out[i][j] = c.shown()
		}
	}
	return out
}

// JSON renders the response: one row object per line, columns in query order.
func (r *Result) JSON() string {
	var b strings.Builder
	field := func(v any) {
		j, err := Marshal(v)
		if err != nil {
			j = []byte("null")
		}
		b.Write(j)
	}
	b.WriteString(`{"columns":`)
	field(r.Columns)
	b.WriteString(",\n\"rows\":[")
	for i, row := range r.encoded {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
		b.Write(row)
	}
	fmt.Fprintf(&b, "],\n\"row_count\":%d", len(r.encoded))
	if len(r.Notes) > 0 {
		b.WriteString(",\n\"notes\":")
		field(r.Notes)
	}
	if r.TruncatedRows != "" || r.TruncatedCell != "" {
		b.WriteString(",\n\"truncated\":")
		field(struct {
			Rows  string `json:"rows,omitempty"`
			Cells string `json:"cells,omitempty"`
		}{r.TruncatedRows, r.TruncatedCell})
	}
	b.WriteByte('}')
	return b.String()
}

// Run translates and executes one read-only statement on a restricted store.
// A returned error is always an *Error.
func Run(ctx context.Context, s *store.Store, sqlText string, o Options) (*Result, error) {
	o, notes, err := o.normalize()
	if err != nil {
		return nil, err
	}
	tr, err := sqldialect.Translate(sqlText)
	if err != nil {
		return nil, Failure(ctx, s, sqlText, err)
	}
	c := &collector{opts: o, result: &Result{Columns: []string{}, Notes: append(notes, tr.Notes...)}, sql: sqlText}
	if err := s.Select(ctx, tr.SQL, nil, c.header, c.row); err != nil {
		return nil, Failure(ctx, s, sqlText, err)
	}
	c.finish()
	r := c.result
	if tr.UsesDateLiteral {
		if note := zoneNote(time.Now()); note != "" {
			r.Notes = append(r.Notes, note)
		}
	}
	if note := escapeNote(sqlText); note != "" {
		r.Notes = append(r.Notes, note)
	}
	if c.looksEmpty() {
		r.Notes = append(r.Notes, emptyReasons(ctx, s, sqlText)...)
	}
	return r, nil
}

func zoneNote(now time.Time) string {
	_, offset := now.Zone()
	if offset == 0 {
		return ""
	}
	return fmt.Sprintf("dates without a zone are UTC, and this machine is UTC%s: for local days use datetime(created_at, 'localtime')", now.Format("-07:00"))
}

var payloadMatch = regexp.MustCompile(`(?i)\b(?:payload|input)\s*(?:not\s+)?(?:i?like|glob)\s*'(?:[^']|'')*[<>&]|instr\(\s*(?:\w+\.)?(?:payload|input)\s*,\s*'(?:[^']|'')*[<>&]`)

// escapeNote warns about searching payload for characters its JSON escapes.
func escapeNote(sqlText string) string {
	if !payloadMatch.MatchString(sqlText) {
		return ""
	}
	return `payload is JSON text in which < > & are stored as \u003c \u003e \u0026, so this pattern misses rows: match the extracted value instead, e.g. payload->'input'->>'command'`
}

// collector reads rows until a limit is reached.
type collector struct {
	opts      Options
	result    *Result
	sql       string
	size      int
	nonFinite bool
	rowCap    int // the cell limit forced on an oversized first row
	byteStop  bool
	countStop bool
}

func (c *collector) header(names []string) error {
	seen := map[string]bool{}
	for _, n := range names {
		seen[n] = true
	}
	used := map[string]bool{}
	var renamed []string
	for _, name := range names {
		unique := name
		for i := 2; used[unique]; i++ {
			unique = name + "_" + strconv.Itoa(i)
			if seen[unique] {
				unique = name
			}
		}
		if unique != name {
			renamed = append(renamed, unique)
		}
		used[unique] = true
		c.result.Columns = append(c.result.Columns, unique)
	}
	if len(renamed) > 0 {
		c.result.Notes = append(c.result.Notes, "repeated column names were renamed: "+strings.Join(renamed, ", ")+" (use AS to name them)")
	}
	head, err := Marshal(c.result.Columns)
	if err != nil {
		return err
	}
	c.size = len(head) + envelope
	if c.size > c.opts.Bytes {
		return &Error{"the column names alone exceed max_bytes", "select fewer columns or alias them with shorter names"}
	}
	return nil
}

func (c *collector) encode(row []cell) ([]byte, error) {
	var b strings.Builder
	b.WriteByte('{')
	for i, v := range row {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := Marshal(c.result.Columns[i])
		if err != nil {
			return nil, err
		}
		j, err := Marshal(v.shown())
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(j)
	}
	b.WriteByte('}')
	return []byte(b.String()), nil
}

func (c *collector) row(r store.Row) (bool, error) {
	if len(c.result.rows) == c.opts.Rows {
		c.countStop = true
		return false, nil
	}
	// No cell longer than the whole response can be shown.
	limit := c.opts.Bytes
	if c.opts.CellChars > 0 {
		limit = min(limit, c.opts.CellChars)
	}
	row := make([]cell, len(c.result.Columns))
	for i := range row {
		v, nonFinite := readCell(r, i, limit)
		row[i], c.nonFinite = v, c.nonFinite || nonFinite
	}
	encoded, err := c.encode(row)
	if err != nil {
		return false, err
	}
	// The first row is always returned, cut as far as it takes to fit.
	for len(c.result.rows) == 0 && c.size+len(encoded)+2 > c.opts.Bytes {
		if limit == 0 {
			return false, &Error{"one row of these columns exceeds max_bytes", "select fewer columns or raise max_bytes"}
		}
		limit /= 2
		c.rowCap = limit
		for i := range row {
			row[i].shorten(limit)
		}
		if encoded, err = c.encode(row); err != nil {
			return false, err
		}
	}
	if c.size+len(encoded)+2 > c.opts.Bytes {
		c.byteStop = true
		return false, nil
	}
	c.size += len(encoded) + 2
	c.result.rows = append(c.result.rows, row)
	c.result.encoded = append(c.result.encoded, encoded)
	return true, nil
}

var hasOffset = regexp.MustCompile(`(?i)\boffset\b`)
var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*$`)

// finish describes what was cut.
func (c *collector) finish() {
	r, n := c.result, len(c.result.rows)
	next := fmt.Sprintf("OFFSET %d", n)
	if hasOffset.MatchString(c.sql) {
		next = fmt.Sprintf("your OFFSET plus %d", n)
	}
	switch {
	case c.countStop:
		r.TruncatedRows = fmt.Sprintf("Stopped at %d rows; more exist. Aggregate, filter, or page with ORDER BY ... LIMIT %d %s.", n, n, next)
		if c.opts.Rows < MaxRows {
			r.TruncatedRows += fmt.Sprintf(" max_rows goes up to %d.", MaxRows)
		}
	case c.byteStop:
		r.TruncatedRows = fmt.Sprintf("Stopped after %d rows at the %d KB response limit; more exist. Select fewer or shorter columns, or continue with %s", n, c.opts.Bytes/1000, next)
		if c.opts.Bytes < MaxBytes {
			r.TruncatedRows += fmt.Sprintf(", or raise max_bytes (up to %d)", MaxBytes)
		}
		r.TruncatedRows += "."
	}
	if c.nonFinite {
		r.Notes = append(r.Notes, "infinite or NaN numbers are shown as null")
	}
	c.describeCells()
}

func (c *collector) describeCells() {
	var columns []string
	count, kept, nul := 0, 0, false
	for _, row := range c.result.rows {
		for i, v := range row {
			if !v.cut() {
				continue
			}
			count++
			nul = nul || v.nul
			kept = max(kept, v.kept)
			if name := c.result.Columns[i]; !slices.Contains(columns, name) {
				columns = append(columns, name)
			}
		}
	}
	if count == 0 {
		return
	}
	expr := columns[0]
	if !plainName.MatchString(expr) && !strings.Contains(expr, "(") {
		expr = `"` + expr + `"`
	}
	noun := "cells"
	if count == 1 {
		noun = "cell"
	}
	msg := fmt.Sprintf("%d %s cut to %d chars in column %s; each ends …[+N chars].", count, noun, kept, strings.Join(columns, ", "))
	if c.rowCap > 0 && c.rowCap == kept {
		msg = fmt.Sprintf("The first row alone exceeded max_bytes, so its cells were cut to %d chars (column %s).", kept, strings.Join(columns, ", "))
	}
	msg += fmt.Sprintf(" Read on with substr(%s, %d, %d), or set max_cell_chars (0 = whole cell).", expr, kept+1, max(kept, 1))
	if nul {
		msg += " Some cut text contains NUL characters, where substr() and length() stop: use max_cell_chars=0 for it."
	}
	c.result.TruncatedCell = msg
}

// looksEmpty reports no rows, or one row of zeros and NULLs as count() gives.
func (c *collector) looksEmpty() bool {
	rows := c.result.rows
	if len(rows) != 1 {
		return len(rows) == 0
	}
	for _, v := range rows[0] {
		if v.value != nil && v.value != int64(0) {
			return false
		}
	}
	return true
}
