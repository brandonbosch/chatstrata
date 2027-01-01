package cli

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// Following the truncation advice to the letter reads the whole text, whatever
// the column was.
func TestReadOnAdviceReassemblesText(t *testing.T) {
	var said strings.Builder
	for i := range 3000 {
		fmt.Fprintf(&said, "w%d ", i)
	}
	text := said.String()
	db := synthetic(t, map[string][]string{"alpha": {text}})
	cs := connectMCP(t, db)
	advice := regexp.MustCompile(`by selecting (.*) in place of column `)
	marker := regexp.MustCompile(`…\[\+(\d+) chars\]$`)
	for _, tc := range []struct {
		item, as, want string
		args           map[string]any
	}{
		{"text", "", text, nil},
		{"cb.text", " AS body", text, nil},
		{"substr(text,5001,6000)", "", text[5000:11000], nil},
		{"substr(cb.text, 101)", " AS t", text[100:], nil},
		{"left(text, 9000)", " l", text[:9000], nil},
		{"upper(text)", " AS u", strings.ToUpper(text), nil},
		{"*", "", text, nil},
		{"text", "", text, map[string]any{"max_cell_chars": 0, "max_bytes": 5000}},
	} {
		item, as := tc.item, tc.as
		var got strings.Builder
		for step := 0; ; step++ {
			args := map[string]any{"sql": "SELECT " + item + as + " FROM content_blocks cb"}
			for k, v := range tc.args {
				args[k] = v
			}
			out := callText(t, cs, "query", args)
			var r response
			if err := json.Unmarshal([]byte(out), &r); err != nil || len(r.Rows) != 1 || step > 20 {
				t.Fatalf("%s step %d: %v %.400s", tc.item, step, err, out)
			}
			column := strings.TrimSpace(strings.TrimPrefix(as, " AS"))
			switch {
			case column != "":
			case item == "*":
				column = "text"
			default:
				column = r.Columns[0]
			}
			value := r.Rows[0][column].(string)
			got.WriteString(marker.ReplaceAllString(value, ""))
			if !marker.MatchString(value) {
				break
			}
			m := advice.FindStringSubmatch(r.Truncated.Cells)
			if m == nil {
				t.Fatalf("%s: no advice in %q", tc.item, r.Truncated.Cells)
			}
			// A * is replaced by the one column being read.
			if item == "*" {
				as = " AS text"
			}
			item = m[1]
		}
		if got.String() != tc.want {
			t.Errorf("%s: reassembled %d chars, want %d", tc.item, got.Len(), len(tc.want))
		}
	}
}

func TestByteLimitAdvice(t *testing.T) {
	cs := connectMCP(t, synthetic(t, map[string][]string{"alpha": {"hi"}}))
	ask := func(args map[string]any) string {
		var r response
		if err := json.Unmarshal([]byte(callText(t, cs, "query", args)), &r); err != nil {
			t.Fatal(err)
		}
		return r.Truncated.Cells
	}
	const long = "SELECT printf('%.600000c', 'x') AS v"
	if got := ask(map[string]any{"sql": long, "max_cell_chars": 0}); !strings.Contains(got, "raise max_bytes") || strings.Contains(got, "max_cell_chars") {
		t.Error(got)
	}
	if got := ask(map[string]any{"sql": long, "max_cell_chars": 0, "max_bytes": 500000}); strings.Contains(got, "raise") || !strings.Contains(got, "by selecting substr(") {
		t.Error(got)
	}
}
