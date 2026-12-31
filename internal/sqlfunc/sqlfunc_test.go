package sqlfunc

import (
	"regexp"
	"strings"
	"testing"

	"github.com/ncruces/go-sqlite3"
)

func open(t testing.TB) *sqlite3.Conn {
	t.Helper()
	c, err := sqlite3.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := Register(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func eval(c *sqlite3.Conn, expr string) (string, error) {
	s, _, err := c.Prepare("SELECT " + expr)
	if err != nil {
		return "", err
	}
	defer func() { _ = s.Close() }()
	out := ""
	if s.Step() {
		out = "NULL"
		if s.ColumnType(0) != sqlite3.NULL {
			out = s.ColumnText(0)
		}
	}
	return out, s.Err()
}

func TestFunctions(t *testing.T) {
	c := open(t)
	const ts = "'2026-08-31 13:14:15.123456Z'"
	for expr, want := range map[string]string{
		"date_trunc('second', " + ts + ")":  "2026-08-31 13:14:15.000000Z",
		"date_trunc('minute', " + ts + ")":  "2026-08-31 13:14:00.000000Z",
		"date_trunc('hour', " + ts + ")":    "2026-08-31 13:00:00.000000Z",
		"date_trunc('days', " + ts + ")":    "2026-08-31 00:00:00.000000Z",
		"date_trunc('week', " + ts + ")":    "2026-08-31 00:00:00.000000Z",
		"date_trunc('quarter', " + ts + ")": "2026-07-01 00:00:00.000000Z",
		"date_trunc('year', " + ts + ")":    "2026-01-01 00:00:00.000000Z",
		"date_trunc('decade', " + ts + ")":  "2020-01-01 00:00:00.000000Z",
		"date_trunc('month', '2026-08-31')": "2026-08-01 00:00:00.000000Z",
		"date_trunc('month', NULL)":         "NULL",

		"date_part('week', '2027-01-01')":      "53",
		"date_part('dow', '2026-08-30')":       "0",
		"date_part('isodow', '2026-08-30')":    "7",
		"date_part('second', " + ts + ")":      "15",
		"date_part('millisecond', " + ts + ")": "15123",

		"date_diff('day', '2026-01-01 23:59:00', '2026-01-02 00:01:00')": "1",
		"date_sub('day', '2026-01-01 23:59:00', '2026-01-02 00:01:00')":  "0",
		"date_diff('month', '2026-01-31', '2026-02-01')":                 "1",
		"date_sub('month', '2026-01-31', '2026-02-28')":                  "1",
		"date_sub('month', '2026-01-31', '2026-02-27')":                  "0",
		"date_diff('week', '2026-08-30', '2026-08-31')":                  "1",
		"date_diff('year', '2026-12-31', '2025-01-01')":                  "-1",

		"ts_add('2024-01-31', 1, 'month')":       "2024-02-29 00:00:00.000000Z",
		"ts_add('2024-02-29', -1, 'year')":       "2023-02-28 00:00:00.000000Z",
		"ts_add('2026-01-01', 1.5, 'hours')":     "2026-01-01 01:30:00.000000Z",
		"date_add('day', 2, '2026-01-01')":       "2026-01-03 00:00:00.000000Z",
		"to_ts('2026-01-01T01:00:00.5-05:30')":   "2026-01-01 06:30:00.500000Z",
		"try_to_ts('nonsense')":                  "NULL",
		"strftime_duck(" + ts + ", '%-m/%y %j')": "8/26 243",

		"at_time_zone('2026-01-15 07:30:00.000000Z', 'America/Los_Angeles')":                    "2026-01-14 23:30:00.000000",
		"at_time_zone('2026-07-15 07:30:00.000000Z', 'America/Los_Angeles')":                    "2026-07-15 00:30:00.000000",
		"date_trunc('day', at_time_zone('2026-01-15 07:30:00.000000Z', 'America/Los_Angeles'))": "2026-01-14 00:00:00.000000",
		"ts_add(at_time_zone('2026-01-15 07:30:00.000000Z', 'UTC'), 1, 'day')":                  "2026-01-16 07:30:00.000000",
		"to_time('2026-01-15 07:30:00.500000Z')":                                                "07:30:00.5", "try_to_time('x')": "NULL",

		"to_int(2.5)": "2", "to_int(3.5)": "4", "to_int('-1.6')": "-2", "try_to_real('x')": "NULL",

		"greatest(NULL, NULL)": "NULL", "least('b', 'a')": "a",
		"left('héllo', 2)": "hé", "right('héllo', 4)": "éllo", "right('a', -5)": "",
		"lower('MiXed')": "mixed", "lower(12)": "12", "upper('straße')": "STRAßE",
		"split_part('a,b,c', ',', -1)":                             "c",
		"json_extract_string('{\"a\":{\"b\":[1,2]}}', '$.a.b[1]')": "2",
		"json_extract_string('{\"a\":[1]}', 'a')":                  "[1]",
		"json_extract_string('{\"a\":null}', 'a')":                 "NULL",
		"json_extract_string('[\"x\"]', '$[0]')":                   "x",
		"json_keys('{\"z\":1,\"a\":{\"q\":1}}')":                   `["z","a"]`,
		"json_keys('{\"a\":{\"q\":1}}', '$.a')":                    `["q"]`,
		"json_array_length(string_split('a<b', '<'))":              "2",
		"json_array(string_split('a', ','))":                       `[["a"]]`,
		"regexp_extract('abc', 'z')":                               "",
		"regexp_extract('k=v', '(?P<key>\\w)=', 'key')":            "k",
		"regexp_replace('aaa', 'a', 'b')":                          "baa",
		"regexp_split_to_array('a1b', '[0-9]')":                    `["a","b"]`,
		"regexp_matches('a.b', '.', 'l')":                          "1",
		"'ſ' REGEXP '(?i)s'":                                       "1",
		"'xx Error xx' REGEXP '(?i)error|fail'":                    "1",
	} {
		if got, err := eval(c, expr); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", expr, got, err, want)
		}
	}
}

func TestBadArguments(t *testing.T) {
	c := open(t)
	for expr, want := range map[string]string{
		"date_trunc('fortnight', '2026-01-01')": "use microsecond",
		"date_trunc('day', 'yesterday')":        "not an ISO date",
		"date_trunc('day', 5)":                  "to_timestamp",
		"regexp_matches('a', '(?=a)')":          "RE2",
		"regexp_matches('a', 'a', 'z')":         "use i, c, s, l or g",
		"regexp_extract('a', 'a', 3)":           "0 capture groups",
		"md5()":                                 "wrong number of arguments to function md5",
		"quantile_cont(1, 2)":                   "between 0 and 1",
		"median('x')":                           "epoch(column)",
		"to_bool('maybe')":                      "TRY_CAST",
		"at_time_zone('2026-01-01', 'PST8')":    "America/Los_Angeles",
		"to_int('1e99')":                        "integer range",
		"repeat('x', 100000000)":                "too big",
		"json_keys('{')":                        "malformed JSON",
	} {
		if got, err := eval(c, expr); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s = %q, %v; want error containing %q", expr, got, err, want)
		}
	}
}

func TestAggregates(t *testing.T) {
	c := open(t)
	const from = " FROM (SELECT column1 AS x, column2 AS y FROM (VALUES (4,'a'),(1,'b'),(3,'a'),(2,NULL),(NULL,'z')))"
	for expr, want := range map[string]string{
		"median(x)": "2.5", "quantile_cont(x, 0.9)": "3.7", "quantile_disc(x, 0.5)": "2", "quantile(x, 1)": "4",
		"var_samp(x) > 1.6": "1", "stddev_pop(x) > 1.11": "1", "mode(y)": "a",
		"arg_max(y, x)": "a", "min_by(y, x)": "b", "bool_or(x > 3)": "1", "bool_and(x > 0)": "1",
		"string_agg_distinct(y, '+' ORDER BY y)": "a+b+z",
		"median(x) OVER ()":                      "2.5",
	} {
		s := expr + from
		if got, err := eval(c, s); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", expr, got, err, want)
		}
	}
	for _, f := range []string{"median(1)", "stddev(1)", "mode(1)", "arg_max(1, 1)", "bool_or(1)", "string_agg_distinct(1, ',')"} {
		if got, err := eval(c, f+" WHERE 0"); err != nil || got != "NULL" {
			t.Errorf("empty %s = %q, %v", f, got, err)
		}
	}
}

// The literal prefilter must never change what a pattern matches.
func FuzzPrefilter(f *testing.F) {
	f.Add(`(?i)error|fail`, "an ERROR")
	f.Add(`git\s+(push|commit)`, "git  commit")
	f.Add(`(?i)task|kind`, "taſK")
	f.Add(`a+bc{0,2}(x|yz)+`, "aabyzx")
	f.Add(`(?i:ab)cd?`, "ABc")
	f.Add(`(?is)^.*über.*$`, "ÜBER alles")
	f.Add(`(?i)error|fail`, "FAıL")
	f.Add(`(?i)ss|k`, "ſS \u212a")
	f.Add(`(npm|yarn)( run)? test[sx]`, "yarn run tests")
	f.Add(`(?i)a[bc]d`, "ACD")
	f.Fuzz(func(t *testing.T, expr, s string) {
		re, err := regexp.Compile(expr)
		if err != nil {
			return
		}
		p, err := newRegexpCache().compile([]byte(expr), "")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := p.match([]byte(s)), re.MatchString(s); got != want {
			t.Fatalf("%q on %q: %v, want %v (exact %v)", expr, s, got, want, p.exact)
		}
	})
}
