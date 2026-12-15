package srcutil

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestForEachJSONLStreamsObjects(t *testing.T) {
	content := []byte("{\"a\":1}\n\nnot json\n{\"b\":2}\r\n")
	var raws []string
	var count int
	err := ForEachJSONL(content, func(ev Event) error {
		count++
		raws = append(raws, string(ev.Raw))
		if ev.Fields == nil {
			t.Errorf("event %d has no fields", count)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || raws[0] != `{"a":1}` || raws[1] != `{"b":2}` {
		t.Fatalf("count=%d raws=%q", count, raws)
	}
}

func TestRowAppendJSONMatchesReference(t *testing.T) {
	row := Row{
		cols: []string{"id", "data", "n"},
		vals: []any{"x", "a <b> & \"c\"\n\x08", int64(3)},
	}
	type reference struct {
		ID   string `json:"id"`
		Data string `json:"data"`
		N    int64  `json:"n"`
	}
	want, err := json.Marshal(reference{ID: "x", Data: "a <b> & \"c\"\n\x08", N: 3})
	if err != nil {
		t.Fatal(err)
	}
	got, err := row.AppendJSON(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("AppendJSON = %s, reference = %s", got, want)
	}
	if got, err := AppendRowArray(nil, nil); err != nil || string(got) != "null" {
		t.Fatalf("nil rows = %q, %v", got, err)
	}
	if got, err := AppendRowArray(nil, []Row{}); err != nil || string(got) != "[]" {
		t.Fatalf("empty rows = %q, %v", got, err)
	}
}
