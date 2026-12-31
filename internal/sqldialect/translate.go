package sqldialect

import "strings"

type translator struct {
	src         string
	aliases     map[string]class // output column names whose class is known
	notes       []string
	dateLiteral bool
}

func (t *translator) note(s string) {
	for _, n := range t.notes {
		if n == s {
			return
		}
	}
	t.notes = append(t.notes, s)
}

// original returns the text the agent wrote for these nodes.
func (t *translator) original(seq []*node) string {
	from, to := -1, -1
	for _, n := range seq {
		if n.pos >= 0 && (from < 0 || n.pos < from) {
			from = n.pos
		}
		to = max(to, n.end)
	}
	if from < 0 || to > len(t.src) || from > to {
		return compact(seq)
	}
	return t.src[from:to]
}

type pass func(*translator, []*node) ([]*node, *Error)

// transform translates one sequence of siblings: the groups inside it first,
// then its own forms from the tightest binding to the loosest.
func (t *translator) transform(seq []*node) ([]*node, *Error) {
	items := t.selectItems(seq)
	var err *Error
	for _, n := range seq {
		if n.kind == kGroup || n.kind == kCase {
			if n.kids, err = t.transform(n.kids); err != nil {
				return nil, err
			}
		}
	}
	for _, p := range []pass{
		(*translator).clauses, (*translator).primaries, (*translator).casts, (*translator).zones, (*translator).declare,
		(*translator).arithmetic, (*translator).comparisons, (*translator).grouping,
	} {
		if seq, err = p(t, seq); err != nil {
			return nil, err
		}
	}
	return t.nameColumns(seq, items), nil
}

// selectItem remembers how an unaliased result column was written.
type selectItem struct {
	name, rendered string
}

var clauseWords = []string{"FROM", "WHERE", "GROUP", "HAVING", "WINDOW", "ORDER", "LIMIT", "OFFSET", "UNION", "INTERSECT", "EXCEPT", "QUALIFY"}

// itemRanges returns the [from,to) ranges of the result columns of the SELECT
// at seq[i].
func itemRanges(seq []*node, i int) [][2]int {
	j := i + 1
	if at(seq, j).is("DISTINCT", "ALL") {
		j++
	}
	var out [][2]int
	start := j
	for ; j < len(seq); j++ {
		if seq[j].is(clauseWords...) && !at(seq, j-1).is("DISTINCT") && !at(seq, j-1).punct(".") {
			break
		}
		if seq[j].punct(",") {
			out = append(out, [2]int{start, j})
			start = j + 1
		}
	}
	return append(out, [2]int{start, j})
}

func hasAlias(item []*node) bool {
	n := len(item)
	if n < 2 {
		return false
	}
	last, prev := item[n-1], item[n-2]
	if prev.is("AS") {
		return true
	}
	if !isName(last) && last.kind != kString || last.is("END", "NULL", "TRUE", "FALSE") || at(item, n-3).is("INTERVAL") {
		return false
	}
	return prev.kind != kOp && !prev.punct(".") && (prev.kind != kWord || !reserved[prev.up])
}

// selectItems records unaliased result columns before anything is rewritten.
func (t *translator) selectItems(seq []*node) map[*node]selectItem {
	var out map[*node]selectItem
	for i, n := range seq {
		if !n.is("SELECT") {
			continue
		}
		for _, r := range itemRanges(seq, i) {
			item := seq[r[0]:r[1]]
			if len(item) == 0 || hasAlias(item) || item[len(item)-1].text == "*" {
				continue
			}
			if out == nil {
				out = map[*node]selectItem{}
			}
			out[item[0]] = selectItem{name: strings.Join(strings.Fields(t.original(item)), " "), rendered: compact(item)}
		}
	}
	return out
}

// nameColumns keeps the column name the agent wrote on a result column that
// was rewritten.
func (t *translator) nameColumns(seq []*node, items map[*node]selectItem) []*node {
	if len(items) == 0 {
		return seq
	}
	// A rewrite replaces the first node of an item, so match by position.
	byPos := map[int]selectItem{}
	for n, it := range items {
		byPos[n.pos] = it
	}
	for i := 0; i < len(seq); i++ {
		if !seq[i].is("SELECT") {
			continue
		}
		ranges := itemRanges(seq, i)
		for k := len(ranges) - 1; k >= 0; k-- {
			from, to := ranges[k][0], ranges[k][1]
			if from >= to {
				continue
			}
			it, ok := byPos[seq[from].pos]
			if !ok || hasAlias(seq[from:to]) || compact(seq[from:to]) == it.rendered {
				continue
			}
			alias := raw(` AS "` + strings.ReplaceAll(it.name, `"`, `""`) + `"`)
			seq = append(seq[:to:to], append([]*node{alias}, seq[to:]...)...)
		}
	}
	return seq
}

// declare records the class of named results, so that later comparisons with
// the name are treated like comparisons with the expression.
func (t *translator) declare(seq []*node) ([]*node, *Error) {
	for i, n := range seq {
		if !n.is("AS") || i == 0 || !isName(at(seq, i+1)) {
			continue
		}
		s := primaryStart(seq, i-1)
		if s < 0 {
			continue
		}
		name := strings.ToLower(strings.Trim(seq[i+1].text, "\"`"))
		if c := t.classify(seq[s:i]); c != cUnknown && !tsColumns[name] {
			t.aliases[name] = c
		}
	}
	return seq, nil
}
