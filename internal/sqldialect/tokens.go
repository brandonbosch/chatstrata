package sqldialect

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type kind uint8

const (
	kWord   kind = iota // bare identifier or keyword
	kQuoted             // "x" or `x`
	kString             // 'x'
	kNumber
	kBlob
	kParam
	kOp
	kPunct // ( ) [ ] { } , ; .
	// Tree nodes that are not tokens.
	kGroup // ( ... ) or [ ... ]
	kCase  // CASE ... END
	kExpr  // built by a rewrite from kids
)

type token struct {
	kind     kind
	text     string
	pre      string // whitespace before the token; comments become a space
	pos, end int    // byte offsets in the statement
}

var operators = []string{
	"!~~*", "->>", "!~~", "~~*", "!~*", "::", "->", "||", "<=", ">=", "<>", "!=", "==",
	"~~", "~*", "!~", "//", "**", ":=", "<<", ">>", "&&",
	"=", "<", ">", "+", "-", "*", "/", "%", "&", "|", "^", "!", "~", ":",
}

func isWordStart(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func isWordPart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)
}
func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// quotedEnd returns the offset after the closing quote of the literal that
// starts at i, treating a doubled quote as an escape, or -1.
func quotedEnd(s string, i int, quote byte, backslash bool) int {
	for j := i + 1; j < len(s); j++ {
		switch {
		case backslash && s[j] == '\\':
			j++
		case s[j] != quote:
		case j+1 < len(s) && s[j+1] == quote:
			j++
		default:
			return j + 1
		}
	}
	return -1
}

// commentEnd returns the offset after the comment starting at i; i when there
// is none, and -1 when a block comment (which nests, as in DuckDB) is open.
func commentEnd(s string, i int) int {
	if strings.HasPrefix(s[i:], "--") {
		if n := strings.IndexByte(s[i:], '\n'); n >= 0 {
			return i + n
		}
		return len(s)
	}
	if !strings.HasPrefix(s[i:], "/*") {
		return i
	}
	depth := 0
	for j := i; j+1 < len(s); j++ {
		switch s[j : j+2] {
		case "/*":
			depth++
			j++
		case "*/":
			depth--
			j++
			if depth == 0 {
				return j + 1
			}
		}
	}
	return -1
}

// maxStatement bounds the work of translating; real queries are a few KB.
const maxStatement = 100_000

func lex(s string) ([]token, *Error) {
	if len(s) > maxStatement {
		return nil, fail("the statement is longer than 100,000 bytes", "filter in SQL instead of listing values, or join a subquery")
	}
	if strings.IndexByte(s, 0) >= 0 {
		return nil, fail("the statement contains a NUL byte", "remove it")
	}
	if !utf8.ValidString(s) {
		return nil, fail("the statement is not valid UTF-8", "send UTF-8 text")
	}
	var out []token
	var pre strings.Builder
	for i := 0; i < len(s); {
		switch s[i] {
		case ' ', '\t', '\n', '\r', '\f':
			pre.WriteByte(s[i])
			i++
			continue
		}
		if end := commentEnd(s, i); end != i {
			if end < 0 {
				return nil, fail("unterminated comment", "close it with */")
			}
			pre.WriteByte(' ')
			i = end
			continue
		}
		t, err := lexToken(s, i)
		if err != nil {
			return nil, err
		}
		t.pre, t.pos = pre.String(), i
		pre.Reset()
		i = t.end
		out = append(out, t)
	}
	return out, nil
}

func lexToken(s string, i int) (token, *Error) {
	c := s[i]
	span := func(k kind, end int) (token, *Error) {
		if end < 0 {
			return token{}, fail("unterminated string or quoted name starting at "+clip(s[i:]),
				"close the quote; write a quote inside a string by doubling it: 'it''s'")
		}
		return token{kind: k, text: s[i:end], end: end}, nil
	}
	switch {
	case c == '\'':
		return span(kString, quotedEnd(s, i, '\'', false))
	case c == '"' || c == '`':
		return span(kQuoted, quotedEnd(s, i, c, false))
	case (c == 'e' || c == 'E') && i+1 < len(s) && s[i+1] == '\'':
		end := quotedEnd(s, i+1, '\'', true)
		t, err := span(kString, end)
		if err == nil {
			t.text, err = escapeString(s[i+2 : end-1])
		}
		return t, err
	case (c == 'x' || c == 'X') && i+1 < len(s) && s[i+1] == '\'':
		return span(kBlob, quotedEnd(s, i+1, '\'', false))
	case c == '$':
		return lexDollar(s, i)
	case c == '?' || c == '@':
		return span(kParam, i+1)
	case isDigit(c) || c == '.' && i+1 < len(s) && isDigit(s[i+1]):
		return span(kNumber, numberEnd(s, i))
	case strings.IndexByte("()[]{},;.", c) >= 0:
		return span(kPunct, i+1)
	}
	if r, _ := utf8.DecodeRuneInString(s[i:]); isWordStart(r) {
		j := i
		for j < len(s) {
			r, n := utf8.DecodeRuneInString(s[j:])
			if !isWordPart(r) {
				break
			}
			j += n
		}
		return span(kWord, j)
	}
	for _, op := range operators {
		if strings.HasPrefix(s[i:], op) {
			return span(kOp, i+len(op))
		}
	}
	return token{}, fail("unexpected character "+clip(s[i:]), "put text values in single quotes")
}

func numberEnd(s string, i int) int {
	j := i
	for j < len(s) {
		c := s[j]
		switch {
		case isDigit(c) || c == '.' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j++
		case (c == '+' || c == '-') && (s[j-1] == 'e' || s[j-1] == 'E') && !strings.HasPrefix(s[i:], "0x"):
			j++
		default:
			return j
		}
	}
	return j
}

// lexDollar reads $tag$...$tag$ as an ordinary string literal, or a parameter.
func lexDollar(s string, i int) (token, *Error) {
	j := i + 1
	for j < len(s) && (s[j] == '_' || isDigit(s[j]) || s[j]|0x20 >= 'a' && s[j]|0x20 <= 'z') {
		j++
	}
	if j >= len(s) || s[j] != '$' || j > i+1 && isDigit(s[i+1]) {
		return token{kind: kParam, text: s[i:j], end: j}, nil
	}
	tag := s[i : j+1]
	n := strings.Index(s[j+1:], tag)
	if n < 0 {
		return token{}, fail("unterminated dollar-quoted string", "close it with "+tag)
	}
	return token{kind: kString, text: quote(s[j+1 : j+1+n]), end: j + 1 + n + len(tag)}, nil
}

// escapeString decodes the simple backslash escapes of an E'...' string.
func escapeString(body string) (string, *Error) {
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c == '\'' { // doubled quote
			i++
		}
		if c == '\\' && i+1 < len(body) {
			i++
			switch body[i] {
			case 'n':
				c = '\n'
			case 't':
				c = '\t'
			case 'r':
				c = '\r'
			case '\\', '\'', '"':
				c = body[i]
			default:
				return "", fail(`unsupported escape \`+string(body[i])+` in an E'...' string`,
					"write the character itself in a normal '...' string; backslashes need no escaping there")
			}
		}
		b.WriteByte(c)
	}
	return quote(b.String()), nil
}

// quote makes a SQL string literal.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// unquote returns the value of a string literal token.
func unquote(lit string) string { return strings.ReplaceAll(lit[1:len(lit)-1], "''", "'") }

func clip(s string) string {
	if len(s) <= 30 {
		return s
	}
	n := 30
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}
