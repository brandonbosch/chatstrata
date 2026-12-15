package jsonwrite

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestAppendValueMatchesJSONMarshal(t *testing.T) {
	values := []any{
		nil,
		true,
		false,
		"plain",
		"quote\" slash\\ newline\n tab\t cr\r backspace\b formfeed\f",
		"angle < > amp & unicode \u2028 \u2029 emoji \U0001F600",
		"\x00\x01\x1f\x7f",
		"invalid \xff utf8",
		int64(-12),
		float64(1.5e-9),
		json.Number("12345678901234567890"),
		map[string]any{"b": "two", "a": []any{1, true, nil, map[string]any{"z": "<x>", "y": "line\n"}}},
		map[string]any{},
		[]any{},
		[]any(nil),
		map[string]any(nil),
		[]string{"a", "<b>"},
	}
	for i, v := range values {
		want, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("case %d: reference marshal: %v", i, err)
		}
		got, err := AppendValue(nil, v)
		if err != nil {
			t.Fatalf("case %d: AppendValue: %v", i, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("case %d: AppendValue = %s, json.Marshal = %s", i, got, want)
		}
		var stream bytes.Buffer
		if err := WriteValue(&stream, v); err != nil {
			t.Fatalf("case %d: WriteValue: %v", i, err)
		}
		if !bytes.Equal(stream.Bytes(), want) {
			t.Errorf("case %d: WriteValue = %s, json.Marshal = %s", i, stream.Bytes(), want)
		}
	}
}

func TestWriteStringMatchesJSONMarshalAcrossChunks(t *testing.T) {
	long := strings.Repeat("safe \"quoted\" <html> \x01\n\t\\ \u2028 \U0001F600 ", 3000) + "\xff" + strings.Repeat("x", 40000)
	want, err := json.Marshal(long)
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := WriteString(&got, long); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("WriteString differs from json.Marshal for %d-byte input (got %d, want %d)", len(long), got.Len(), len(want))
	}
	if appended := AppendString(nil, long); !bytes.Equal(appended, want) {
		t.Fatalf("AppendString differs from json.Marshal for %d-byte input", len(long))
	}
}
