package core

import (
	"crypto/sha256"
	"encoding/hex"

	"doit-pbc/canonical"
)

// Decisions. Each one is written to the audit log with a human reason, and
// the worst of a change's decisions becomes its inbox status.
const (
	Duplicate           = "DUPLICATE"
	SkippedEcho         = "SKIPPED_ECHO"
	ParkedUnmapped      = "PARKED_UNMAPPED_VALUE"
	ParkedAmbiguous     = "PARKED_AMBIGUOUS_MATCH"
	ParkedMissingParent = "PARKED_MISSING_PARENT"
	RejectedNotOwner    = "REJECTED_NOT_OWNER"
	SkippedStale        = "SKIPPED_STALE"
	SkippedNoChange     = "SKIPPED_NO_CHANGE"
	Applied             = "APPLIED"

	Created          = "CREATED"
	Linked           = "LINKED"
	LifecycleChanged = "LIFECYCLE_CHANGED"
	Reasserted       = "REASSERT_QUEUED"
	WriteQueued      = "WRITE_QUEUED"
)

// summaryOrder ranks field decisions for a change's overall status.
var summaryOrder = []string{Applied, RejectedNotOwner, SkippedStale, SkippedEcho, SkippedNoChange}

func summarize(ds []string) string {
	for _, s := range summaryOrder {
		for _, d := range ds {
			if d == s {
				return s
			}
		}
	}
	return SkippedNoChange
}

// ValueHash fingerprints a value the PBC wrote, so the same value coming
// back from the target can be recognised as an echo.
func ValueHash(f canonical.Field, v string) string {
	sum := sha256.Sum256([]byte(string(f) + "=" + v))
	return hex.EncodeToString(sum[:])
}

// echoKey is the field a value was written as. A target reports the
// lifecycle stage the PBC wrote as its own marketing stage, so an inbound
// marketingStage is compared with what was written as lifecycleStage.
func echoKey(f canonical.Field) canonical.Field {
	if f == canonical.FieldMarketingStage {
		return canonical.FieldLifecycleStage
	}
	return f
}
