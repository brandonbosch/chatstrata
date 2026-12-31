package sqldialect_test

import (
	"testing"

	"github.com/brandonbosch/chatstrata/v2/internal/sqldialect"
)

func TestTranslate(t *testing.T) {
	db := fixture(t)
	for _, c := range cases {
		got, err := sqldialect.Translate(c.in)
		if c.want == "ERR" {
			if err == nil {
				t.Errorf("%s: translated to %s, want an error", c.in, got.SQL)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.in, err)
			continue
		}
		if c.sql != "" && got.SQL != c.sql {
			t.Errorf("%s\n got SQL %s\nwant SQL %s", c.in, got.SQL, c.sql)
		}
		_, out, err := run(db, got.SQL)
		if err != nil || out != c.want {
			t.Errorf("%s\n SQL %s\n got %q %v\nwant %q", c.in, got.SQL, out, err, c.want)
		}
	}
}
