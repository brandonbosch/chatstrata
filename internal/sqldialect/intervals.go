package sqldialect

import (
	"strconv"
	"strings"
)

type span struct{ n, unit string }

var units = map[string]string{}

func init() {
	for unit, names := range map[string]string{
		"year": "year years yr yrs y", "month": "month months mon mons", "week": "week weeks w",
		"day": "day days d", "hour": "hour hours hr hrs h", "minute": "minute minutes min mins",
		"second": "second seconds sec secs s", "millisecond": "millisecond milliseconds ms",
		"microsecond": "microsecond microseconds us",
	} {
		for _, name := range strings.Fields(names) {
			units[name] = unit
		}
	}
}

const intervalForms = "write INTERVAL '7 days', INTERVAL 7 DAY or ts_add(timestamp, -7, 'day')"

// interval reads the INTERVAL at seq[i] and returns its parts and the offset
// after it.
func interval(seq []*node, i int) ([]span, int, *Error) {
	v := at(seq, i+1)
	bad := fail("unsupported INTERVAL form", intervalForms)
	var parts []span
	switch {
	case v.kind == kString:
		fields := strings.Fields(unquote(v.text))
		if len(fields) == 1 { // INTERVAL '7' DAY
			if unit := units[strings.ToLower(at(seq, i+2).text)]; unit != "" {
				if _, err := strconv.ParseFloat(fields[0], 64); err == nil {
					return []span{{fields[0], unit}}, i + 3, nil
				}
			}
		}
		if len(fields) == 0 || len(fields)%2 != 0 {
			return nil, 0, bad
		}
		for k := 0; k < len(fields); k += 2 {
			unit := units[strings.ToLower(fields[k+1])]
			if _, err := strconv.ParseFloat(fields[k], 64); err != nil || unit == "" {
				return nil, 0, bad
			}
			parts = append(parts, span{fields[k], unit})
		}
		return parts, i + 2, nil
	case v.kind == kNumber || v.paren():
		unit := units[strings.ToLower(at(seq, i+2).text)]
		if unit == "" {
			return nil, 0, bad
		}
		return []span{{compact(seq[i+1 : i+2]), unit}}, i + 3, nil
	}
	return nil, 0, bad
}

// addSpans applies an interval to a timestamp expression.
func (t *translator) addSpans(x []*node, parts []span, negate bool) *node {
	cl := cTS
	if t.classify(x) == cLocal {
		cl = cLocal
	}
	var e *node
	for _, p := range parts {
		n := p.n
		if negate {
			if strings.HasPrefix(n, "-") {
				n = n[1:]
			} else {
				n = "-" + n
			}
		}
		base := x
		if e != nil {
			base = []*node{e}
		}
		e = build(cl, "ts_add(", base, ", "+n+", '"+p.unit+"')")
	}
	return e
}

// endsOperand reports whether an operator after seq[i] is a binary one.
func endsOperand(seq []*node, i int) bool { return primaryStart(seq, i) >= 0 }

// chainStart extends the operand ending at seq[i] over *, / and %.
func chainStart(seq []*node, i int) int {
	s := primaryStart(seq, i)
	for s >= 2 && seq[s-1].op("*", "/", "%") {
		p := primaryStart(seq, s-2)
		if p < 0 {
			break
		}
		s = p
	}
	return s
}

func (t *translator) arithmetic(seq []*node) ([]*node, *Error) {
	for i := 0; i < len(seq); i++ {
		n := seq[i]
		var err *Error
		switch {
		case n.is("INTERVAL"):
			seq, err = t.leadingInterval(seq, i)
		case n.op("+", "-") && endsOperand(seq, i-1):
			seq, i, err = t.addSubtract(seq, i)
		case n.op("//", "**"):
			from := primaryStart(seq, i-1)
			if n.text == "//" {
				from = chainStart(seq, i-1)
			}
			to := primaryEnd(seq, i+1)
			if from < 0 || to < 0 {
				return nil, fail("cannot tell what "+n.text+" applies to", "use CAST(a AS INTEGER) / CAST(b AS INTEGER), or pow(a, b)")
			}
			var e *node
			if n.text == "**" {
				e = build(cReal, "pow(", seq[from:i], ", ", seq[i+1:to], ")")
			} else {
				e = build(cUnknown, "(CAST(", seq[from:i], " AS INTEGER) / CAST(", seq[i+1:to], " AS INTEGER))")
			}
			seq = replace(seq, from, to, e)
			i = from
		case n.op("/"):
			t.divisionNote(seq, i)
		case n.op("%") && (t.classify(operandBefore(seq, i)) == cReal || t.classify(operandAfter(seq, i)) == cReal):
			return nil, fail("% converts both sides to integers in SQLite", "use mod(a, b)")
		case n.op("^"):
			return nil, fail("^ is not an operator in SQLite", "use pow(base, exponent)")
		}
		if err != nil {
			return nil, err
		}
	}
	return seq, nil
}

func operandBefore(seq []*node, i int) []*node {
	if s := primaryStart(seq, i-1); s >= 0 {
		return seq[s:i]
	}
	return nil
}

func operandAfter(seq []*node, i int) []*node {
	if e := primaryEnd(seq, i+1); e >= 0 {
		return seq[i+1 : e]
	}
	return nil
}

// leadingInterval handles INTERVAL ... + timestamp, and rejects an interval
// that is not added to anything.
func (t *translator) leadingInterval(seq []*node, i int) ([]*node, *Error) {
	parts, end, err := interval(seq, i)
	if err != nil {
		return nil, err
	}
	// date_add(ts, INTERVAL ...) reads the interval itself.
	if at(seq, i-1).punct(",") && end == len(seq) {
		return seq, nil
	}
	if at(seq, end).op("+") {
		if to := primaryEnd(seq, end+1); to > 0 {
			return replace(seq, i, to, t.addSpans(seq[end+1:to], parts, false)), nil
		}
	}
	if prev := at(seq, i-1); isComparison(prev) && at(seq, i-2).class == cTSDiff {
		d := at(seq, i-2)
		a, b := t.original([]*node{d.left}), t.original([]*node{d.right})
		return nil, fail("a timestamp difference cannot be compared with an INTERVAL",
			"write "+a+" "+prev.text+" ts_add("+b+", n, 'day'), or date_diff('second', "+b+", "+a+") "+prev.text+" seconds")
	}
	return nil, fail("an INTERVAL can only be added to or subtracted from a date or timestamp", intervalForms)
}

// addSubtract translates + and - on dates and timestamps, which SQLite would
// silently compute on the leading year.
func (t *translator) addSubtract(seq []*node, i int) ([]*node, int, *Error) {
	minus := seq[i].text == "-"
	from := primaryStart(seq, i-1)
	if at(seq, i+1).is("INTERVAL") {
		parts, end, err := interval(seq, i+1)
		if err != nil {
			return nil, 0, err
		}
		return replace(seq, from, end, t.addSpans(seq[from:i], parts, minus)), from, nil
	}
	to := primaryEnd(seq, i+1)
	if to < 0 {
		return seq, i, nil
	}
	lhs, rhs := seq[from:i], seq[i+1:to]
	l, r := t.classify(lhs), t.classify(rhs)
	isTime := func(c class) bool { return c == cTS || c == cDate || c == cLocal }
	var e *node
	switch {
	case !isTime(l) && !isTime(r):
		return seq, i, nil
	case minus && (l == cLocal && r == cTS || l == cTS && r == cLocal):
		return nil, 0, mixedZones(t.original(seq[from:to]))
	case minus && l == cDate && r == cDate:
		e = build(cUnknown, "date_diff('day', ", rhs, ", ", lhs, ")")
	case minus && isTime(l) && (isTime(r) || len(rhs) == 1 && rhs[0].kind == kString):
		e = build(cTSDiff, lhs, " - ", rhs)
		e.left, e.right = build(cUnknown, lhs), build(cUnknown, rhs)
	case l == cDate && len(rhs) == 1 && rhs[0].kind == kNumber:
		e = build(cDate, "date(", lhs, ", '"+seq[i].text+rhs[0].text+" days')")
	default:
		return nil, 0, fail("SQLite cannot add or subtract a number and a date or timestamp: "+t.original(seq[from:to]),
			"write "+compact(lhs)+" "+seq[i].text+" INTERVAL '"+compact(rhs)+" days', or ts_add(timestamp, n, 'day')")
	}
	return replace(seq, from, to, e), from, nil
}

// divisionNote warns about integer division unless something makes it real.
func (t *translator) divisionNote(seq []*node, i int) {
	from, to := chainStart(seq, i-1), primaryEnd(seq, i+1)
	if from < 0 || to < 0 {
		return
	}
	for k := from; k < to; k++ {
		if seq[k].op("*", "/", "%") {
			continue
		}
		if seq[k].class == cReal || t.classify(seq[k:k+1]) == cReal {
			return
		}
		if at(seq, k+1).paren() && t.classify(seq[k:k+2]) == cReal {
			return
		}
		if seq[k].paren() && hasReal(seq[k].kids) {
			return
		}
	}
	t.note("`/` between integers truncates in SQLite (1/2 = 0); multiply one side by 1.0 for a fraction")
}

func hasReal(seq []*node) bool {
	for _, n := range seq {
		if n.class == cReal || n.kind == kNumber && strings.Contains(n.text, ".") || n.is("AVG", "TOTAL", "JULIANDAY", "REAL") || hasReal(n.kids) {
			return true
		}
	}
	return false
}

// leftoverIntervals rejects timestamp subtractions that epoch() did not use.
func (t *translator) leftoverIntervals(seq []*node) *Error {
	for _, n := range seq {
		if n.class == cTSDiff {
			a, b := t.original([]*node{n.left}), t.original([]*node{n.right})
			return fail("subtracting timestamps gives no interval in SQLite: "+a+" - "+b,
				"write date_diff('second', "+b+", "+a+") (or 'minute', 'hour', 'day'), or epoch("+a+") - epoch("+b+") for fractional seconds")
		}
		if err := t.leftoverIntervals(n.kids); err != nil {
			return err
		}
	}
	return nil
}
