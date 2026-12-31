package sqldialect

import (
	"strconv"
	"strings"
)

func itoa(n int) string { return strconv.Itoa(n) }

var aggregates = set(`count sum avg min max total group_concat string_agg json_group_array json_group_object median
	quantile quantile_cont quantile_disc mode stddev stddev_samp stddev_pop variance var_samp var_pop
	arg_max arg_min argmax argmin max_by min_by bool_or bool_and string_agg_distinct`)

// hasAggregate reports whether the expression aggregates rows of this query.
func hasAggregate(seq []*node) bool {
	for i, n := range seq {
		if n.agg {
			return true
		}
		if (n.kind == kWord || n.kind == kQuoted) && at(seq, i+1).paren() {
			name := strings.ToLower(n.text)
			if aggregates[name] && ((name != "min" && name != "max") || len(split(seq[i+1].kids)) == 1) {
				return true
			}
		}
		if n.paren() && len(n.kids) > 0 && n.kids[0].is("SELECT", "WITH") {
			continue
		}
		if hasAggregate(n.kids) {
			return true
		}
	}
	return false
}

func hasWindow(seq []*node) bool {
	for _, n := range seq {
		if n.is("OVER") || (n.kind != kGroup || len(n.kids) == 0 || !n.kids[0].is("SELECT", "WITH")) && hasWindow(n.kids) {
			return true
		}
	}
	return false
}

// grouping translates GROUP BY ALL and ORDER BY ALL into column positions.
func (t *translator) grouping(seq []*node) ([]*node, *Error) {
	quoteAliases(seq)
	for i := 0; i+2 < len(seq); i++ {
		group := seq[i].is("GROUP")
		if !group && !seq[i].is("ORDER") || !seq[i+1].is("BY") || !seq[i+2].is("ALL") {
			continue
		}
		sel := -1
		for k := i - 1; k >= 0 && sel < 0; k-- {
			if seq[k].is("SELECT") {
				sel = k
			}
		}
		clause := seq[i].up + " BY ALL"
		if sel < 0 {
			return nil, fail(clause+" needs a SELECT list", "list the columns after "+seq[i].up+" BY")
		}
		suffix, end := "", i+3
		if !group {
			for at(seq, end).is("ASC", "DESC", "NULLS", "FIRST", "LAST") {
				suffix += " " + strings.ToUpper(seq[end].text)
				end++
			}
			if !strings.Contains(suffix, "NULLS") {
				suffix += " NULLS LAST"
			}
		}
		var ordinals []string
		for k, r := range itemRanges(seq, sel) {
			item := seq[r[0]:r[1]]
			if len(item) == 0 || item[len(item)-1].text == "*" {
				return nil, fail(clause+" cannot be expanded over *", "name the selected columns and list them after "+seq[i].up+" BY")
			}
			if !group || !hasAggregate(item) && !hasWindow(item) {
				ordinals = append(ordinals, itoa(k+1)+suffix)
			}
		}
		if len(ordinals) == 0 {
			seq = append(seq[:i:i], seq[end:]...)
			continue
		}
		list := build(cUnknown, strings.Join(ordinals, ", "))
		list.pre = " "
		list.pos, list.end = seq[i+2].pos, seq[i+2].end
		seq = append(seq[:i+2:i+2], append([]*node{list}, seq[end:]...)...)
	}
	return seq, nil
}

// keywords that DuckDB accepts as a name after AS and SQLite does not.
var keywords = set(`add alter autoincrement check commit constraint create default deferrable delete drop escape
	exists foreign index indexed insert isnull notnull nothing primary references set table to transaction unique update values`)

func quoteAliases(seq []*node) {
	for i := 1; i < len(seq); i++ {
		n, prev, next := seq[i], seq[i-1], at(seq, i+1)
		implicit := prev.paren() && n.is("INDEXED", "INDEX") && (next.punct(",") || next.is("FROM") || i+1 == len(seq))
		if n.kind == kWord && (prev.is("AS") && keywords[strings.ToLower(n.text)] && !next.paren() || implicit) {
			n.kind, n.text, n.up = kQuoted, `"`+n.text+`"`, ""
		}
	}
}
