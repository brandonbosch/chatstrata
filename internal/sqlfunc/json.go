package sqlfunc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ncruces/go-sqlite3"
)

func decode(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("malformed JSON: %w", err)
	}
	return v, nil
}

// lookup follows a JSON path: a key, an index, or $.a.b[0]."c d".
func lookup(v any, path string) (any, bool, error) {
	if !strings.HasPrefix(path, "$") {
		if m, ok := v.(map[string]any); ok {
			v, ok = m[path]
			return v, ok, nil
		}
		return index(v, path)
	}
	bad := errors.New("unsupported JSON path " + path + "; write $.key.other[0]")
	for rest := path[1:]; rest != ""; {
		var key string
		switch {
		case strings.HasPrefix(rest, `."`):
			end := strings.IndexByte(rest[2:], '"')
			if end < 0 {
				return nil, false, bad
			}
			key, rest = rest[2:2+end], rest[3+end:]
		case rest[0] == '.':
			end := strings.IndexAny(rest[1:], ".[")
			if end < 0 {
				end = len(rest) - 1
			}
			key, rest = rest[1:1+end], rest[1+end:]
		case rest[0] == '[':
			end := strings.IndexByte(rest, ']')
			if end < 0 {
				return nil, false, bad
			}
			item, ok, err := index(v, rest[1:end])
			if !ok || err != nil {
				return nil, false, err
			}
			v, rest = item, rest[end+1:]
			continue
		default:
			return nil, false, bad
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, false, nil
		}
		if v, ok = m[key]; !ok {
			return nil, false, nil
		}
	}
	return v, true, nil
}

func index(v any, at string) (any, bool, error) {
	list, ok := v.([]any)
	i, bad := strconv.Atoi(strings.TrimPrefix(at, "#"))
	if !ok || bad != nil {
		return nil, false, nil //nolint:nilerr // a key that is no index finds nothing
	}
	if i < 0 {
		i += len(list)
	}
	if i < 0 || i >= len(list) {
		return nil, false, nil
	}
	return list[i], true, nil
}

func jsonFuncs() []scalar {
	return []scalar{
		{name: "json_extract_string", min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			path := args[1].Text()
			doc, err := decode(args[0].RawText())
			if err != nil {
				return err
			}
			v, ok, err := lookup(doc, path)
			if err != nil || !ok || v == nil {
				return err
			}
			switch s := v.(type) {
			case string:
				ctx.ResultText(s)
			case json.Number:
				ctx.ResultText(s.String())
			case bool:
				ctx.ResultText(strconv.FormatBool(s))
			default:
				out, err := json.Marshal(v)
				if err != nil {
					return err
				}
				ctx.ResultText(string(out))
			}
			return nil
		}},
		{name: "json_keys", min: 1, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			path := "$"
			if len(args) > 1 {
				path = args[1].Text()
			}
			raw := args[0].RawText()
			if path != "$" {
				doc, err := decode(raw)
				if err != nil {
					return err
				}
				v, ok, err := lookup(doc, path)
				if err != nil || !ok {
					return err
				}
				if raw, err = json.Marshal(v); err != nil {
					return err
				}
			}
			keys, err := objectKeys(raw)
			if err != nil {
				return err
			}
			return resultJSON(ctx, keys)
		}},
		{name: "json_array_contains", min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			want := args[1].Text()
			doc, err := decode(args[0].RawText())
			if err != nil {
				return err
			}
			list, _ := doc.([]any)
			for _, v := range list {
				got := fmt.Sprint(v)
				if b, ok := v.(bool); ok && args[1].Type() == sqlite3.INTEGER {
					got = map[bool]string{true: "1", false: "0"}[b]
				}
				if v != nil && got == want {
					ctx.ResultBool(true)
					return nil
				}
			}
			ctx.ResultBool(false)
			return nil
		}},
	}
}

// objectKeys lists an object's keys in document order, as DuckDB does.
func objectKeys(b []byte) ([]string, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	t, err := d.Token()
	if err != nil {
		return nil, fmt.Errorf("malformed JSON: %w", err)
	}
	if t != json.Delim('{') {
		return nil, nil
	}
	keys := []string{}
	var skip json.RawMessage
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("malformed JSON: %w", err)
		}
		if err := d.Decode(&skip); err != nil {
			return nil, fmt.Errorf("malformed JSON: %w", err)
		}
		name, _ := k.(string)
		keys = append(keys, name)
	}
	// More also stops at the end of a cut-off document, so read the brace.
	if _, err := d.Token(); err != nil {
		return nil, fmt.Errorf("malformed JSON: %w", err)
	}
	return keys, nil
}
