// Package ports holds the seams between the core and the adapters. The core
// depends on these interfaces; each connected system implements them.
package ports

import (
	"context"

	"doit-pbc/canonical"
)

// Source delivers a system's changes as canonical SourceChanges.
type Source interface {
	Run(ctx context.Context, emit func(canonical.SourceChange) error) error
}

// Writer applies a canonical OutboundWrite to the system it adapts. Errors
// should be *canonical.VendorError so the dispatcher can classify them.
type Writer interface {
	System() canonical.SystemID
	Apply(ctx context.Context, w canonical.OutboundWrite) (canonical.WriteResult, error)
}
