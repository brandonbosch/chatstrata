package sqlfunc

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"
)

// pattern is a compiled regexp with literals a match cannot do without, which
// lets a scan skip most values with a substring search.
type pattern struct {
	re    *regexp.Regexp
	need  []literal // a match contains at least one of these; nil if unknown
	exact bool      // containing one of need is all the pattern asks
}

const cacheSize = 64

type cacheKey struct{ options, expr string }

type regexpCache struct{ byKey map[cacheKey]*pattern }

func newRegexpCache() *regexpCache { return &regexpCache{byKey: map[cacheKey]*pattern{}} }

// compile returns the pattern for expr under options i, c, s, n/m and l.
func (c *regexpCache) compile(expr []byte, options string) (*pattern, error) {
	// The conversion in the lookup does not allocate, so a hit costs nothing.
	if p := c.byKey[cacheKey{options, string(expr)}]; p != nil {
		return p, nil
	}
	source := string(expr)
	flags, literal := "", false
	for _, o := range options {
		switch o {
		case 'i':
			flags += "i"
		case 's':
			flags += "s"
		case 'm', 'n', 'p':
			flags = strings.ReplaceAll(flags, "s", "")
		case 'l':
			literal = true
		case 'c', 'g':
		default:
			return nil, fmt.Errorf("unknown regexp option %q; use i, c, s, l or g", o)
		}
	}
	if literal {
		source = regexp.QuoteMeta(source)
	}
	if flags != "" {
		source = "(?" + flags + ")" + source
	}
	re, err := regexp.Compile(source)
	if err != nil {
		return nil, fmt.Errorf("invalid pattern (RE2 syntax, no lookahead or backreferences): %w", err)
	}
	p := &pattern{re: re}
	if tree, err := syntax.Parse(source, syntax.Perl); err == nil {
		if words, ok := finite(tree); ok {
			p.need, p.exact = words.literals(), true
		} else if p.need = anyOf(contained(tree)); p.need != nil {
			p.exact = true
		}
		if !p.exact {
			p.need = required(tree)
		}
	}
	if len(c.byKey) >= cacheSize {
		clear(c.byKey)
	}
	c.byKey[cacheKey{options, string(expr)}] = p
	return p, nil
}

// contained returns the alternatives of a pattern that only asks whether one of
// some literals occurs, such as error|fail or the ^.*x.*$ of an ILIKE.
func contained(re *syntax.Regexp) []*syntax.Regexp {
	switch re.Op {
	case syntax.OpCapture:
		return contained(re.Sub[0])
	case syntax.OpLiteral:
		return []*syntax.Regexp{re}
	case syntax.OpAlternate:
		var out []*syntax.Regexp
		for _, sub := range re.Sub {
			c := contained(sub)
			if c == nil {
				return nil
			}
			out = append(out, c...)
		}
		return out
	case syntax.OpConcat:
		sub := re.Sub
		anything := func(r *syntax.Regexp) bool { return r.Op == syntax.OpStar && r.Sub[0].Op == syntax.OpAnyChar }
		if len(sub) > 2 && sub[0].Op == syntax.OpBeginText && anything(sub[1]) {
			sub = sub[2:]
		}
		if n := len(sub); n > 2 && sub[n-1].Op == syntax.OpEndText && anything(sub[n-2]) {
			sub = sub[:n-2]
		}
		if len(sub) == 1 {
			return contained(sub[0])
		}
	}
	return nil
}

func anyOf(subs []*syntax.Regexp) []literal {
	var out []literal
	for _, sub := range subs {
		l, ok := newLiteral(sub.Rune, sub.Flags&syntax.FoldCase != 0)
		if !ok {
			return nil
		}
		out = append(out, l)
	}
	return out
}

// required returns literals of which every match contains at least one.
func required(re *syntax.Regexp) []literal {
	switch re.Op {
	case syntax.OpLiteral:
		return anyOf([]*syntax.Regexp{re})
	case syntax.OpCapture, syntax.OpPlus:
		return required(re.Sub[0])
	case syntax.OpConcat:
		var best []literal
		for _, sub := range re.Sub {
			if n := required(sub); n != nil && (best == nil || shortest(n) > shortest(best)) {
				best = n
			}
		}
		return best
	case syntax.OpAlternate:
		var out []literal
		for _, sub := range re.Sub {
			n := required(sub)
			if n == nil || len(out)+len(n) > maxAlternatives {
				return nil
			}
			out = append(out, n...)
		}
		return out
	}
	return nil
}

const maxAlternatives = 12

func shortest(l []literal) int {
	n := len(l[0].runes)
	for _, v := range l {
		n = min(n, len(v.runes))
	}
	return n
}

// possible is false when s cannot match.
func (p *pattern) possible(s []byte) bool {
	if p.need == nil {
		return true
	}
	for i := range p.need {
		if p.need[i].in(s) {
			return true
		}
	}
	return false
}

func (p *pattern) match(s []byte) bool { return p.possible(s) && (p.exact || p.re.Match(s)) }
