// Package migrations holds the archive schema. Never renumber existing
// migrations.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
