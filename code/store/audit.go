package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"doit-pbc/canonical"
)

// AuditEntry is one decision the PBC made, with its reason and the inbound
// event behind it. It is what answers "why is this record different?".
type AuditEntry struct {
	At            time.Time
	CanonicalID   string
	Source        string
	SourceEventID string
	Subject       canonical.ExternalRef
	Field         canonical.Field
	Decision      string
	Reason        string
	Detail        map[string]any
}

const insertAudit = `INSERT INTO audit_log (at, canonical_id, source, source_event_id, subject, field, decision, reason, detail)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`

func auditArgs(e AuditEntry) []any {
	subj := ""
	if e.Subject.ExternalID != "" {
		subj = SubjectKey(e.Subject)
	}
	detail := "{}"
	if len(e.Detail) > 0 {
		b, _ := json.Marshal(e.Detail)
		detail = string(b)
	}
	return []any{ms(e.At), e.CanonicalID, e.Source, e.SourceEventID, subj, string(e.Field), e.Decision, e.Reason, detail}
}

// Audit records a decision inside the current transaction.
func (t *Tx) Audit(e AuditEntry) error {
	_, err := t.tx.Exec(insertAudit, auditArgs(e)...)
	return err
}

// Audit records a decision outside any transaction.
func (s *Store) Audit(ctx context.Context, e AuditEntry) error {
	_, err := s.db.ExecContext(ctx, insertAudit, auditArgs(e)...)
	return err
}

// History returns every decision about one canonical identity, oldest first.
func (s *Store) History(ctx context.Context, canonicalID string) ([]AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, canonical_id, source, source_event_id, subject, field, decision, reason, detail
		FROM audit_log WHERE canonical_id = ? ORDER BY at, id`, canonicalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var at int64
		var subj, field, detail string
		if err := rows.Scan(&at, &e.CanonicalID, &e.Source, &e.SourceEventID, &subj, &field, &e.Decision, &e.Reason, &detail); err != nil {
			return nil, err
		}
		e.At, e.Field = fromMS(at), canonical.Field(field)
		if parts := strings.SplitN(subj, "|", 3); len(parts) == 3 {
			e.Subject = canonical.ExternalRef{System: canonical.SystemID(parts[0]), ObjectType: parts[1], ExternalID: parts[2]}
		}
		_ = json.Unmarshal([]byte(detail), &e.Detail)
		out = append(out, e)
	}
	return out, rows.Err()
}

// AmbiguousError says an operator's input matches more than one record.
type AmbiguousError struct {
	Input string
	IDs   []string
}

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("%q matches %d organizations (%s); give one of these ids instead", e.Input, len(e.IDs), strings.Join(e.IDs, ", "))
}

// Resolve turns an operator's input into a canonical id: an "org_" id is
// returned as is; anything else is looked up as a domain key. A domain held
// by more than one organization returns an *AmbiguousError naming them all.
func (s *Store) Resolve(ctx context.Context, idOrDomain string) (string, bool, error) {
	if strings.HasPrefix(idOrDomain, "org_") || strings.HasPrefix(idOrDomain, "deal_") || strings.HasPrefix(idOrDomain, "per_") {
		return idOrDomain, true, nil
	}
	key, ok := canonical.NormalizeDomain(idOrDomain)
	if !ok {
		return "", false, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT canonical_id FROM identity_keys WHERE key_type = 'domain' AND key_value = ? ORDER BY canonical_id`, key)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", false, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", false, err
	}
	switch len(ids) {
	case 0:
		return "", false, nil
	case 1:
		return ids[0], true, nil
	default:
		return "", false, &AmbiguousError{Input: idOrDomain, IDs: ids}
	}
}
