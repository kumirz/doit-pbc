package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"doit-pbc/canonical"
	"github.com/oklog/ulid/v2"
)

// Outbox statuses for vendor writes.
const (
	WritePending      = "PENDING"
	WriteDelivered    = "DELIVERED"
	WriteDeadLettered = "DEAD_LETTERED"
	eventPublished    = "PUBLISHED"
)

// EnqueueWrite queues a vendor write, in the same transaction as the state
// change that caused it. A write still pending for the same target and
// record absorbs it (later values win) and keeps its place and backoff, so
// an older value waiting on a retry can never land after a newer one. The
// pending payload is read at its own format and rewritten at WriteFormat; a
// pending write in a newer format is ErrNewerFormat, which rolls the whole
// change back rather than merge into a shape this code does not know.
func (t *Tx) EnqueueWrite(w canonical.OutboundWrite, now time.Time) (int64, error) {
	var id int64
	var raw string
	var version int
	err := t.tx.QueryRow(`SELECT id, payload, format_version FROM outbox WHERE kind = 'VENDOR_WRITE' AND status = ? AND target = ? AND subject_id = ?
		ORDER BY id LIMIT 1`, WritePending, string(w.Target), w.CanonicalID).Scan(&id, &raw, &version)
	switch {
	case err == nil:
		var pending canonical.OutboundWrite
		if err := decodeWrite([]byte(raw), version, &pending); err != nil {
			return 0, fmt.Errorf("pending outbox write %d: %w", id, err)
		}
		if pending.Fields == nil {
			pending.Fields = map[canonical.Field]string{}
		}
		for f, v := range w.Fields {
			pending.Fields[f] = v
		}
		if w.ExternalID != "" {
			pending.ExternalID = w.ExternalID
		}
		merged, err := json.Marshal(pending)
		if err != nil {
			return 0, err
		}
		_, err = t.tx.Exec(`UPDATE outbox SET payload = ?, format_version = ? WHERE id = ?`, string(merged), writeFormat.current, id)
		return id, err
	case !errors.Is(err, sql.ErrNoRows):
		return 0, err
	}
	payload, err := json.Marshal(w)
	if err != nil {
		return 0, err
	}
	res, err := t.tx.Exec(`INSERT INTO outbox (kind, target, subject_id, payload, status, next_attempt_at, created_at, format_version)
		VALUES ('VENDOR_WRITE', ?, ?, ?, ?, ?, ?, ?)`, string(w.Target), w.CanonicalID, string(payload), WritePending, ms(now), ms(now), writeFormat.current)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// EnqueueEvent publishes an event to the feed, numbered per subject.
// traceID ties together every event one inbound change publishes.
func (t *Tx) EnqueueEvent(eventType, traceID string, subject canonical.Subject, data any, now time.Time) (canonical.EventEnvelope, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return canonical.EventEnvelope{}, err
	}
	var seq int64
	if err := t.tx.QueryRow(`SELECT COALESCE(MAX(sequence), 0) + 1 FROM outbox WHERE kind = 'EVENT' AND subject_id = ?`, subject.ID).Scan(&seq); err != nil {
		return canonical.EventEnvelope{}, err
	}
	env := canonical.EventEnvelope{
		EventID: ulid.Make().String(), TraceID: traceID, EventType: eventType, SchemaVersion: "1.0",
		OccurredAt: now.UTC(), Subject: subject, Sequence: seq, Data: raw,
	}
	payload, err := json.Marshal(env)
	if err != nil {
		return env, err
	}
	// raw is what was sent, as for a write. Nothing translates an event on
	// the way out, so that is the envelope itself: the same bytes as
	// payload until events get a transport of their own.
	_, err = t.tx.Exec(`INSERT INTO outbox (kind, subject_id, sequence, payload, status, created_at, format_version, raw) VALUES ('EVENT', ?, ?, ?, ?, ?, ?, ?)`,
		subject.ID, seq, string(payload), eventPublished, ms(now), eventFormat.current, string(payload))
	return env, err
}

// OutboxWrite is a queued vendor write with its delivery state.
type OutboxWrite struct {
	canonical.OutboundWrite
	Attempts      int
	NextAttemptAt time.Time
	Status        string
	LastError     string
	// Raw is the request the last attempt sent to the vendor, as JSON
	// (a canonical.VendorRequest); empty until the first attempt.
	Raw string
}

func scanWrites(rows interface {
	Next() bool
	Scan(...any) error
	Err() error
}) ([]OutboxWrite, error) {
	var out []OutboxWrite
	for rows.Next() {
		var w OutboxWrite
		var id, next int64
		var payload string
		var version int
		if err := rows.Scan(&id, &payload, &w.Attempts, &next, &w.Status, &w.LastError, &version, &w.Raw); err != nil {
			return nil, err
		}
		if err := decodeWrite([]byte(payload), version, &w.OutboundWrite); err != nil {
			return nil, fmt.Errorf("outbox write %d: %w", id, err)
		}
		w.OutboxID, w.NextAttemptAt = id, fromMS(next)
		out = append(out, w)
	}
	return out, rows.Err()
}

// DueWrites returns pending vendor writes whose next attempt is due. A write
// queued by newer code (format above WriteFormat) is left for that code to
// deliver: during a rolling deploy an old dispatcher skips it instead of
// stopping every delivery on it.
func (s *Store) DueWrites(ctx context.Context, now time.Time, limit int) ([]OutboxWrite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, payload, attempts, next_attempt_at, status, last_error, format_version, raw FROM outbox
		WHERE kind = 'VENDOR_WRITE' AND status = ? AND next_attempt_at <= ? AND format_version <= ? ORDER BY id LIMIT ?`,
		WritePending, ms(now), writeFormat.current, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWrites(rows)
}

// Writes returns every vendor write, oldest first (for tests and operators).
func (s *Store) Writes(ctx context.Context) ([]OutboxWrite, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, payload, attempts, next_attempt_at, status, last_error, format_version, raw FROM outbox
		WHERE kind = 'VENDOR_WRITE' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWrites(rows)
}

// RecordRequest keeps the request an attempt sent to the vendor, replacing
// the previous attempt's. It is recorded as soon as the writer returns, so
// it is there whatever happens to the attempt. An event row is left alone:
// its raw is the envelope it was published as.
func (s *Store) RecordRequest(ctx context.Context, id int64, r canonical.VendorRequest) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE outbox SET raw = ? WHERE id = ? AND kind = 'VENDOR_WRITE'`, string(raw), id)
	return err
}

// MarkDelivered marks a vendor write as delivered.
func (s *Store) MarkDelivered(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE outbox SET status = ?, attempts = attempts + 1, last_error = '' WHERE id = ?`, WriteDelivered, id)
	return err
}

// ScheduleRetry records a failed attempt and when to try again.
func (s *Store) ScheduleRetry(ctx context.Context, id int64, attempts int, next time.Time, lastErr string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE outbox SET attempts = ?, next_attempt_at = ?, last_error = ? WHERE id = ?`,
		attempts, ms(next), lastErr, id)
	return err
}

// FinishWrite ends a write that will not be retried automatically:
// DEAD_LETTERED, or PARKED_<KIND> for an error a person must fix.
func (s *Store) FinishWrite(ctx context.Context, id int64, attempts int, status, lastErr string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE outbox SET status = ?, attempts = ?, last_error = ? WHERE id = ?`, status, attempts, lastErr, id)
	return err
}

// EventRow is a published event with its feed cursor.
type EventRow struct {
	Cursor int64
	canonical.EventEnvelope
}

// Events returns published events after a cursor, in publication order.
func (s *Store) Events(ctx context.Context, afterID int64, limit int) ([]EventRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, payload, format_version FROM outbox WHERE kind = 'EVENT' AND id > ? ORDER BY id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventRow
	for rows.Next() {
		var r EventRow
		var payload string
		var version int
		if err := rows.Scan(&r.Cursor, &payload, &version); err != nil {
			return nil, err
		}
		if err := decodeEvent([]byte(payload), version, &r.EventEnvelope); err != nil {
			return nil, fmt.Errorf("outbox event %d: %w", r.Cursor, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
