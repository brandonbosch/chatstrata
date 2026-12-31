package sqlfunc

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/ncruces/go-sqlite3"
)

// cell is a value kept beyond the callback that delivered it.
type cell struct {
	kind sqlite3.Datatype
	i    int64
	f    float64
	s    string
}

func read(v sqlite3.Value) cell {
	switch k := v.Type(); k {
	case sqlite3.INTEGER:
		return cell{kind: k, i: v.Int64(), f: v.Float()}
	case sqlite3.FLOAT:
		return cell{kind: k, f: v.Float()}
	case sqlite3.NULL:
		return cell{kind: k}
	default:
		return cell{kind: k, s: v.Text()}
	}
}

func (c cell) numeric() bool { return c.kind == sqlite3.INTEGER || c.kind == sqlite3.FLOAT }

// compare orders numbers before text, as SQLite does.
func (c cell) compare(o cell) int {
	switch {
	case c.numeric() && o.numeric():
		if c.kind == sqlite3.INTEGER && o.kind == sqlite3.INTEGER {
			return cmp.Compare(c.i, o.i)
		}
		return cmp.Compare(c.f, o.f)
	case c.numeric():
		return -1
	case o.numeric():
		return 1
	}
	return strings.Compare(c.s, o.s)
}

func (c cell) result(ctx sqlite3.Context) {
	switch c.kind {
	case sqlite3.INTEGER:
		ctx.ResultInt64(c.i)
	case sqlite3.FLOAT:
		ctx.ResultFloat(c.f)
	case sqlite3.TEXT, sqlite3.BLOB:
		ctx.ResultText(c.s)
	default:
		ctx.ResultNull()
	}
}

func number(ctx sqlite3.Context, name string, v sqlite3.Value) (float64, bool) {
	switch v.NumericType() {
	case sqlite3.INTEGER, sqlite3.FLOAT:
		return v.Float(), true
	case sqlite3.NULL:
		return 0, false
	}
	ctx.ResultError(fmt.Errorf("%s() needs numbers, got %q; for times use %s(epoch(column))", name, clip(v.Text()), name))
	return 0, false
}

// quantiles keeps the numbers as float64s only.
type quantiles struct {
	name     string
	q        float64
	discrete bool
	values   []float64
	integers bool
	set      bool
}

func (a *quantiles) Step(ctx sqlite3.Context, args ...sqlite3.Value) {
	if len(args) > 1 {
		if !a.set {
			a.q, a.set = args[1].Float(), true
			if k := args[1].NumericType(); k != sqlite3.INTEGER && k != sqlite3.FLOAT || a.q < 0 || a.q > 1 {
				ctx.ResultError(fmt.Errorf("%s() needs a quantile between 0 and 1", a.name))
				return
			}
		}
	}
	if k := args[0].Type(); k != sqlite3.INTEGER && k != sqlite3.NULL {
		a.integers = false
	}
	if f, ok := number(ctx, a.name, args[0]); ok {
		a.values = append(a.values, f)
	}
}

func (a *quantiles) Value(ctx sqlite3.Context) {
	if len(a.values) == 0 {
		ctx.ResultNull()
		return
	}
	slices.Sort(a.values)
	last := float64(len(a.values) - 1)
	var out float64
	if a.discrete {
		out = a.values[int(max(math.Ceil(a.q*float64(len(a.values)))-1, 0))]
		if a.integers {
			ctx.ResultInt64(int64(out))
			return
		}
	} else {
		at := a.q * last
		lo, hi := int(math.Floor(at)), int(math.Ceil(at))
		out = a.values[lo] + (a.values[hi]-a.values[lo])*(at-float64(lo))
	}
	ctx.ResultFloat(out)
}

// spread is Welford's running variance.
type spread struct {
	name          string
	sample, root  bool
	n             int
	mean, squares float64
}

func (a *spread) Step(ctx sqlite3.Context, args ...sqlite3.Value) {
	if f, ok := number(ctx, a.name, args[0]); ok {
		a.n++
		d := f - a.mean
		a.mean += d / float64(a.n)
		a.squares += d * (f - a.mean)
	}
}

func (a *spread) Value(ctx sqlite3.Context) {
	n := a.n
	if a.sample {
		n--
	}
	if n <= 0 {
		ctx.ResultNull()
		return
	}
	v := a.squares / float64(n)
	if a.root {
		v = math.Sqrt(v)
	}
	ctx.ResultFloat(v)
}

// mode returns the most frequent value; the first seen wins a tie.
type mode struct {
	count map[cell]int
	order []cell
}

func (a *mode) Step(_ sqlite3.Context, args ...sqlite3.Value) {
	c := read(args[0])
	if c.kind == sqlite3.NULL {
		return
	}
	if a.count == nil {
		a.count = map[cell]int{}
	}
	if a.count[c] == 0 {
		a.order = append(a.order, c)
	}
	a.count[c]++
}

func (a *mode) Value(ctx sqlite3.Context) {
	var best cell
	n := 0
	for _, c := range a.order {
		if a.count[c] > n {
			best, n = c, a.count[c]
		}
	}
	best.result(ctx)
}

// argBest returns x from the row with the largest (or smallest) y.
type argBest struct {
	want int
	x, y cell
	seen bool
}

func (a *argBest) Step(_ sqlite3.Context, args ...sqlite3.Value) {
	if args[0].Type() == sqlite3.NULL || args[1].Type() == sqlite3.NULL {
		return
	}
	if y := read(args[1]); !a.seen || y.compare(a.y)*a.want > 0 {
		a.y, a.x, a.seen = y, read(args[0]), true
	}
}

func (a *argBest) Value(ctx sqlite3.Context) { a.x.result(ctx) }

type boolAgg struct {
	name      string
	and, seen bool
	out       bool
}

func (a *boolAgg) Step(ctx sqlite3.Context, args ...sqlite3.Value) {
	if args[0].Type() == sqlite3.NULL {
		return
	}
	v, err := toBool(args[0])
	if err != nil {
		ctx.ResultError(fmt.Errorf("%s(): %w", a.name, err))
		return
	}
	switch {
	case !a.seen:
		a.out, a.seen = v, true
	case a.and:
		a.out = a.out && v
	default:
		a.out = a.out || v
	}
}

func (a *boolAgg) Value(ctx sqlite3.Context) {
	if !a.seen {
		ctx.ResultNull()
		return
	}
	ctx.ResultBool(a.out)
}

// distinctJoin is string_agg(DISTINCT x, separator).
type distinctJoin struct {
	seen map[string]bool
	out  []byte
}

func (a *distinctJoin) Step(ctx sqlite3.Context, args ...sqlite3.Value) {
	if args[0].Type() == sqlite3.NULL {
		return
	}
	sep := args[1].Text()
	v := args[0].Text()
	if a.seen == nil {
		a.seen = map[string]bool{}
	}
	if a.seen[v] {
		return
	}
	if len(a.seen) > 0 {
		a.out = append(a.out, sep...)
	}
	a.seen[v] = true
	if a.out = append(a.out, v...); len(a.out) > 16*maxText {
		ctx.ResultError(sqlite3.TOOBIG)
	}
}

func (a *distinctJoin) Value(ctx sqlite3.Context) {
	if a.seen == nil {
		ctx.ResultNull()
		return
	}
	ctx.ResultRawText(a.out)
}

func registerAggregates(c *sqlite3.Conn) error {
	quantile := func(name string, q float64, discrete bool) sqlite3.AggregateConstructor {
		return func() sqlite3.AggregateFunction {
			return &quantiles{name: name, q: q, discrete: discrete, integers: true}
		}
	}
	stat := func(name string, sample, root bool) sqlite3.AggregateConstructor {
		return func() sqlite3.AggregateFunction { return &spread{name: name, sample: sample, root: root} }
	}
	arg := func(want int) sqlite3.AggregateConstructor {
		return func() sqlite3.AggregateFunction { return &argBest{want: want} }
	}
	boolean := func(name string, and bool) sqlite3.AggregateConstructor {
		return func() sqlite3.AggregateFunction { return &boolAgg{name: name, and: and} }
	}
	for _, f := range []struct {
		name string
		args int
		new  sqlite3.AggregateConstructor
	}{
		{"median", 1, quantile("median", 0.5, false)},
		{"quantile_cont", 2, quantile("quantile_cont", 0, false)},
		{"quantile_disc", 2, quantile("quantile_disc", 0, true)},
		{"quantile", 2, quantile("quantile", 0, true)},
		{"stddev", 1, stat("stddev", true, true)}, {"stddev_samp", 1, stat("stddev_samp", true, true)},
		{"stddev_pop", 1, stat("stddev_pop", false, true)}, {"variance", 1, stat("variance", true, false)},
		{"var_samp", 1, stat("var_samp", true, false)}, {"var_pop", 1, stat("var_pop", false, false)},
		{"mode", 1, func() sqlite3.AggregateFunction { return &mode{} }},
		{"arg_max", 2, arg(1)}, {"argmax", 2, arg(1)}, {"max_by", 2, arg(1)},
		{"arg_min", 2, arg(-1)}, {"argmin", 2, arg(-1)}, {"min_by", 2, arg(-1)},
		{"bool_or", 1, boolean("bool_or", false)}, {"bool_and", 1, boolean("bool_and", true)},
		{"string_agg_distinct", 2, func() sqlite3.AggregateFunction { return &distinctJoin{} }},
	} {
		if err := c.CreateWindowFunction(f.name, f.args, sqlite3.DETERMINISTIC|sqlite3.INNOCUOUS, f.new); err != nil {
			return fmt.Errorf("register %s: %w", f.name, err)
		}
	}
	return nil
}
