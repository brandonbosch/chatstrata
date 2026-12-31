package sqldialect

import "strings"

// charFormats are PostgreSQL's to_char patterns, longest first.
var charFormats = []struct{ from, to string }{
	{"YYYY", "%Y"}, {"HH24", "%H"}, {"HH12", "%I"}, {"MONTH", "%B"}, {"DDD", "%j"}, {"DAY", "%A"}, {"MON", "%b"},
	{"YY", "%y"}, {"MM", "%m"}, {"DD", "%d"}, {"DY", "%a"}, {"HH", "%I"}, {"MI", "%M"}, {"SS", "%S"},
	{"US", "%f"}, {"MS", "%g"}, {"IW", "%V"}, {"AM", "%p"}, {"PM", "%p"},
}

// strftimeFormat converts a to_char pattern, or returns false.
func strftimeFormat(pattern string) (string, bool) {
	var b strings.Builder
	unpadded := false
next:
	for i := 0; i < len(pattern); {
		rest := strings.ToUpper(pattern[i:])
		if strings.HasPrefix(rest, "FM") {
			unpadded, i = true, i+2
			continue
		}
		for _, f := range charFormats {
			if strings.HasPrefix(rest, f.from) {
				to := f.to
				if unpadded {
					to, unpadded = "%-"+to[1:], false
				}
				b.WriteString(to)
				i += len(f.from)
				continue next
			}
		}
		if strings.IndexByte(" -/:.,_T", pattern[i]) < 0 {
			return "", false
		}
		b.WriteByte(pattern[i])
		i++
	}
	return b.String(), true
}

// toChar rejects to_char() with the strftime call that does the same.
func toChar(c *callSite) ([]*node, *Error) {
	msg := "to_char() is not supported: " + c.text()
	if len(c.args) == 2 && len(c.args[1]) == 1 && c.args[1][0].kind == kString {
		if format, ok := strftimeFormat(unquote(c.args[1][0].text)); ok {
			return nil, fail(msg, "write strftime("+c.t.original(c.args[0])+", "+quote(format)+")")
		}
	}
	return nil, fail(msg, "use strftime(timestamp, '%Y-%m-%d %H:%M:%S'); for numbers use printf('%.2f', x)")
}
