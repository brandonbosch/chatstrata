package sqldialect

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	dateArg  = regexp.MustCompile(`(?i)^(?:date\s*|timestamp\s*)?('\d{4}-\d\d-\d\d[^']*')(?:\s*::\s*\w+)?$`)
	stepArg  = regexp.MustCompile(`(?i)^interval\s*'?\s*(-?\d+)\s*'?\s*(day|week|month|year|hour|minute)s?\s*'?$`)
	wholeArg = regexp.MustCompile(`^-?\d+$`)
)

// seriesHint writes the caller's generate_series or range as the recursive
// query that gives the same values: range stops before its end.
func seriesHint(c *callSite) string {
	var args []string
	for _, a := range c.args {
		args = append(args, strings.TrimSpace(c.t.original(a)))
	}
	from, to, step, until := "1", "10", "1", "<="
	if c.name == "RANGE" {
		from, until = "0", "<"
	}
	switch len(args) {
	case 1:
		to = args[0]
	case 2, 3:
		from, to = args[0], args[1]
		if len(args) == 3 {
			step = args[2]
		}
	}
	value := "n + " + step
	if a, b := dateArg.FindStringSubmatch(from), dateArg.FindStringSubmatch(to); a != nil && b != nil {
		from, to = a[1], b[1]
		unit, count := "day", "1"
		if m := stepArg.FindStringSubmatch(step); m != nil {
			count, unit = m[1], strings.ToLower(m[2])
		}
		if unit == "week" {
			unit, count = "day", count+"*7"
			if count == "1*7" {
				count = "7"
			}
		}
		function := "date"
		if unit == "hour" || unit == "minute" {
			function = "datetime"
		}
		value = fmt.Sprintf("%s(n, '%s %s')", function, signed(count), unit)
	} else if strings.HasPrefix(step, "-") && wholeArg.MatchString(step) {
		until = strings.Replace(until, "<", ">", 1)
	}
	return fmt.Sprintf("write WITH RECURSIVE series(n) AS (VALUES (%s) UNION ALL SELECT %s FROM series WHERE %s %s %s) SELECT n FROM series",
		from, value, value, until, to)
}

func signed(count string) string {
	if strings.HasPrefix(count, "-") {
		return count
	}
	return "+" + count
}
