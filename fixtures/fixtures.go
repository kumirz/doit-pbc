// Package fixtures holds recorded vendor payloads: Salesforce CDC change
// events (as the Pub/Sub API delivers them, Avro decoded to JSON) and
// HubSpot webhook events. They are embedded so tests and the demo read
// the same bytes wherever they run.
package fixtures

import "embed"

//go:embed salesforce/*.json hubspot/*.json
var fs embed.FS

// Read returns a fixture by path, e.g. "salesforce/account_create.json".
func Read(path string) ([]byte, error) { return fs.ReadFile(path) }
