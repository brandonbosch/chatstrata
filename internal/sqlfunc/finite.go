package sqlfunc

import "regexp/syntax"

// words is the whole language of a pattern that matches only a few strings,
// such as (npm|yarn)( run)? test. Searching for them replaces the regexp.
type words struct {
	list  []string
	fold  bool
	cased bool // fold has been decided by a literal
}

const maxWords = 32

func (w words) literals() []literal {
	out := make([]literal, 0, len(w.list))
	for _, s := range w.list {
		l, ok := newLiteral([]rune(s), w.fold)
		if !ok {
			return nil
		}
		out = append(out, l)
	}
	return out
}

// then is every word of a followed by every word of b.
func (w words) then(b words) (words, bool) {
	if len(w.list)*len(b.list) > maxWords || w.cased && b.cased && w.fold != b.fold {
		return w, false
	}
	out := words{fold: w.fold || b.fold, cased: w.cased || b.cased}
	for _, x := range w.list {
		for _, y := range b.list {
			out.list = append(out.list, x+y)
		}
	}
	return out, true
}

func (w words) or(b words) (words, bool) {
	if len(w.list)+len(b.list) > maxWords || w.cased && b.cased && w.fold != b.fold {
		return w, false
	}
	return words{list: append(w.list, b.list...), fold: w.fold || b.fold, cased: w.cased || b.cased}, true
}

// finite lists the strings re matches, when there are only a few, none empty
// after the outermost level, and no anchors or boundaries.
func finite(re *syntax.Regexp) (words, bool) {
	w, ok := expand(re)
	for _, s := range w.list {
		ok = ok && s != ""
	}
	return w, ok && len(w.list) > 0
}

func expand(re *syntax.Regexp) (words, bool) {
	empty := words{list: []string{""}}
	switch re.Op {
	case syntax.OpEmptyMatch:
		return empty, true
	case syntax.OpLiteral:
		return words{list: []string{string(re.Rune)}, fold: re.Flags&syntax.FoldCase != 0, cased: true}, true
	case syntax.OpCharClass:
		// A class is exact text: under (?i) it already lists both cases.
		out := words{cased: true}
		for i := 0; i+1 < len(re.Rune); i += 2 {
			for r := re.Rune[i]; r <= re.Rune[i+1]; r++ {
				if len(out.list) == maxWords {
					return out, false
				}
				out.list = append(out.list, string(r))
			}
		}
		return out, true
	case syntax.OpCapture:
		return expand(re.Sub[0])
	case syntax.OpQuest:
		w, ok := expand(re.Sub[0])
		if !ok {
			return w, false
		}
		return empty.or(w)
	case syntax.OpConcat, syntax.OpAlternate:
		var out words
		if re.Op == syntax.OpConcat {
			out = empty
		}
		for _, sub := range re.Sub {
			w, ok := expand(sub)
			if !ok {
				return w, false
			}
			if re.Op == syntax.OpConcat {
				out, ok = out.then(w)
			} else {
				out, ok = out.or(w)
			}
			if !ok {
				return out, false
			}
		}
		return out, true
	}
	return words{}, false
}
