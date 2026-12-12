package migrations

import "embed"

// FS embeds the SQL migration files.
//
//go:embed 001_init.sql
var FS embed.FS
