package sqlfunc

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// layout is the archive's fixed-width UTC timestamp text.
const layout = "2006-01-02 15:04:05.000000Z"

var layouts = []string{
	"2006-01-02 15:04:05.999999999Z07:00", "2006-01-02 15:04:05.999999999", "2006-01-02 15:04Z07:00",
	"2006-01-02 15:04", "2006-01-02", "2006-01-02 15:04:05.999999999Z0700", "2006-01-02 15:04:05.999999999Z07",
}

// canonical reports whether s already has the archive's shape.
func canonical(s []byte) bool {
	if len(s) != len(layout) {
		return false
	}
	for i := range len(layout) {
		c := layout[i]
		if c >= '0' && c <= '9' {
			if s[i] < '0' || s[i] > '9' {
				return false
			}
		} else if s[i] != c {
			return false
		}
	}
	return true
}

func parseTime(s string) (time.Time, error) {
	v := strings.TrimSpace(s)
	if len(v) > 10 && (v[10] == 'T' || v[10] == 't') {
		v = v[:10] + " " + v[11:]
	}
	if strings.HasSuffix(v, "z") {
		v = v[:len(v)-1] + "Z"
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, v); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is not an ISO date or timestamp such as 2026-01-31 14:00:00", clip(s))
}

func clip(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}

func value(v sqlite3.Value) (time.Time, error) {
	s := v.RawText()
	if canonical(s) {
		num := func(from, to int) int {
			n := 0
			for _, c := range s[from:to] {
				n = n*10 + int(c-'0')
			}
			return n
		}
		return time.Date(num(0, 4), time.Month(num(5, 7)), num(8, 10), num(11, 13), num(14, 16), num(17, 19), num(20, 26)*1000, time.UTC), nil
	}
	if t := v.NumericType(); t == sqlite3.INTEGER || t == sqlite3.FLOAT {
		return time.Time{}, fmt.Errorf("expected a timestamp, got the number %s; use to_timestamp(seconds) or epoch_ms(milliseconds)", s)
	}
	return parseTime(string(s))
}

// localLayout is a wall time in a named zone: the archive's shape without Z.
const localLayout = "2006-01-02 15:04:05.000000"

// wall reports whether the value is a wall time, which stays one when moved.
func wall(v sqlite3.Value) bool {
	s := v.RawText()
	return len(s) == len(localLayout) && s[10] == ' ' && s[19] == '.'
}

// resultLike returns t in the shape of the value it was computed from.
func resultLike(ctx sqlite3.Context, t time.Time, local bool) error {
	if !local {
		return resultTime(ctx, t)
	}
	var buf [len(localLayout)]byte
	ctx.ResultRawText(t.AppendFormat(buf[:0], localLayout))
	return nil
}

func resultTime(ctx sqlite3.Context, t time.Time) error {
	if y := t.Year(); y < 0 || y > 9999 {
		return fmt.Errorf("timestamp out of range: year %d", y)
	}
	var buf [len(layout)]byte
	ctx.ResultRawText(t.UTC().AppendFormat(buf[:0], layout))
	return nil
}

func fromSeconds(sec float64) (time.Time, error) {
	if math.IsNaN(sec) || math.Abs(sec) > 1e12 {
		return time.Time{}, fmt.Errorf("epoch seconds out of range: %g", sec)
	}
	whole, frac := math.Modf(sec)
	return time.Unix(int64(whole), int64(math.Round(frac*1e6))*1000).UTC(), nil
}
