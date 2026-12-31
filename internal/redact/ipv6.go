package redact

import (
	"net/netip"
	"strings"
)

// detectIPv6 validates each run of hex digits and colons the pattern finds.
// The run alone is not enough: `created_at::date` contains the valid address
// `::da`. A candidate glued to an identifier is therefore only an address when
// it has at least three groups; a short one standing alone is still redacted.
func detectIPv6(text string, mapped [][]int) []Finding {
	var out []Finding
	for _, loc := range ipv6Pattern.FindAllStringIndex(text, -1) {
		if insideAny(loc, mapped) {
			continue
		}
		start, end, addr, groups := parseIPv6Candidate(text, loc[0], loc[1])
		if !addr.Is6() || trivialIP(addr) {
			continue
		}
		if groups < 3 && gluedToIdentifier(text, start, end) {
			continue
		}
		out = append(out, Finding{Start: start, End: end, RuleID: "pii-ip", Category: "IP", priority: 60})
	}
	return out
}

// parseIPv6Candidate separates punctuation from the address in text[start:end]
// and counts its hex groups. The address is the zero Addr if none parses.
func parseIPv6Candidate(text string, start, end int) (int, int, netip.Addr, int) {
	// The colon of a label such as "ip:2001:db8::1" is not part of it.
	if strings.HasPrefix(text[start:end], ":") && !strings.HasPrefix(text[start:end], "::") {
		start++
	}
	host, _, zoned := strings.Cut(text[start:end], "%")
	groups := len(strings.FieldsFunc(host, func(r rune) bool { return r == ':' }))
	// A final "::" belongs to a prefix such as 2001:db8::/32. After a single
	// group and without a length it is more likely code, as in `a::{b}`.
	cidr := end+1 < len(text) && text[end] == '/' && text[end+1] >= '0' && text[end+1] <= '9'
	if !zoned && strings.HasSuffix(host, "::") && (groups >= 2 || cidr) {
		if addr, err := netip.ParseAddr(host); err == nil {
			return start, end, addr, groups
		}
	}
	if trimmed := strings.TrimRight(text[start:end], ":"); trimmed != "" {
		end = start + len(trimmed)
	}
	host, _, _ = strings.Cut(text[start:end], "%")
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return start, end, netip.Addr{}, groups
	}
	return start, end, addr, groups
}

// gluedToIdentifier reports whether a letter, digit or underscore touches the
// span, directly or through a following "::". Only ASCII counts, so an address
// inside unspaced non-Latin prose is still found.
func gluedToIdentifier(text string, start, end int) bool {
	if start > 0 && isWordByte(text[start-1]) && !endsEscape(text[:start]) {
		return true
	}
	rest := strings.TrimPrefix(text[end:], "::")
	return rest != "" && isWordByte(rest[0])
}

// endsEscape reports whether s ends in a literal \n, \r or \t, as found in
// JSON that was not decoded before scanning.
func endsEscape(s string) bool {
	return len(s) >= 2 && s[len(s)-2] == '\\' && strings.IndexByte("nrt", s[len(s)-1]) >= 0
}
