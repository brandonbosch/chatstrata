package sqldialect

import (
	"regexp"
	"strings"
	"time"
)

// canonicalLayout is the archive's fixed-width UTC timestamp text.
const canonicalLayout = "2006-01-02 15:04:05.000000Z"

var isoLiteral = regexp.MustCompile(`^\s*(\d{4}-\d\d-\d\d)(?:(?:[Tt]| +)(\d\d:\d\d)(:\d\d(?:\.\d+)?)?)?\s*([Zz]|[+-]\d\d(?::?\d\d)?)?\s*$`)

// canonicalTime parses an ISO date or time; zoned reports an explicit offset
// and dateOnly a value with no time of day.
func canonicalTime(s string) (canon string, zoned, dateOnly, ok bool) {
	m := isoLiteral.FindStringSubmatch(s)
	if m == nil {
		return "", false, false, false
	}
	clock, seconds, zone := m[2], m[3], m[4]
	dateOnly = clock == ""
	if dateOnly {
		clock = "00:00"
	}
	if seconds == "" {
		seconds = ":00"
	}
	zoned = zone != ""
	switch {
	case zone == "" || zone == "z" || zone == "Z":
		zone = "Z"
	case len(zone) == 3:
		zone += ":00"
	case len(zone) == 5:
		zone = zone[:3] + ":" + zone[3:]
	}
	v, err := time.Parse("2006-01-02T15:04:05.999999999Z07:00", m[1]+"T"+clock+seconds+zone)
	if err != nil {
		return "", false, false, false
	}
	return v.UTC().Format(canonicalLayout), zoned, dateOnly, true
}

// typedLiteral translates DATE '...' and TIMESTAMP '...'.
func typedLiteral(word, lit string) (*node, *Error) {
	canon, _, _, ok := canonicalTime(unquote(lit))
	if !ok {
		return nil, fail("not an ISO date or time: "+word+" "+lit, "write "+word+" '2026-01-31' or TIMESTAMP '2026-01-31 14:00:00'")
	}
	if word == "DATE" {
		return build(cDate, quote(canon[:10])), nil
	}
	return build(cTS, quote(canon)), nil
}

// againstTS rewrites the other side of a comparison with a timestamp so that
// comparing the two as text is comparing them as times. It returns the node
// that replaces other, or nil to leave it.
func (t *translator) againstTS(other []*node) *node {
	if len(other) == 1 && other[0].kind == kString {
		canon, zoned, _, ok := canonicalTime(unquote(other[0].text))
		if !ok {
			return nil
		}
		t.dateLiteral = t.dateLiteral || !zoned
		return build(cTS, quote(canon))
	}
	if t.classify(other) != cDate {
		return nil
	}
	if len(other) == 1 && other[0].class == cDate {
		if text := compact(other); strings.HasPrefix(text, "'") {
			t.dateLiteral = true
			return build(cTS, quote(unquote(text)+" 00:00:00.000000Z"))
		}
	}
	return build(cTS, "to_ts(", other, ")")
}
