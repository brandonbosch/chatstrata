package store

import (
	"fmt"
	"strings"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

// maxValueBytes bounds one string or blob a restricted connection builds.
const maxValueBytes = 128 << 20

// describingPragmas only report on the schema. data_version is one FTS5 reads
// for itself.
var describingPragmas = map[string]bool{
	"data_version": true, "table_info": true, "table_xinfo": true, "table_list": true,
	"index_list": true, "index_info": true, "foreign_key_list": true,
	"function_list": true, "collation_list": true, "database_list": true,
}

// Restrict confines a read-only store to selecting from the archive, for SQL
// that comes from outside: no other files, no settings, no writes.
func (s *Store) Restrict() error {
	err := s.conn.Raw(func(dc any) error {
		c := dc.(driver.Conn).Raw()
		c.Limit(sqlite3.LIMIT_ATTACHED, 0)
		c.Limit(sqlite3.LIMIT_LENGTH, maxValueBytes)
		return c.SetAuthorizer(func(action sqlite3.AuthorizerActionCode, a3, a4, _, _ string) sqlite3.AuthorizerReturnCode {
			switch action {
			case sqlite3.AUTH_SELECT, sqlite3.AUTH_READ, sqlite3.AUTH_RECURSIVE:
				return sqlite3.AUTH_OK
			case sqlite3.AUTH_FUNCTION:
				if !strings.EqualFold(a4, "load_extension") {
					return sqlite3.AUTH_OK
				}
			case sqlite3.AUTH_PRAGMA:
				if describingPragmas[strings.ToLower(a3)] {
					return sqlite3.AUTH_OK
				}
			}
			return sqlite3.AUTH_DENY
		})
	})
	if err != nil {
		return fmt.Errorf("restrict %s: %w", s.Path, err)
	}
	return nil
}
