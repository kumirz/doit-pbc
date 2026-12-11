package store

import (
	"context"
	"errors"
	"time"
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
