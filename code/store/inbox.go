package store

import (
	"context"
	"encoding/json"
	"time"

	"doit-pbc/canonical"
)

// Inbox statuses. Field-level decisions live in the audit log; the inbox
// row carries the summary for the whole change.
const (
	InboxReceived = "RECEIVED"
)

// SubjectKey is the stable key for an external record.
func SubjectKey(r canonical.ExternalRef) string {
	return string(r.System) + "|" + r.ObjectType + "|" + r.ExternalID
}

// InsertInbox records an inbound change. If (source, source_event_id) is
// already present it inserts nothing and reports duplicate = true: this is
// the message-level idempotency check.
func (t *Tx) InsertInbox(c canonical.SourceChange, now time.Time) (id int64, duplicate bool, err error) {
	payload, err := json.Marshal(c)
	if err != nil {
		return 0, false, err
	}
	var reads []byte
	if len(c.Reads) > 0 {
		if reads, err = json.Marshal(c.Reads); err != nil {
			return 0, false, err
		}
	}
	res, err := t.tx.Exec(`INSERT INTO inbox (source, source_event_id, subject_key, status, payload, received_at, raw, reads)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (source, source_event_id) DO NOTHING`,
		string(c.Source), c.SourceEventID, SubjectKey(c.Subject), InboxReceived, string(payload), ms(now), string(c.Raw), string(reads))
	if err != nil {
		return 0, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, true, nil
	}
	id, err = res.LastInsertId()
	return id, false, err
}

// SetInboxStatus sets the terminal status of an inbox row.
func (t *Tx) SetInboxStatus(id int64, status, reason string) error {
	_, err := t.tx.Exec(`UPDATE inbox SET status = ?, reason = ? WHERE id = ?`, status, reason, id)
	return err
}

// InboxCount returns the number of inbox rows.
func (s *Store) InboxCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbox`).Scan(&n)
	return n, err
}

// InboxStatus returns the status of the inbox row for one source event.
func (s *Store) InboxStatus(ctx context.Context, source canonical.SystemID, sourceEventID string) (string, error) {
	var st string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM inbox WHERE source = ? AND source_event_id = ?`,
		string(source), sourceEventID).Scan(&st)
	return st, err
}

// InboxRaw returns the vendor's event, as received, for one source event:
// empty when the adapter kept none or the row predates the column.
func (s *Store) InboxRaw(ctx context.Context, source canonical.SystemID, sourceEventID string) (string, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT raw FROM inbox WHERE source = ? AND source_event_id = ?`,
		string(source), sourceEventID).Scan(&raw)
	return raw, err
}

// InboxReads returns the fetches the translation of one source event made,
// as a JSON list of canonical.VendorRead: empty when it made none.
func (s *Store) InboxReads(ctx context.Context, source canonical.SystemID, sourceEventID string) (string, error) {
	var reads string
	err := s.db.QueryRowContext(ctx, `SELECT reads FROM inbox WHERE source = ? AND source_event_id = ?`,
		string(source), sourceEventID).Scan(&reads)
	return reads, err
}
