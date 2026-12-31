// Package sqlfunc registers, on a SQLite connection, the functions that
// DuckDB and PostgreSQL queries use and SQLite lacks. internal/sqldialect
// emits SQL that calls them. NULL in gives NULL out unless noted.
package sqlfunc

import (
	"errors"
	"fmt"

	"github.com/ncruces/go-sqlite3"
)

type scalar struct {
	name     string
	min, max int // accepted argument count; max < 0 means unlimited
	fn       func(ctx sqlite3.Context, args []sqlite3.Value) error
	nulls    bool // the function handles NULL arguments itself
}

// Register adds every function to the connection. Call it once per connection.
func Register(c *sqlite3.Conn) error {
	cache := newRegexpCache()
	var all []scalar
	for _, group := range [][]scalar{regexpFuncs(cache), stringFuncs(), jsonFuncs(), dateFuncs(), convertFuncs()} {
		all = append(all, group...)
	}
	for _, f := range all {
		flags := sqlite3.DETERMINISTIC | sqlite3.INNOCUOUS
		arity := -1
		if f.min == f.max {
			arity = f.min
		}
		// Some return JSON arrays, which SQLite's JSON functions must see as JSON.
		flags |= sqlite3.RESULT_SUBTYPE
		if err := c.CreateFunction(f.name, arity, flags, wrap(f)); err != nil {
			return fmt.Errorf("register %s: %w", f.name, err)
		}
	}
	return registerAggregates(c)
}

func wrap(f scalar) sqlite3.ScalarFunction {
	return func(ctx sqlite3.Context, args ...sqlite3.Value) {
		if len(args) < f.min || f.max >= 0 && len(args) > f.max {
			ctx.ResultError(fmt.Errorf("%s() takes %s, got %d", f.name, arityText(f.min, f.max), len(args)))
			return
		}
		if !f.nulls {
			for _, a := range args {
				if a.Type() == sqlite3.NULL {
					ctx.ResultNull()
					return
				}
			}
		}
		if err := f.fn(ctx, args); err != nil {
			if errors.Is(err, sqlite3.TOOBIG) {
				ctx.ResultError(err)
				return
			}
			ctx.ResultError(fmt.Errorf("%s(): %w", f.name, err))
		}
	}
}

func arityText(minimum, maximum int) string {
	switch {
	case maximum < 0:
		return fmt.Sprintf("at least %d arguments", minimum)
	case minimum == maximum:
		return fmt.Sprintf("%d arguments", minimum)
	}
	return fmt.Sprintf("%d to %d arguments", minimum, maximum)
}
