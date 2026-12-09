// Package core is the PBC's decision engine. It sees only canonical
// changes: it matches identities, applies per-field ownership, derives the
// lifecycle stage, and queues vendor writes and events in the same
// transaction as the state change that caused them.
package core

import "doit-pbc/canonical"

// RuleKind is how a field's value is decided (DESIGN §2).
type RuleKind string

const (
	// OwnedBy: only the owner system's value is accepted.
	OwnedBy RuleKind = "OWNED_BY"
	// FillIfEmpty: the owner wins; the secondary may fill the field while it is empty.
	FillIfEmpty RuleKind = "FILL_IF_EMPTY"
	// Derived: computed by the PBC; no system may set it.
	Derived RuleKind = "DERIVED"
)

// Rule is the ownership rule for one canonical field.
type Rule struct {
	Kind        RuleKind
	Owner       canonical.SystemID
	Secondary   canonical.SystemID
	PropagateTo []canonical.SystemID
}

// Policy is the whole ownership configuration.
type Policy struct {
	Fields map[canonical.Field]Rule
	// MarketingSource is the only system whose marketingStage counts, and
	// it counts only up to MarketingCap: marketing can qualify, only a
	// deal makes a customer.
	MarketingSource canonical.SystemID
	MarketingCap    canonical.LifecycleStage
	// LifecycleTargets receive the derived lifecycleStage.
	LifecycleTargets []canonical.SystemID
}

func contains(list []canonical.SystemID, s canonical.SystemID) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
