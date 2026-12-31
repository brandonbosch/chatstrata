package sqlfunc

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Windows has no system zone database

	"github.com/ncruces/go-sqlite3"
)

func timeFunc(name string, fn func(ctx sqlite3.Context, t time.Time) error) scalar {
	return scalar{name: name, min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		t, err := value(args[0])
		if err != nil {
			return err
		}
		return fn(ctx, t)
	}}
}

func partFunc(name, unit string) scalar {
	return scalar{name: name, min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		return part(ctx, unit, args[0])
	}}
}

func difference(name string, count func(unit string, a, b time.Time) (int64, error)) scalar {
	return scalar{name: name, min: 3, max: 3, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		unit := unitName(args[0])
		a, err := value(args[1])
		if err != nil {
			return err
		}
		b, err := value(args[2])
		if err != nil {
			return err
		}
		n, err := count(unit, a, b)
		if err != nil {
			return err
		}
		ctx.ResultInt64(n)
		return nil
	}}
}

func addFunc(name string) scalar {
	return scalar{name: name, min: 3, max: 3, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		// ts_add(ts, n, unit); date_add(unit, n, ts)
		tsArg, unitArg := 0, 2
		if name == "date_add" {
			tsArg, unitArg = 2, 0
		}
		unit, n := unitName(args[unitArg]), args[1].Float()
		local := wall(args[tsArg])
		t, err := value(args[tsArg])
		if err != nil {
			return err
		}
		if t, err = add(t, n, unit); err != nil {
			return err
		}
		return resultLike(ctx, t, local)
	}}
}

// duckFormats maps DuckDB strftime letters to Go layouts.
var duckFormats = map[byte]string{
	'Y': "2006", 'y': "06", 'm': "01", 'd': "02", 'e': "_2", 'H': "15", 'I': "03", 'M': "04", 'S': "05", 'p': "PM",
	'b': "Jan", 'h': "Jan", 'B': "January", 'a': "Mon", 'A': "Monday", 'z': "-07", 'Z': "MST",
}

func duckFormat(t time.Time, format string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(format); i++ {
		if format[i] != '%' || i+1 >= len(format) {
			b.WriteByte(format[i])
			continue
		}
		i++
		unpadded := format[i] == '-' && i+1 < len(format)
		if unpadded {
			i++
		}
		var out string
		switch c := format[i]; c {
		case '%':
			out = "%"
		case 'f':
			out = leftPad(t.Nanosecond()/1000, 6)
		case 'g':
			out = leftPad(t.Nanosecond()/1e6, 3)
		case 'n':
			out = leftPad(t.Nanosecond(), 9)
		case 'j':
			out = leftPad(t.YearDay(), 3)
		case 'F':
			out = t.Format("2006-01-02")
		case 'T':
			out = t.Format("15:04:05")
		case 'R':
			out = t.Format("15:04")
		case 'w':
			out = strconv.Itoa(int(t.Weekday()))
		case 'u':
			out = strconv.Itoa((int(t.Weekday())+6)%7 + 1)
		case 'V':
			_, w := t.ISOWeek()
			out = leftPad(w, 2)
		case 'G':
			y, _ := t.ISOWeek()
			out = strconv.Itoa(y)
		case 'U':
			out = leftPad((t.YearDay()+6-int(t.Weekday()))/7, 2)
		case 'W':
			out = leftPad((t.YearDay()+6-(int(t.Weekday())+6)%7)/7, 2)
		case 's':
			out = strconv.FormatInt(t.Unix(), 10)
		default:
			l := duckFormats[c]
			if l == "" {
				return "", errUnknownFormat(c)
			}
			out = t.Format(l)
		}
		if unpadded {
			if out = strings.TrimLeft(out, "0 "); out == "" {
				out = "0"
			}
		}
		b.WriteString(out)
	}
	return b.String(), nil
}

type errUnknownFormat byte

func (e errUnknownFormat) Error() string {
	return "unknown format %" + string(byte(e)) + "; use %Y %m %d %H %M %S %f %b %B %a %A %j"
}

func leftPad(n, width int) string {
	s := strconv.Itoa(n)
	return strings.Repeat("0", max(width-len(s), 0)) + s
}

// toTime is CAST(x AS TIME): the time of day, with any fraction.
func toTime(ctx sqlite3.Context, v sqlite3.Value) error {
	t, err := value(v)
	if err != nil {
		return err
	}
	return text(ctx, t.Format("15:04:05.999999"))
}

// atTimeZone gives the wall time of an instant in a named zone.
func atTimeZone() scalar {
	zones := map[string]*time.Location{}
	return scalar{name: "at_time_zone", min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
		name := args[1].Text()
		zone := zones[name]
		if zone == nil {
			var err error
			if zone, err = time.LoadLocation(name); err != nil || name == "" || name == "Local" {
				return fmt.Errorf("unknown time zone %q; use an IANA name such as 'America/Los_Angeles' or 'UTC', "+
					"or datetime(x, 'localtime') for this machine's zone", name)
			}
			zones[name] = zone
		}
		t, err := value(args[0])
		if err != nil {
			return err
		}
		return resultLike(ctx, t.In(zone), true)
	}}
}

func dateFuncs() []scalar {
	list := []scalar{
		atTimeZone(),
		{name: "date_trunc", min: 2, max: 2, fn: dateTrunc},
		{name: "date_part", min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			return part(ctx, unitName(args[0]), args[1])
		}},
		difference("date_diff", boundaries), difference("datediff", boundaries), difference("date_sub", whole),
		addFunc("ts_add"), addFunc("date_add"),
		timeFunc("to_ts", resultTime),
		timeFunc("dayname", func(ctx sqlite3.Context, t time.Time) error { return text(ctx, t.Weekday().String()) }),
		timeFunc("monthname", func(ctx sqlite3.Context, t time.Time) error { return text(ctx, t.Month().String()) }),
		timeFunc("epoch", func(ctx sqlite3.Context, t time.Time) error { ctx.ResultFloat(seconds(t)); return nil }),
		{name: "to_timestamp", min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			if k := args[0].NumericType(); k != sqlite3.INTEGER && k != sqlite3.FLOAT {
				t, err := value(args[0])
				if err != nil {
					return err
				}
				return resultTime(ctx, t)
			}
			t, err := fromSeconds(args[0].Float())
			if err != nil {
				return err
			}
			return resultTime(ctx, t)
		}},
		// epoch_ms turns milliseconds into a timestamp, and a timestamp into milliseconds.
		{name: "epoch_ms", min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			if k := args[0].Type(); k == sqlite3.INTEGER || k == sqlite3.FLOAT {
				t, err := fromSeconds(args[0].Float() / 1000)
				if err != nil {
					return err
				}
				return resultTime(ctx, t)
			}
			t, err := value(args[0])
			if err != nil {
				return err
			}
			ctx.ResultInt64(t.UnixMilli())
			return nil
		}},
		{name: "strftime_duck", min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			format := args[1].Text()
			t, err := value(args[0])
			if err != nil {
				return err
			}
			out, err := duckFormat(t, format)
			if err != nil {
				return err
			}
			return text(ctx, out)
		}},
	}
	for name, unit := range map[string]string{
		"year": "year", "month": "month", "day": "day", "hour": "hour", "minute": "minute", "second": "second",
		"quarter": "quarter", "week": "week", "weekofyear": "week", "dayofweek": "dow", "isodow": "isodow",
		"dayofyear": "doy", "dayofmonth": "day",
	} {
		list = append(list, partFunc(name, unit))
	}
	return list
}
