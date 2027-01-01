package query

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/sqldialect"
)

var (
	// A slice written with literal bounds: the rest is at an absolute offset.
	sliced    = regexp.MustCompile(`(?is)^(?:substr|substring)\s*\((.*),\s*(\d+)\s*,\s*(\d+)\s*\)$`)
	slicedOn  = regexp.MustCompile(`(?is)^(?:substr|substring)\s*\((.*),\s*(\d+)\s*\)$`)
	leftSlice = regexp.MustCompile(`(?is)^left\s*\((.*),\s*(\d+)\s*\)$`)
)

// balanced reports whether s is one expression as far as brackets go, so that
// it can be the first argument of a call.
func balanced(s string) bool {
	depth, quoted := 0, false
	for _, r := range s {
		switch {
		case r == '\'':
			quoted = !quoted
		case quoted:
		case r == '(':
			depth++
		case r == ')':
			depth--
		}
		if depth < 0 {
			return false
		}
	}
	return depth == 0 && !quoted
}

// rest is the expression for what follows the first kept characters of expr.
// Following it again and again reads the whole value.
func rest(expr string, kept int) string {
	number := func(s string) int { n, _ := strconv.Atoi(s); return n }
	if m := sliced.FindStringSubmatch(expr); m != nil && balanced(m[1]) {
		if from, n := number(m[2]), number(m[3]); from >= 1 && n > kept {
			return fmt.Sprintf("substr(%s, %d, %d)", strings.TrimSpace(m[1]), from+kept, n-kept)
		}
	}
	if m := slicedOn.FindStringSubmatch(expr); m != nil && balanced(m[1]) {
		if from := number(m[2]); from >= 1 {
			return fmt.Sprintf("substr(%s, %d)", strings.TrimSpace(m[1]), from+kept)
		}
	}
	if m := leftSlice.FindStringSubmatch(expr); m != nil && balanced(m[1]) {
		if n := number(m[2]); n > kept {
			return fmt.Sprintf("substr(%s, %d, %d)", strings.TrimSpace(m[1]), kept+1, n-kept)
		}
	}
	return fmt.Sprintf("substr(%s, %d)", expr, kept+1)
}

// source is the expression that produced column i, or "" if it isn't known.
func source(sqlText string, columns []string, i int) string {
	items, ok := sqldialect.SelectList(sqlText)
	if !ok {
		return ""
	}
	if !slices.Contains(items, "*") {
		if len(items) == len(columns) {
			return items[i]
		}
		return ""
	}
	// A * hides which item is which, but its columns go by their own names.
	if name := columns[i]; plainName.MatchString(name) {
		return name
	}
	return ""
}

// describeCells says what was cut from cells and how to read it.
func (c *collector) describeCells() {
	var columns []int
	count, kept := 0, 0
	for _, row := range c.result.rows {
		for i, v := range row {
			if !v.cut() {
				continue
			}
			count++
			kept = max(kept, v.kept)
			if !slices.Contains(columns, i) {
				columns = append(columns, i)
			}
		}
	}
	if count == 0 {
		return
	}
	slices.Sort(columns)
	var names []string
	for _, i := range columns {
		names = append(names, c.result.Columns[i])
	}
	noun := "cells"
	if count == 1 {
		noun = "cell"
	}
	expr := source(c.sql, c.result.Columns, columns[0])
	// Cut for the response size, not for max_cell_chars.
	forSize := c.opts.CellChars == 0 || kept < c.opts.CellChars
	var msg string
	var ways []string
	switch {
	case c.rowCap > 0 && c.rowCap == kept:
		msg = fmt.Sprintf("The first row alone exceeded max_bytes, so its cells were cut to %d chars (column %s).", kept, strings.Join(names, ", "))
	default:
		msg = fmt.Sprintf("%d %s cut to %d chars in column %s; each ends …[+N chars].", count, noun, kept, strings.Join(names, ", "))
	}
	if forSize && c.opts.Bytes < MaxBytes {
		ways = append(ways, fmt.Sprintf("raise max_bytes (up to %d)", MaxBytes))
	}
	if expr != "" {
		ways = append(ways, fmt.Sprintf("read on by selecting %s in place of column %s", rest(expr, kept), names[0]))
	}
	switch {
	case !forSize:
		ways = append(ways, "raise max_cell_chars (0 = whole cell)")
	case expr == "" && c.opts.Bytes >= MaxBytes:
		ways = append(ways, fmt.Sprintf("select the value in pieces with substr(value, start, %d)", max(kept, 1)))
	}
	c.result.TruncatedCell = msg + " To see the rest, " + strings.Join(ways, ", or ") + "."
}
