package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"doit-pbc/canonical"
)

// ErrXrefTaken: the external record is already linked to another identity.
var ErrXrefTaken = errors.New("store: external record already linked to a different canonical id")

// ParkedItem is something that needs a person: an inbox change the core
// could not decide, or an outbox write a vendor would not take.
type ParkedItem struct {
	Kind    string // "inbox" or "outbox"
	ID      int64
	Status  string
	System  string // the source (inbox) or target (outbox)
	Subject string // the subject key (inbox) or canonical id (outbox)
	Reason  string
	At      time.Time
}

// Parked lists every parked change and every parked or dead-lettered write.
func (s *Store) Parked(ctx context.Context) ([]ParkedItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT 'inbox', id, status, source, subject_key, reason, received_at FROM inbox WHERE status LIKE 'PARKED\_%' ESCAPE '\'
		UNION ALL
		SELECT 'outbox', id, status, target, subject_id, last_error, created_at FROM outbox
		 WHERE kind = 'VENDOR_WRITE' AND (status LIKE 'PARKED\_%' ESCAPE '\' OR status = ?)
		ORDER BY 7, 2`, WriteDeadLettered)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ParkedItem
	for rows.Next() {
		var p ParkedItem
		var at int64
		if err := rows.Scan(&p.Kind, &p.ID, &p.Status, &p.System, &p.Subject, &p.Reason, &at); err != nil {
			return nil, err
		}
		p.At = fromMS(at)
		out = append(out, p)
	}
	return out, rows.Err()
}

// Conflict is an identity match the PBC would not guess: a record arrived
// whose key (KeyType, KeyValue) matched Candidates ambiguously, so its
// change was parked until a person says which organization it is.
type Conflict struct {
	ID         string
	KeyType    string
	KeyValue   string
	Subject    canonical.ExternalRef
	Candidates []string
	OpenedAt   time.Time
}

// OpenConflicts lists the conflicts still OPEN, oldest first.
func (s *Store) OpenConflicts(ctx context.Context) ([]Conflict, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, key_type, key_value, subject, candidates, opened_at FROM identity_conflicts
		WHERE status = 'OPEN' ORDER BY opened_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conflict
	for rows.Next() {
		var c Conflict
		var subject, candidates string
		var at int64
		if err := rows.Scan(&c.ID, &c.KeyType, &c.KeyValue, &subject, &candidates, &at); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(subject), &c.Subject); err != nil {
			return nil, fmt.Errorf("conflict %s subject: %w", c.ID, err)
		}
		if err := json.Unmarshal([]byte(candidates), &c.Candidates); err != nil {
			return nil, fmt.Errorf("conflict %s candidates: %w", c.ID, err)
		}
		c.OpenedAt = fromMS(at)
		out = append(out, c)
	}
	return out, rows.Err()
}
