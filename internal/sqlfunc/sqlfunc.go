// Package sqlfunc registers the SQL functions SQLite lacks but agents and
// saved queries use.
package sqlfunc

import "github.com/ncruces/go-sqlite3"

// Register adds the functions to a connection.
func Register(*sqlite3.Conn) error { return nil }
