package sqlfunc

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/ncruces/go-sqlite3"
)

func toBool(v sqlite3.Value) (bool, error) {
	if k := v.Type(); k == sqlite3.INTEGER || k == sqlite3.FLOAT {
		return v.Float() != 0, nil
	}
	switch s := strings.ToLower(strings.TrimSpace(v.Text())); s {
	case "true", "t", "yes", "y", "1":
		return true, nil
	case "false", "f", "no", "n", "0":
		return false, nil
	default:
		return false, fmt.Errorf("%q is not a boolean; TRY_CAST(x AS BOOLEAN) gives NULL instead", clip(s))
	}
}

func toReal(v sqlite3.Value) (float64, error) {
	if k := v.Type(); k == sqlite3.INTEGER || k == sqlite3.FLOAT {
		return v.Float(), nil
	}
	s := strings.TrimSpace(v.Text())
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number; TRY_CAST(x AS DOUBLE) gives NULL instead", clip(s))
	}
	return f, nil
}

// conversion adds name and try_name, which gives NULL where name fails.
func conversion(name string, fn func(ctx sqlite3.Context, v sqlite3.Value) error) []scalar {
	return []scalar{
		{name: name, min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error { return fn(ctx, args[0]) }},
		{name: "try_" + name, min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			if fn(ctx, args[0]) != nil {
				ctx.ResultNull()
			}
			return nil
		}},
	}
}

func convertFuncs() []scalar {
	out := conversion("to_bool", func(ctx sqlite3.Context, v sqlite3.Value) error {
		b, err := toBool(v)
		if err == nil {
			ctx.ResultBool(b)
		}
		return err
	})
	out = append(out, conversion("to_real", func(ctx sqlite3.Context, v sqlite3.Value) error {
		f, err := toReal(v)
		if err == nil {
			ctx.ResultFloat(f)
		}
		return err
	})...)
	// to_int rounds, as DuckDB and PostgreSQL do; CAST AS INTEGER truncates.
	out = append(out, conversion("to_int", func(ctx sqlite3.Context, v sqlite3.Value) error {
		if v.Type() == sqlite3.INTEGER {
			ctx.ResultValue(v)
			return nil
		}
		f, err := toReal(v)
		if err != nil {
			return err
		}
		f = math.RoundToEven(f)
		if math.IsNaN(f) || f < math.MinInt64 || f >= math.MaxInt64 {
			return fmt.Errorf("%g is out of the integer range", f)
		}
		ctx.ResultInt64(int64(f))
		return nil
	})...)
	out = append(out, conversion("to_time", toTime)...)
	// to_ts is registered with the date functions.
	out = append(out, scalar{name: "try_to_ts", min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		if t, err := value(args[0]); err == nil && resultTime(ctx, t) == nil {
			return nil
		}
		ctx.ResultNull()
		return nil
	}})
	return append(out, extreme("greatest", 1), extreme("least", -1))
}

// extreme is greatest and least, which skip NULL arguments; SQLite's max and
// min return NULL instead.
func extreme(name string, want int) scalar {
	return scalar{name: name, min: 1, max: -1, nulls: true, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		best := -1
		var keep cell
		for i, a := range args {
			if a.Type() == sqlite3.NULL {
				continue
			}
			if c := read(a); best < 0 || c.compare(keep)*want > 0 {
				best, keep = i, c
			}
		}
		if best < 0 {
			ctx.ResultNull()
			return nil
		}
		ctx.ResultValue(args[best])
		return nil
	}}
}
