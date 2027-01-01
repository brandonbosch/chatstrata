package sqldialect

import "strings"

const supportedTypes = "cast to INTEGER, DOUBLE, DECIMAL(p,s), VARCHAR, DATE, TIME, TIMESTAMP, BOOLEAN or JSON"

// typeName reads the type starting at seq[i]: its lower-case name, its
// modifier group and the offset after it.
func typeName(seq []*node, i int) (name string, mod *node, end int) {
	n := at(seq, i)
	if n.kind != kWord && n.kind != kQuoted {
		return "", nil, i
	}
	name, end = strings.ToLower(n.text), i+1
	switch {
	case name == "double" && at(seq, end).is("PRECISION"), name == "character" && at(seq, end).is("VARYING"):
		end++
	case name == "timestamp" && at(seq, end).is("WITH", "WITHOUT") && at(seq, end+1).is("TIME") && at(seq, end+2).is("ZONE"):
		end += 3
	}
	if at(seq, end).paren() {
		mod = seq[end]
		end++
	}
	for at(seq, end).bracket() {
		name += "[]"
		end++
	}
	return name, mod, end
}

func (t *translator) casts(seq []*node) ([]*node, *Error) {
	for i := 0; i < len(seq); i++ {
		if !seq[i].op("::") {
			continue
		}
		from := primaryStart(seq, i-1)
		name, mod, end := typeName(seq, i+1)
		if from < 0 || name == "" {
			return nil, fail("cannot tell what :: applies to", "write CAST(expression AS type)")
		}
		e, err := t.cast(seq[from:i], name, mod, castShort)
		if err != nil {
			return nil, err
		}
		if name == "interval" {
			// Keep INTERVAL visible to the arithmetic around it.
			e.kids[1].pre = " "
			e.kids[0] = word("INTERVAL")
			e.kids[0].pre = seq[from].pre
			seq = append(seq[:from:from], append(e.kids, seq[end:]...)...)
		} else {
			seq = replace(seq, from, end, e)
		}
		i = from
	}
	return seq, nil
}

type castForm uint8

const (
	castShort castForm = iota // x::type
	castFull                  // CAST(x AS type)
	castTry                   // TRY_CAST(x AS type)
)

var (
	intTypes  = set("int integer bigint smallint tinyint hugeint int2 int4 int8 int16 int32 int64 int128 uinteger ubigint usmallint utinyint uhugeint long short signed")
	realTypes = set("float double real float4 float8 numeric decimal dec")
	textTypes = set("varchar text string char bpchar character nvarchar clob name")
)

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// cast translates one conversion. CAST(x AS INTEGER) and CAST(x AS REAL) keep
// SQLite's meaning; the PostgreSQL and DuckDB spellings get theirs (rounding
// to integers, errors on text that isn't a number).
func (t *translator) cast(x []*node, typ string, mod *node, form castForm) (*node, *Error) {
	fn := func(c class, name string) *node {
		if form == castTry {
			name = "try_" + name
		}
		return build(c, name+"(", x, ")")
	}
	switch {
	case strings.HasSuffix(typ, "[]") || typ == "struct" || typ == "map" || typ == "list" || typ == "array":
		return nil, fail("array and struct types don't exist here: "+typ, "keep lists as JSON and read them with json_each(value)")
	case intTypes[typ]:
		if form == castFull && (typ == "int" || typ == "integer") {
			return build(cUnknown, "CAST(", x, " AS INTEGER)"), nil
		}
		return fn(cUnknown, "to_int"), nil
	case realTypes[typ]:
		var e *node
		if form == castFull {
			e = build(cReal, "CAST(", x, " AS REAL)")
		} else {
			e = fn(cReal, "to_real")
		}
		if typ == "decimal" || typ == "numeric" || typ == "dec" {
			scale := "3" // DuckDB's default scale
			if mod != nil {
				scale = "0"
				if a := split(mod.kids); len(a) == 2 {
					scale = compact(a[1])
				}
			}
			return build(cReal, "round(", e, ", "+scale+")"), nil
		}
		return e, nil
	case textTypes[typ]:
		c := cUnknown
		if got := t.classify(x); got == cJSONText || got == cWrapText {
			c = cWrapText
		} else if got == cList || got == cTS || got == cDate {
			c = got
		}
		return build(c, "CAST(", x, " AS TEXT)"), nil
	case typ == "blob" && form == castFull:
		return build(cUnknown, "CAST(", x, " AS BLOB)"), nil
	case typ == "time":
		return fn(cTime, "to_time"), nil
	case typ == "date":
		return build(cDate, "date(", x, ")"), nil
	case typ == "timestamp" || typ == "timestamptz" || typ == "datetime":
		return fn(cTS, "to_ts"), nil
	case typ == "boolean" || typ == "bool" || typ == "logical":
		return fn(cUnknown, "to_bool"), nil
	case typ == "json" || typ == "jsonb":
		if len(x) > 0 {
			switch strings.ToLower(x[len(x)-1].text) {
			case "payload", "metadata", "input":
				return build(cUnknown, x), nil
			}
		}
		return build(cUnknown, "json(", x, ")"), nil
	case typ == "interval":
		if len(x) == 1 && x[0].kind == kString {
			return build(cUnknown, "INTERVAL ", x), nil
		}
		return nil, fail("::interval needs a literal", "write ts_add(timestamp, n, 'day') with a number n")
	}
	return nil, fail("unsupported type "+typ, supportedTypes)
}

// castCall translates CAST(x AS type) and TRY_CAST(x AS type).
func (t *translator) castCall(args *node, form castForm) (*node, *Error) {
	for i := len(args.kids) - 2; i > 0; i-- {
		if args.kids[i].is("AS") {
			name, mod, end := typeName(args.kids, i+1)
			if name == "" || end != len(args.kids) {
				break
			}
			return t.cast(args.kids[:i], name, mod, form)
		}
	}
	return nil, fail("malformed CAST", "write CAST(expression AS type)")
}
