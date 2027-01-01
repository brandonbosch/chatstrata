// Package query runs SQL from an agent against the archive: translate, run
// inside the read boundary and its limits, and render a response that says
// what it left out.
package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/catalog"
	"github.com/brandonbosch/chatstrata/v2/internal/sqldialect"
	"github.com/brandonbosch/chatstrata/v2/internal/store"
)

// Error is a failed request: what went wrong and what to do about it.
type Error struct {
	Msg  string `json:"error"`
	Hint string `json:"hint,omitempty"`
}

func (e *Error) Error() string {
	if e.Hint == "" {
		return e.Msg
	}
	return e.Msg + "\nHint: " + e.Hint
}

// JSON is the error as a tool response.
func (e *Error) JSON() string {
	b, err := Marshal(Error{Msg: clip(e.Msg, 2000), Hint: clip(e.Hint, 2000)})
	if err != nil {
		return `{"error":"unreportable error"}`
	}
	return string(b)
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "… (error shortened)"
	}
	return s
}

// Open opens the archive for one request. Reads never wait for writers.
func Open(ctx context.Context, path string) (*store.Store, error) {
	s, err := store.OpenReadOnly(ctx, path)
	if err == nil {
		if err = s.Restrict(); err != nil {
			_ = s.Close()
		}
	}
	if err != nil {
		return nil, ArchiveError(path, err)
	}
	return s, nil
}

// ArchiveError explains why the archive at path can't be read.
func ArchiveError(path string, err error) *Error {
	switch {
	case errors.Is(err, store.ErrNoArchive):
		return &Error{"no chatstrata archive at " + path,
			"nothing has been collected on this machine: run `chatstrata ingest <source>` (`chatstrata sources` lists them), or point --db at the archive"}
	case errors.Is(err, store.ErrNotBuilt) && strings.Contains(err.Error(), "building it now"):
		return &Error{err.Error(), "the archive is being built from its log; retry this call in a few minutes"}
	case errors.Is(err, store.ErrNotBuilt):
		return &Error{"the archive database has not been built from the log yet",
			"run `chatstrata rebuild` once, then retry"}
	case errors.Is(err, store.ErrNewerSchema):
		return &Error{err.Error(), "upgrade chatstrata on this machine, then restart the server"}
	}
	return &Error{err.Error(), "run `chatstrata doctor` on this machine"}
}

// Timeout bounds one request, including the wait for a slot.
var Timeout = 30 * time.Second

// slots limits how many requests use the archive at once, so concurrent ones
// can't multiply the memory a server takes.
var slots = make(chan struct{}, 2)

// Begin gives a request its deadline and waits for a slot. Call done when the
// request has finished.
func Begin(ctx context.Context) (_ context.Context, done func(), err error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	select {
	case slots <- struct{}{}:
		return ctx, func() { <-slots; cancel() }, nil
	case <-ctx.Done():
		cancel()
		return nil, nil, &Error{fmt.Sprintf("the server was busy with two other queries for %s; this one did not run", Timeout), "retry it"}
	}
}

// joins finds a statement that reads more than one table.
var joins = regexp.MustCompile(`(?i)\bjoin\b|\bfrom\s+\w+(?:\s+(?:as\s+)?\w+)?\s*,`)

// Failure turns an error from running sqlText, as the agent wrote it, into one
// with a hint.
func Failure(ctx context.Context, s *store.Store, sqlText string, err error) *Error {
	var own *Error
	var dialect *sqldialect.Error
	switch {
	case errors.As(err, &own):
		return own
	case errors.As(err, &dialect):
		return &Error{dialect.Msg, dialect.Hint}
	case errors.Is(err, store.ErrMemory):
		return &Error{"the query needed more than the 256 MB of memory a reader may use; nothing was returned",
			"don't group_concat or sort long text across the archive: select ids (and substr of text) first with WHERE and LIMIT, then read those rows"}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		hint := "filter by conversation_id or created_at first, use the search tool to find text, and don't run LIKE or REGEXP over payload without a type or tool_name filter"
		if joins.MatchString(sqlText) {
			hint = "first check the join conditions: a missing or wrong ON pairs every row with every row (join tool calls to results on tool_use_id AND conversation_id). Then " + hint
		}
		return &Error{fmt.Sprintf("query exceeded %s and was stopped; nothing was returned", Timeout), hint}
	case strings.Contains(err.Error(), "not authorized"):
		return &Error{"not authorized: queries can only read the archive", "write a SELECT over the archive tables"}
	}
	// A fresh context: the request's may be why the statement failed.
	tables, terr := catalog.Tables(context.WithoutCancel(ctx), s)
	if terr != nil {
		tables = nil
	}
	e := sqldialect.Explain(sqlText, err, tables)
	var at *store.PrepareError
	if errors.As(err, &at) && strings.Contains(e.Msg, "syntax error") {
		e.Hint = fmt.Sprintf("it fails at <<here>> in: %s<<here>>%s. %s", at.Before, at.After, e.Hint)
	}
	if e.Hint == "" {
		e.Hint = "call get_schema for the tables, columns and dialect notes"
	}
	return &Error{e.Msg, e.Hint}
}

// Marshal is compact JSON without HTML escaping, so text such as "<source>"
// reaches the model as written.
func Marshal(v any) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSuffix(b.String(), "\n")), nil
}
