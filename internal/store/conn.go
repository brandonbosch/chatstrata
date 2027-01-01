package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/fts5"

	"github.com/brandonbosch/chatstrata/v2/internal/sqlfunc"
)

// writerMemory caps what one writing connection may allocate. It is far above
// what projection needs, so only a runaway statement reaches it. Readers keep
// the driver's 256 MB cap.
const writerMemory = 1 << 30

// connect opens one connection to the database at path, with the functions and
// search tokenizer every connection needs, and applies pragmas to it.
func connect(ctx context.Context, path string, params url.Values, pragmas ...string) (*sql.DB, *sql.Conn, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, err
	}
	if abs = filepath.ToSlash(abs); !strings.HasPrefix(abs, "/") {
		abs = "/" + abs // a Windows drive letter
	}
	if params == nil {
		params = url.Values{}
	}
	// Any time.Time bound without FormatTime is written in the stored form if
	// it is UTC, and rejected by the schema's CHECK constraints if it isn't.
	params.Set("_timefmt", boundTimeLayout)
	dsn := url.URL{Scheme: "file", Path: abs, RawQuery: params.Encode()}
	db, err := driver.Open(dsn.String(), func(c *sqlite3.Conn) error {
		if err := fts5.Register(c); err != nil {
			return err
		}
		return sqlfunc.Register(c)
	})
	if err != nil {
		return nil, nil, fmt.Errorf("open %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, nil, fmt.Errorf("open %s: %w", path, err)
	}
	for _, p := range pragmas {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA "+p); err != nil {
			_ = conn.Close()
			_ = db.Close()
			return nil, nil, fmt.Errorf("open %s: PRAGMA %s: %w", path, p, err)
		}
	}
	return db, conn, nil
}

func withWriterMemory(ctx context.Context) context.Context {
	return sqlite3.WithMaxMemory(ctx, writerMemory)
}
