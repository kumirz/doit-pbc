package app

import (
	"fmt"
	"strings"
	"time"

	"doit-pbc/store"
)

// FormatHistory renders audit entries one per line, oldest first:
//
//	2026-12-09T10:30:00Z  hubspot  name  REJECTED_NOT_OWNER  name is owned by salesforce (evt 1003)
func FormatHistory(entries []store.AuditEntry) string {
	var b strings.Builder
	for _, e := range entries {
		field := string(e.Field)
		if field == "" {
			field = "-"
		}
		fmt.Fprintf(&b, "%s  %s  %s  %s  %s", e.At.UTC().Format(time.RFC3339), e.Source, field, e.Decision, e.Reason)
		if e.SourceEventID != "" {
			fmt.Fprintf(&b, " (evt %s)", e.SourceEventID)
		}
		b.WriteString("\n")
	}
	return b.String()
}
