// Package schema embeds the canonical model's JSON Schema, the
// machine-readable contract that the Go types in package canonical mirror.
package schema

import (
	"embed"
	"io/fs"
)

//go:embed canonical/v1/*.json
var files embed.FS

// BaseURL is the $id prefix every schema file uses.
const BaseURL = "https://schemas.example.com/pbc/canonical/v1/"

// FS returns the embedded schema files, rooted at "canonical/v1/...".
func FS() fs.FS { return files }
