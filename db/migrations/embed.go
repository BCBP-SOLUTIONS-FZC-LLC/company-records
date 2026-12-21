// Package migrations embeds the service's schema migrations.
package migrations

import "embed"

//go:embed *.sql
var FS embed.FS
