package cli

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"github.com/brandonbosch/chatstrata/v2/internal/query"
)

// writeJSONRows writes an array of row objects, keys in column order.
func writeJSONRows(w io.Writer, cols []string, values [][]any) error {
	var b strings.Builder
	b.WriteString("[")
	for i, row := range values {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString("\n  {")
		for j, col := range cols {
			if j > 0 {
				b.WriteString(",")
			}
			key, _ := query.Marshal(col)
			val, err := query.Marshal(jsonValue(row[j]))
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(&b, "\n    %s: %s", key, val)
		}
		b.WriteString("\n  }")
	}
	if len(values) > 0 {
		b.WriteString("\n")
	}
	b.WriteString("]\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// jsonValue turns values JSON would encode badly into strings.
func jsonValue(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

// formatValue renders a cell the way Python's str() does.
func formatValue(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case float64:
		return pyFloat(x)
	case bool:
		if x {
			return "True"
		}
		return "False"
	case []byte:
		return string(x)
	}
	return fmt.Sprint(v)
}

// pyFloat formats like repr(float).
func pyFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "nan"
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	}
	if abs := math.Abs(f); abs != 0 && (abs < 1e-4 || abs >= 1e16) {
		return strconv.FormatFloat(f, 'e', -1, 64)
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}
