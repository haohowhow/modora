package migrations

import "embed"

// FS embeds all SQL migration files in lexicographical order.
//
//go:embed *.sql
var FS embed.FS
