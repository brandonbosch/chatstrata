// Package jsonwrite writes JSON that matches encoding/json's output without
// building an intermediate encoding/json buffer. Large strings are escaped in
// bounded chunks through json.Marshal, so the active toolchain's exact
// escaping rules apply without allocating a copy as large as the whole value.
package jsonwrite

import (
	"encoding/json"
	"io"
	"sort"
	"unicode/utf8"
)

const stringChunk = 32 << 10

// AppendString appends s as a JSON string matching json.Marshal.
func AppendString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	for i := 0; i < len(s); {
		j := chunkEnd(s, i)
		b, _ := json.Marshal(s[i:j])
		if len(b) >= 2 {
			dst = append(dst, b[1:len(b)-1]...)
		}
		i = j
	}
	return append(dst, '"')
}

// AppendValue appends v as JSON matching json.Marshal for nil, bool, string,
// map[string]any and []any; other types fall back to json.Marshal.
func AppendValue(dst []byte, v any) ([]byte, error) {
	switch x := v.(type) {
	case nil:
		return append(dst, "null"...), nil
	case bool:
		if x {
			return append(dst, "true"...), nil
		}
		return append(dst, "false"...), nil
	case string:
		return AppendString(dst, x), nil
	case map[string]any:
		if x == nil {
			return append(dst, "null"...), nil
		}
		dst = append(dst, '{')
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for i, k := range keys {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = AppendString(dst, k)
			dst = append(dst, ':')
			var err error
			dst, err = AppendValue(dst, x[k])
			if err != nil {
				return nil, err
			}
		}
		return append(dst, '}'), nil
	case []any:
		if x == nil {
			return append(dst, "null"...), nil
		}
		dst = append(dst, '[')
		for i, e := range x {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = AppendValue(dst, e)
			if err != nil {
				return nil, err
			}
		}
		return append(dst, ']'), nil
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return nil, err
		}
		return append(dst, b...), nil
	}
}

// WriteString writes s as a JSON string matching json.Marshal without
// allocating a copy as large as s.
func WriteString(w io.Writer, s string) error {
	if _, err := w.Write([]byte{'"'}); err != nil {
		return err
	}
	for i := 0; i < len(s); {
		j := chunkEnd(s, i)
		b, err := json.Marshal(s[i:j])
		if err != nil {
			return err
		}
		if len(b) >= 2 {
			if _, err := w.Write(b[1 : len(b)-1]); err != nil {
				return err
			}
		}
		i = j
	}
	_, err := w.Write([]byte{'"'})
	return err
}

// WriteValue writes v as JSON matching json.Marshal without holding the
// whole encoded value in memory.
func WriteValue(w io.Writer, v any) error {
	switch x := v.(type) {
	case nil:
		_, err := io.WriteString(w, "null")
		return err
	case bool:
		if x {
			_, err := io.WriteString(w, "true")
			return err
		}
		_, err := io.WriteString(w, "false")
		return err
	case string:
		return WriteString(w, x)
	case map[string]any:
		if x == nil {
			_, err := io.WriteString(w, "null")
			return err
		}
		if _, err := io.WriteString(w, "{"); err != nil {
			return err
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for i, k := range keys {
			if i > 0 {
				if _, err := io.WriteString(w, ","); err != nil {
					return err
				}
			}
			if err := WriteString(w, k); err != nil {
				return err
			}
			if _, err := io.WriteString(w, ":"); err != nil {
				return err
			}
			if err := WriteValue(w, x[k]); err != nil {
				return err
			}
		}
		_, err := io.WriteString(w, "}")
		return err
	case []any:
		if x == nil {
			_, err := io.WriteString(w, "null")
			return err
		}
		if _, err := io.WriteString(w, "["); err != nil {
			return err
		}
		for i, e := range x {
			if i > 0 {
				if _, err := io.WriteString(w, ","); err != nil {
					return err
				}
			}
			if err := WriteValue(w, e); err != nil {
				return err
			}
		}
		_, err := io.WriteString(w, "]")
		return err
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	}
}

// chunkEnd picks the end of the next bounded chunk of s, avoiding a split
// inside a valid UTF-8 rune. Invalid bytes may split because encoding/json
// renders each invalid byte independently.
func chunkEnd(s string, i int) int {
	j := i + stringChunk
	if j >= len(s) {
		return len(s)
	}
	for j > i && !utf8.RuneStart(s[j]) {
		j--
	}
	if j == i {
		return i + stringChunk
	}
	return j
}
