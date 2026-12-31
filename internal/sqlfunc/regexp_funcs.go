package sqlfunc

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/ncruces/go-sqlite3"
)

// group resolves a capture group given as a number or a name; -1 is none.
func group(p *pattern, v sqlite3.Value) (int, error) {
	if v.Type() == sqlite3.TEXT {
		if i := p.re.SubexpIndex(v.Text()); i >= 0 {
			return i, nil
		}
		return 0, fmt.Errorf("no capture group named %q in the pattern", v.Text())
	}
	i := v.Int()
	if i < 0 || i > p.re.NumSubexp() {
		return 0, fmt.Errorf("group %d does not exist: the pattern has %d capture groups", i, p.re.NumSubexp())
	}
	return i, nil
}

// template turns DuckDB's \1 references into Go's ${1}.
func template(repl string) string {
	var b strings.Builder
	for i := 0; i < len(repl); i++ {
		switch c := repl[i]; {
		case c == '$':
			b.WriteString("$$")
		case c == '\\' && i+1 < len(repl) && repl[i+1] >= '0' && repl[i+1] <= '9':
			b.WriteString("${" + repl[i+1:i+2] + "}")
			i++
		case c == '\\' && i+1 < len(repl):
			i++
			b.WriteByte(repl[i])
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func options(args []sqlite3.Value, i int) string {
	if len(args) > i {
		return args[i].Text()
	}
	return ""
}

func resultJSON(ctx sqlite3.Context, v []string) error {
	if v == nil {
		v = []string{}
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	ctx.ResultText(strings.TrimSuffix(b.String(), "\n"))
	ctx.ResultSubtype('J')
	return nil
}

func regexpFuncs(cache *regexpCache) []scalar {
	// load compiles first: reading another value may move the pattern's bytes.
	load := func(args []sqlite3.Value, pat int, opts string) (*pattern, error) {
		return cache.compile(args[pat].RawText(), opts)
	}
	matches := func(ctx sqlite3.Context, args []sqlite3.Value) error {
		p, err := load(args, 1, options(args, 2))
		if err != nil {
			return err
		}
		ctx.ResultBool(p.match(args[0].RawText()))
		return nil
	}
	return []scalar{
		{name: "regexp", min: 2, max: 2, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			// x REGEXP p calls regexp(p, x).
			p, err := load(args, 0, "")
			if err != nil {
				return err
			}
			ctx.ResultBool(p.match(args[1].RawText()))
			return nil
		}},
		{name: "regexp_matches", min: 2, max: 3, fn: matches},
		{name: "regexp_like", min: 2, max: 3, fn: matches},
		{name: "regexp_full_match", min: 2, max: 3, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			full := append(append([]byte("^(?:"), args[1].RawText()...), ")$"...)
			p, err := cache.compile(full, options(args, 2))
			if err != nil {
				return err
			}
			ctx.ResultBool(p.match(args[0].RawText()))
			return nil
		}},
		{name: "regexp_extract", min: 2, max: 4, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			p, err := load(args, 1, options(args, 3))
			if err != nil {
				return err
			}
			g := 0
			if len(args) > 2 {
				if g, err = group(p, args[2]); err != nil {
					return err
				}
			}
			s := args[0].RawText()
			out := ""
			if p.possible(s) {
				if m := p.re.FindSubmatchIndex(s); m != nil && m[2*g] >= 0 {
					out = string(s[m[2*g]:m[2*g+1]])
				}
			}
			ctx.ResultText(out)
			return nil
		}},
		{name: "regexp_extract_all", min: 2, max: 4, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			p, err := load(args, 1, options(args, 3))
			if err != nil {
				return err
			}
			g := 0
			if len(args) > 2 {
				if g, err = group(p, args[2]); err != nil {
					return err
				}
			}
			var out []string
			if s := args[0].RawText(); p.possible(s) {
				for _, m := range p.re.FindAllSubmatchIndex(s, -1) {
					v := ""
					if m[2*g] >= 0 {
						v = string(s[m[2*g]:m[2*g+1]])
					}
					out = append(out, v)
				}
			}
			return resultJSON(ctx, out)
		}},
		{name: "regexp_replace", min: 3, max: 4, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			opts := options(args, 3)
			p, err := load(args, 1, opts)
			if err != nil {
				return err
			}
			repl := []byte(template(args[2].Text()))
			s := args[0].RawText()
			var m []int
			if p.possible(s) {
				m = p.re.FindSubmatchIndex(s)
			}
			switch {
			case m == nil:
				ctx.ResultValue(args[0])
			case strings.ContainsRune(opts, 'g'):
				ctx.ResultText(string(p.re.ReplaceAll(s, repl)))
			default:
				out := p.re.Expand(append([]byte(nil), s[:m[0]]...), repl, s, m)
				ctx.ResultText(string(append(out, s[m[1]:]...)))
			}
			return nil
		}},
		{name: "regexp_split_to_array", min: 2, max: 3, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			p, err := load(args, 1, options(args, 2))
			if err != nil {
				return err
			}
			return resultJSON(ctx, p.re.Split(args[0].Text(), -1))
		}},
		{name: "regexp_escape", min: 1, max: 1, fn: func(ctx sqlite3.Context, args []sqlite3.Value) error {
			ctx.ResultText(regexp.QuoteMeta(args[0].Text()))
			return nil
		}},
	}
}
