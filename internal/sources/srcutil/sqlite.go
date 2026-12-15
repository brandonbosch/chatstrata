package srcutil

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"

	_ "github.com/mattn/go-sqlite3" // SQLite driver for database-backed sources
)

// OpenSQLite opens a source's SQLite database read-only, so collecting can
// never change the live store.
func OpenSQLite(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return nil, err
	}
	if err := db.PingContext(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// Row is a database row as an ordered JSON object, so a row serializes
// with its columns in table order, as Python's dict(row) does. BLOB columns
// are dropped, as they aren't JSON.
type Row struct {
	cols []string
	vals []any
}

// Get returns a column's value, or nil when the row has no such column.
func (r Row) Get(col string) any {
	for i, c := range r.cols {
		if c == col {
			return r.vals[i]
		}
	}
	return nil
}

func (r Row) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, c := range r.cols {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(c)
		v, err := json.Marshal(r.vals[i])
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// Fingerprint is a short hash of the row's columns and values, used as the
// session part of a version token without serializing the row.
func (r Row) Fingerprint() string {
	h := sha256.New()
	for i, c := range r.cols {
		h.Write([]byte(c))
		h.Write([]byte{0})
		_, _ = fmt.Fprintf(h, "%T:%v\x00", r.vals[i], r.vals[i])
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

// QuerySessionVersions maps the session_id and version columns of a query's
// rows to version strings. Sources define the aggregate expression.
func QuerySessionVersions(ctx context.Context, db *sql.DB, query string) (map[string]string, error) {
	rows, err := QueryRows(ctx, db, query)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		out[fmt.Sprint(r.Get("session_id"))] = fmt.Sprint(r.Get("version"))
	}
	return out, nil
}

// QueryRows runs a query and returns its rows.
func QueryRows(ctx context.Context, db *sql.DB, query string, args ...any) ([]Row, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []Row
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		r := Row{}
		for i, v := range vals {
			if _, blob := v.([]byte); blob {
				continue
			}
			r.cols = append(r.cols, cols[i])
			r.vals = append(r.vals, v)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read rows: %w", err)
	}
	return out, nil
}
