package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

// ErrMemory means a statement needed more memory than its connection may use.
// The connection is discarded; close the store.
var ErrMemory = errors.New("the query needed more memory than a reader may use")

// Row is the current row of a Select, valid only until it returns. Text and
// Blob point into SQLite's memory, so a huge value can be cut without first
// being copied whole, and include any NUL characters.
type Row struct {
	stmt  *sqlite3.Stmt
	bools []bool
}

// Kind is the storage type of a column in the current row.
type Kind int

// Kinds of value.
const (
	Null Kind = iota
	Int
	Float
	Text
	Blob
	Bool // an integer in a column declared BOOLEAN
)

// Kind reports what column i holds.
func (r Row) Kind(i int) Kind {
	switch r.stmt.ColumnType(i) {
	case sqlite3.INTEGER:
		if r.bools[i] {
			return Bool
		}
		return Int
	case sqlite3.FLOAT:
		return Float
	case sqlite3.TEXT:
		return Text
	case sqlite3.BLOB:
		return Blob
	}
	return Null
}

// Int returns column i as an integer.
func (r Row) Int(i int) int64 { return r.stmt.ColumnInt64(i) }

// Float returns column i as a float.
func (r Row) Float(i int) float64 { return r.stmt.ColumnFloat(i) }

// Text returns column i as text without copying it.
func (r Row) Text(i int) []byte { return r.stmt.ColumnRawText(i) }

// BlobLen returns the size of the blob in column i.
func (r Row) BlobLen(i int) int { return len(r.stmt.ColumnRawBlob(i)) }

// Select runs one statement, binding args (strings and integers), and calls
// row for each result until it returns false. columns is called once, before
// the first row. The context interrupts a running statement. Call Restrict
// first for SQL from outside.
//
// SQLite panics when a connection reaches its memory cap. The statement runs
// inside Raw, which discards the connection when that happens; a panic through
// database/sql's own methods would leave it locked forever.
func (s *Store) Select(ctx context.Context, sqlText string, args []any, columns func([]string) error, row func(Row) (bool, error)) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%w (%v)", ErrMemory, r)
		}
	}()
	return s.conn.Raw(func(dc any) error {
		c := dc.(driver.Conn).Raw()
		defer c.SetInterrupt(c.SetInterrupt(ctx))
		stmt, tail, err := c.Prepare(sqlText)
		if err != nil {
			return locate(sqlText, err)
		}
		if stmt == nil {
			return errors.New("empty query")
		}
		defer func() { _ = stmt.Close() }()
		if strings.Trim(tail, "; \t\r\n") != "" {
			if next, _, err := c.Prepare(tail); err != nil || next != nil {
				_ = next.Close()
				return errors.New("only one statement per query")
			}
		}
		if err := bind(stmt, args); err != nil {
			return err
		}
		names := make([]string, stmt.ColumnCount())
		r := Row{stmt: stmt, bools: make([]bool, len(names))}
		for i := range names {
			names[i] = stmt.ColumnName(i)
			r.bools[i] = strings.EqualFold(stmt.ColumnDeclType(i), "BOOLEAN")
		}
		if columns != nil {
			if err := columns(names); err != nil {
				return err
			}
		}
		for stmt.Step() {
			more, err := row(r)
			if err != nil || !more {
				return err
			}
		}
		return stmt.Err()
	})
}

// PrepareError is a statement SQLite rejected, with the text around the place.
type PrepareError struct {
	Err           error
	Before, After string
}

func (e *PrepareError) Error() string { return e.Err.Error() }

// Unwrap returns SQLite's error.
func (e *PrepareError) Unwrap() error { return e.Err }

// around is how many bytes of the statement are shown on each side.
const around = 40

func locate(sqlText string, err error) error {
	var se *sqlite3.Error
	if !errors.As(err, &se) || se.SQL() == "" || !strings.HasSuffix(sqlText, se.SQL()) {
		return err
	}
	at := len(sqlText) - len(se.SQL())
	from, to := max(0, at-around), min(len(sqlText), at+around)
	for from > 0 && !utf8.RuneStart(sqlText[from]) {
		from--
	}
	for to < len(sqlText) && !utf8.RuneStart(sqlText[to]) {
		to++
	}
	return &PrepareError{err, sqlText[from:at], sqlText[at:to]}
}

func bind(stmt *sqlite3.Stmt, args []any) error {
	for i, a := range args {
		var err error
		switch v := a.(type) {
		case string:
			err = stmt.BindText(i+1, v)
		case int:
			err = stmt.BindInt64(i+1, int64(v))
		case int64:
			err = stmt.BindInt64(i+1, v)
		default:
			err = fmt.Errorf("cannot bind %T", a)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
