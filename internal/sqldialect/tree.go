package sqldialect

import "strings"

// node is a token or a bracketed span of tokens. Rewrites replace runs of
// sibling nodes with a kExpr node that keeps the operands as its kids.
type node struct {
	token
	up          string // text in upper case, for words
	kids        []*node
	close       string // ")", "]" or "END"
	closePre    string
	class       class
	agg         bool  // built by a rewrite that introduced an aggregate
	left, right *node // operands of a timestamp subtraction
}

const maxDepth = 200

func parse(toks []token) ([]*node, *Error) {
	root := &node{}
	stack := []*node{root}
	for i, t := range toks {
		n := &node{token: t}
		if t.kind == kWord {
			n.up = strings.ToUpper(t.text)
		}
		top := stack[len(stack)-1]
		switch {
		case t.text == "(" || t.text == "[" || n.up == "CASE":
			n.kind, n.close = kGroup, ")"
			if t.text == "[" {
				n.close = "]"
			}
			if n.up == "CASE" {
				n.kind, n.close = kCase, "END"
			}
			top.kids = append(top.kids, n)
			if stack = append(stack, n); len(stack) > maxDepth {
				return nil, fail("the statement is nested too deeply", "simplify it")
			}
		case t.text == ")" || t.text == "]" || n.up == "END" && top.kind == kCase:
			if len(stack) == 1 || !strings.EqualFold(t.text, top.close) {
				return nil, fail("unbalanced "+t.text, "check the parentheses, brackets and CASE ... END")
			}
			top.close, top.closePre, top.end = t.text, t.pre, t.end
			stack = stack[:len(stack)-1]
		case t.text == "{" || t.text == "}":
			return nil, fail("struct and map literals {...} are not supported",
				"build JSON with json_object('key', value, ...)")
		case t.text == ";":
			if len(stack) > 1 {
				return nil, fail("unbalanced parentheses before ;", "close them")
			}
			for _, rest := range toks[i+1:] {
				if rest.text != ";" {
					return nil, fail("only one statement per query", "send each statement separately")
				}
			}
			return root.kids, nil
		default:
			top.kids = append(top.kids, n)
		}
	}
	if len(stack) > 1 {
		return nil, fail("missing "+stack[len(stack)-1].close, "close every parenthesis, bracket and CASE")
	}
	return root.kids, nil
}

func (n *node) write(b *strings.Builder) {
	b.WriteString(n.pre)
	b.WriteString(n.text)
	// A CASE keyword must not run into the next word.
	for _, k := range n.kids {
		k.write(b)
	}
	b.WriteString(n.closePre)
	b.WriteString(n.close)
}

func render(seq []*node) string {
	var b strings.Builder
	for i, n := range seq {
		mark := b.Len()
		n.write(&b)
		// A rewrite can drop whitespace; keep words from running together.
		if i > 0 && mark > 0 && b.Len() > mark {
			s := b.String()
			if wordByte(s[mark-1]) && wordByte(s[mark]) {
				b.Reset()
				b.WriteString(s[:mark] + " " + s[mark:])
			}
		}
	}
	return b.String()
}

func wordByte(c byte) bool {
	return c == '_' || c >= 0x80 || isDigit(c) || c|0x20 >= 'a' && c|0x20 <= 'z'
}

// compact renders nodes without their leading whitespace.
func compact(seq []*node) string { return strings.TrimSpace(render(seq)) }

func raw(text string) *node {
	n := &node{token: token{kind: kExpr, text: text, pos: -1, end: -1}}
	return n
}

// build makes one expression node from text and operand parts (string,
// *node or []*node). Operand whitespace is dropped; the template spaces itself.
func build(c class, parts ...any) *node {
	e := &node{token: token{kind: kExpr, pos: -1, end: -1}, class: c}
	add := func(seq []*node) {
		if len(seq) == 0 {
			return
		}
		first := *seq[0]
		first.pre = ""
		e.kids = append(e.kids, &first)
		e.kids = append(e.kids, seq[1:]...)
		for _, n := range seq {
			if e.pos < 0 || n.pos >= 0 && n.pos < e.pos {
				e.pos = n.pos
			}
			e.end = max(e.end, n.end)
		}
	}
	for _, p := range parts {
		switch v := p.(type) {
		case string:
			e.kids = append(e.kids, raw(v))
		case *node:
			add([]*node{v})
		case []*node:
			add(v)
		}
	}
	return e
}

// replace swaps seq[from:to] for e, which takes over the leading whitespace and
// the source span of the replaced nodes.
func replace(seq []*node, from, to int, e *node) []*node {
	e.pre = seq[from].pre
	for _, n := range seq[from:to] {
		if n.pos >= 0 && (e.pos < 0 || n.pos < e.pos) {
			e.pos = n.pos
		}
		e.end = max(e.end, n.end)
	}
	out := append(seq[:from:from], e)
	return append(out, seq[to:]...)
}

func (n *node) is(words ...string) bool {
	if n.kind != kWord {
		return false
	}
	for _, w := range words {
		if n.up == w {
			return true
		}
	}
	return false
}

func (n *node) op(ops ...string) bool {
	if n.kind != kOp {
		return false
	}
	for _, o := range ops {
		if n.text == o {
			return true
		}
	}
	return false
}

func (n *node) punct(p string) bool { return n.kind == kPunct && n.text == p }
func (n *node) paren() bool         { return n.kind == kGroup && n.text == "(" }
func (n *node) bracket() bool       { return n.kind == kGroup && n.text == "[" }

func at(seq []*node, i int) *node {
	if i < 0 || i >= len(seq) {
		return &node{token: token{kind: kPunct}}
	}
	return seq[i]
}

// split cuts a sequence at its top-level commas.
func split(seq []*node) [][]*node {
	if len(seq) == 0 {
		return nil
	}
	var out [][]*node
	start := 0
	for i, n := range seq {
		if n.punct(",") {
			out = append(out, seq[start:i])
			start = i + 1
		}
	}
	return append(out, seq[start:])
}
