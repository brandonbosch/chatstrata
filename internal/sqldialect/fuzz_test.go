package sqldialect_test

import (
	"strings"
	"testing"
	"time"

	"github.com/brandonbosch/chatstrata/v2/internal/sqldialect"
)

func seed(f *testing.F) {
	for _, c := range cases {
		f.Add(c.in)
	}
	for _, s := range []string{`SELECT`, `((`, `CASE END`, `SELECT x::`, `SELECT a FROM`, `WITH FROM`, `SELECT INTERVAL`,
		`SELECT * FROM t QUALIFY`, `SELECT DISTINCT ON (`, `SELECT 'é`, `SELECT 1 ~`, `SELECT CAST(`, `SHOW`, `PRAGMA`, `$$`, `E'\`} {
		f.Add(s)
	}
}

// Any input gives a translation or an Error, never a panic.
func FuzzTranslate(f *testing.F) {
	seed(f)
	f.Fuzz(func(t *testing.T, sql string) {
		start := time.Now()
		_, _ = sqldialect.Translate(sql)
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("%d bytes took %s: %q", len(sql), d, sql)
		}
	})
}

// A statement built only of plain words, numbers and strings comes back as
// written: the tokenizer loses nothing.
func FuzzPassThrough(f *testing.F) {
	f.Add("a", "it''s -- not a comment /*", uint32(7))
	f.Add("é_1", "x::int ILIKE now()", uint32(1234))
	f.Fuzz(func(t *testing.T, name, text string, shape uint32) {
		if strings.ContainsAny(text, "\x00") || strings.ContainsAny(name, "\x00") {
			return
		}
		lit := "'" + strings.ReplaceAll(text, "'", "''") + "'"
		id := `"c` + strings.ReplaceAll(name, `"`, `""`) + `"`
		spaces := []string{" ", "\n", "\t ", "  "}
		sp := func(i int) string { return spaces[(shape>>(2*i))&3] }
		sql := "SELECT" + sp(0) + lit + "," + sp(1) + id + sp(2) + "FROM" + sp(3) + "t" + sp(4) + "WHERE" + sp(5) + id + " = " + lit
		got, err := sqldialect.Translate(sql)
		if err != nil {
			if strings.ToValidUTF8(sql, "") != sql {
				return
			}
			t.Fatalf("%q: %v", sql, err)
		}
		if got.SQL != sql {
			t.Fatalf("%q became %q", sql, got.SQL)
		}
	})
}
