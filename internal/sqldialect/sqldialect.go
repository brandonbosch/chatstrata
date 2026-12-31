// Package sqldialect turns the SQL an agent is likely to write (SQLite, DuckDB
// or PostgreSQL) into SQLite SQL with the meaning the agent intended. A form
// that cannot be translated exactly is an Error naming the replacement; it is
// never approximated.
//
// Translation works on a token tree, so text inside strings and comments is
// never touched and untranslated text passes through byte for byte. The SQL it
// emits calls functions that internal/sqlfunc registers.
package sqldialect

// Result is a translated statement.
type Result struct {
	SQL string
	// Notes are warnings about meaning that may differ from what was intended.
	Notes []string
	// UsesDateLiteral reports that a zone-less date or time literal was compared
	// with an archive timestamp, which SQLite reads as UTC. The caller decides
	// whether that is worth a note (it is when the local offset isn't zero).
	UsesDateLiteral bool
}

// Error says what is wrong with a statement and what to write instead.
type Error struct {
	Msg  string
	Hint string
}

func (e *Error) Error() string {
	if e.Hint == "" {
		return e.Msg
	}
	return e.Msg + "\nHint: " + e.Hint
}

func fail(msg, hint string) *Error { return &Error{Msg: msg, Hint: hint} }

// Translate turns one read-only statement into SQLite SQL.
func Translate(sql string) (Result, error) {
	toks, err := lex(sql)
	if err != nil {
		return Result{}, err
	}
	seq, err := parse(toks)
	if err != nil {
		return Result{}, err
	}
	t := &translator{src: sql, aliases: map[string]class{}}
	if seq, err = t.statement(seq); err != nil {
		return Result{}, err
	}
	if err := t.leftoverIntervals(seq); err != nil {
		return Result{}, err
	}
	return Result{SQL: render(seq), Notes: t.notes, UsesDateLiteral: t.dateLiteral}, nil
}
