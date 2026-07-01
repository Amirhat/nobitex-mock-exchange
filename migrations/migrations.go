// Package migrations embeds the goose SQL migrations so both the server (auto
// migrate on startup) and the migrate CLI can apply them without a filesystem
// path dependency.
package migrations

import "embed"

// FS holds the TiDB migrations under the "tidb" directory.
//
//go:embed tidb/*.sql
var FS embed.FS

// Dir is the sub-directory within FS that goose should scan.
const Dir = "tidb"
