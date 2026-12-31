package sqlfunc

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
)

const unitNames = "microsecond, millisecond, second, minute, hour, day, week, month, quarter, year, decade"

var unitAliases = map[string]string{
	"yr": "year", "y": "year", "mon": "month", "d": "day", "dayofmonth": "day", "h": "hour", "hr": "hour",
	"m": "minute", "min": "minute", "sec": "second", "ms": "millisecond", "us": "microsecond",
}

// unitName reads a unit argument, accepting plurals and short forms.
func unitName(v sqlite3.Value) string {
	u := strings.ToLower(v.Text())
	if full := unitAliases[u]; full != "" {
		return full
	}
	u = strings.TrimSuffix(u, "s")
	if full := unitAliases[u]; full != "" {
		return full
	}
	return u
}

func truncate(unit string, t time.Time) (time.Time, error) {
	y, mo, d := t.Date()
	day := func(y int, mo time.Month, d int) time.Time { return time.Date(y, mo, d, 0, 0, 0, 0, time.UTC) }
	switch unit {
	case "microsecond":
		return t, nil
	case "millisecond":
		return t.Truncate(time.Millisecond), nil
	case "second":
		return t.Truncate(time.Second), nil
	case "minute":
		return t.Truncate(time.Minute), nil
	case "hour":
		return t.Truncate(time.Hour), nil
	case "day":
		return day(y, mo, d), nil
	case "week":
		return day(y, mo, d-(int(t.Weekday())+6)%7), nil
	case "month":
		return day(y, mo, 1), nil
	case "quarter":
		return day(y, (mo-1)/3*3+1, 1), nil
	case "year":
		return day(y, 1, 1), nil
	case "decade":
		return day(y/10*10, 1, 1), nil
	}
	return t, fmt.Errorf("unknown unit %q; use %s", unit, unitNames)
}

// prefixes are the units date_trunc can cut straight out of canonical text.
var prefixes = map[string]int{"second": 19, "minute": 16, "hour": 13, "day": 10, "month": 7, "year": 4}

const zeroTime = "0000-01-01 00:00:00.000000Z"

func dateTrunc(ctx sqlite3.Context, args []sqlite3.Value) error {
	unit := unitName(args[0])
	if n := prefixes[unit]; n > 0 {
		if s := args[1].RawText(); canonical(s) {
			var buf [len(layout)]byte
			copy(buf[:], zeroTime)
			copy(buf[:], s[:n])
			ctx.ResultRawText(buf[:])
			return nil
		}
	}
	local := wall(args[1])
	t, err := value(args[1])
	if err != nil {
		return err
	}
	if t, err = truncate(unit, t); err != nil {
		return err
	}
	return resultLike(ctx, t, local)
}

// part returns one field of a timestamp.
func part(ctx sqlite3.Context, unit string, v sqlite3.Value) error {
	// Fixed positions in canonical text need no parsing.
	at := map[string][2]int{"year": {0, 4}, "month": {5, 7}, "day": {8, 10}, "hour": {11, 13}, "minute": {14, 16}, "second": {17, 19}}
	if p, ok := at[unit]; ok {
		if s := v.RawText(); canonical(s) {
			n := 0
			for _, c := range s[p[0]:p[1]] {
				n = n*10 + int(c-'0')
			}
			ctx.ResultInt(n)
			return nil
		}
	}
	t, err := value(v)
	if err != nil {
		return err
	}
	var n int
	switch unit {
	case "year":
		n = t.Year()
	case "month":
		n = int(t.Month())
	case "day":
		n = t.Day()
	case "hour":
		n = t.Hour()
	case "minute":
		n = t.Minute()
	case "second":
		n = t.Second()
	case "millisecond":
		n = t.Second()*1000 + t.Nanosecond()/1e6
	case "microsecond":
		n = t.Second()*1e6 + t.Nanosecond()/1000
	case "quarter":
		n = (int(t.Month())-1)/3 + 1
	case "decade":
		n = t.Year() / 10
	case "week", "weekofyear", "isoweek":
		_, n = t.ISOWeek()
	case "isoyear":
		n, _ = t.ISOWeek()
	case "dayofweek", "dow", "weekday":
		n = int(t.Weekday())
	case "isodow":
		n = (int(t.Weekday())+6)%7 + 1
	case "dayofyear", "doy":
		n = t.YearDay()
	case "epoch":
		ctx.ResultFloat(seconds(t))
		return nil
	default:
		return fmt.Errorf("unknown date part %q; use %s, dow, isodow, doy or epoch", unit, unitNames)
	}
	ctx.ResultInt(n)
	return nil
}

func seconds(t time.Time) float64 { return float64(t.UnixMicro()) / 1e6 }

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

var fixed = map[string]int64{"microsecond": 1, "millisecond": 1e3, "second": 1e6, "minute": 60e6, "hour": 3600e6, "day": 86400e6, "week": 7 * 86400e6}
var months = map[string]int{"month": 1, "quarter": 3, "year": 12, "decade": 120}

// boundaries counts the unit boundaries between a and b (DuckDB's date_diff).
func boundaries(unit string, a, b time.Time) (int64, error) {
	index := func(t time.Time) int64 { return int64(t.Year())*12 + int64(t.Month()) - 1 }
	switch {
	case unit == "week":
		a, _ = truncate("week", a)
		b, _ = truncate("week", b)
		return (b.Unix() - a.Unix()) / (7 * 86400), nil
	case fixed[unit] > 0:
		return floorDiv(b.UnixMicro(), fixed[unit]) - floorDiv(a.UnixMicro(), fixed[unit]), nil
	case months[unit] > 0:
		n := int64(months[unit])
		return floorDiv(index(b), n) - floorDiv(index(a), n), nil
	}
	return 0, fmt.Errorf("unknown unit %q; use %s", unit, unitNames)
}

// whole counts the complete units between a and b (DuckDB's date_sub).
func whole(unit string, a, b time.Time) (int64, error) {
	if n := fixed[unit]; n > 0 {
		return (b.UnixMicro() - a.UnixMicro()) / n, nil
	}
	step := months[unit]
	if step == 0 {
		return 0, fmt.Errorf("unknown unit %q; use %s", unit, unitNames)
	}
	sign := 1
	if b.Before(a) {
		a, b, sign = b, a, -1
	}
	n := (b.Year()-a.Year())*12 + int(b.Month()) - int(a.Month())
	// The last day of a month completes a month started on a later day.
	if addMonths(a, n).After(b) && b.AddDate(0, 0, 1).Day() != 1 {
		n--
	}
	return int64(sign * (n / step)), nil
}

// addMonths clamps to the end of the month: January 31 + 1 month is February 28.
func addMonths(t time.Time, n int) time.Time {
	y, m, d := t.Date()
	first := time.Date(y, m+time.Month(n), 1, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return first.AddDate(0, 0, min(d, last)-1)
}

func add(t time.Time, n float64, unit string) (time.Time, error) {
	if math.IsNaN(n) || math.Abs(n) > 1e9 {
		return t, fmt.Errorf("interval out of range: %g", n)
	}
	if step := months[unit]; step > 0 {
		total := n * float64(step)
		if total != math.Trunc(total) || math.Abs(total) > 120000 {
			return t, fmt.Errorf("%g %s is not a whole number of months", n, unit)
		}
		return addMonths(t, int(total)), nil
	}
	size := fixed[unit]
	if size == 0 {
		return t, fmt.Errorf("unknown unit %q; use %s", unit, unitNames)
	}
	us := n * float64(size)
	if math.Abs(us) > 1e18 {
		return t, fmt.Errorf("interval out of range: %g %s", n, unit)
	}
	delta := int64(math.Round(us))
	day := int64(86400e6)
	days := delta / day
	return t.AddDate(0, 0, int(days)).Add(time.Duration(delta-days*day) * time.Microsecond), nil
}
