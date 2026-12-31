package sqldialect

import "strings"

func mixedZones(text string) *Error {
	return fail("this mixes a wall time in a named zone with a UTC timestamp: "+text,
		"apply the same AT TIME ZONE to both sides, or compare the timestamp column itself with a UTC value")
}

// instant reports whether the operand is certainly an archive timestamp: a
// point in time, which AT TIME ZONE turns into the wall time of a zone. Applied
// to a value without a zone, the same operator converts the other way.
func (t *translator) instant(seq []*node) bool {
	switch {
	case len(seq) == 1 && seq[0].paren():
		return t.instant(seq[0].kids)
	case len(seq) == 1 && seq[0].kind == kExpr:
		return compact(seq) == nowSQL
	case len(seq) == 2 && seq[0].is("MAX", "MIN", "ANY_VALUE", "COALESCE") && seq[1].paren():
		args := split(seq[1].kids)
		for _, a := range args {
			if !t.instant(a) {
				return false
			}
		}
		return len(args) > 0
	case len(seq) != 1 && (len(seq) != 3 || !seq[1].punct(".")):
		return false
	}
	last := seq[len(seq)-1]
	name := strings.ToLower(strings.Trim(last.text, "\"`"))
	_, aliased := t.aliases[name]
	return isName(last) && tsColumns[name] && !aliased
}

func (t *translator) atZone(x, zone []*node) (*node, *Error) {
	if !t.instant(x) {
		z := t.original(zone)
		return nil, fail("AT TIME ZONE is translated only for an archive timestamp such as created_at or max(ended_at), not "+t.original(x),
			"apply it once, directly to the column: created_at AT TIME ZONE "+z+
				"; to go the other way, write the offset in the time, for example TIMESTAMP '2026-01-31T09:00:00-08:00'")
	}
	return build(cLocal, "at_time_zone(", x, ", ", zone, ")"), nil
}

// zones translates ts AT TIME ZONE 'name'.
func (t *translator) zones(seq []*node) ([]*node, *Error) {
	for i := 0; i < len(seq); i++ {
		if !seq[i].is("AT") || !at(seq, i+1).is("TIME") || !at(seq, i+2).is("ZONE") {
			continue
		}
		from, to := primaryStart(seq, i-1), primaryEnd(seq, i+3)
		if from < 0 || to < 0 {
			return nil, fail("AT TIME ZONE needs a timestamp and a zone name", "write created_at AT TIME ZONE 'America/Los_Angeles'")
		}
		e, err := t.atZone(seq[from:i], seq[i+3:to])
		if err != nil {
			return nil, err
		}
		seq = replace(seq, from, to, e)
		i = from
	}
	return seq, nil
}

// timezoneCall translates timezone('name', ts).
func timezoneCall(c *callSite) ([]*node, *Error) {
	if len(c.args) != 2 {
		return nil, fail("timezone() takes a zone and a timestamp", "write timezone('America/Los_Angeles', created_at)")
	}
	e, err := c.t.atZone(c.args[1], c.args[0])
	if err != nil {
		return nil, err
	}
	return replace(c.seq, c.i, c.end, e), nil
}
