package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"doit-pbc/canonical"
	"doit-pbc/clock"
	"doit-pbc/ports"
	"doit-pbc/store"
)

// Dispatcher delivers queued vendor writes. The writes were committed with
// the state change that caused them, so a crash between deciding and
// writing loses nothing: the write is still in the outbox. Writers upsert
// on the canonical id, so delivering one twice is harmless.
type Dispatcher struct {
	st      *store.Store
	writers map[canonical.SystemID]ports.Writer
	backoff Backoff
	clk     clock.Clock
	log     *slog.Logger
}

// NewDispatcher builds a dispatcher over the given writers.
func NewDispatcher(st *store.Store, writers []ports.Writer, b Backoff, clk clock.Clock, log *slog.Logger) *Dispatcher {
	if log == nil {
		log = slog.Default()
	}
	m := map[canonical.SystemID]ports.Writer{}
	for _, w := range writers {
		m[w.System()] = w
	}
	return &Dispatcher{st: st, writers: m, backoff: b, clk: clk, log: log}
}

// Outbox write statuses beyond store's: dead letters and parked kinds.
const (
	RetryScheduled = "RETRY_SCHEDULED"
	DeadLettered   = store.WriteDeadLettered
	Delivered      = store.WriteDelivered
)

// RunOnce attempts every write that is due now and reports how many were
// delivered. A vendor failure is recorded on the write, never returned.
func (d *Dispatcher) RunOnce(ctx context.Context) (int, error) {
	due, err := d.st.DueWrites(ctx, d.clk.Now(), 100)
	if err != nil {
		return 0, err
	}
	delivered := 0
	for _, w := range due {
		ok, err := d.attempt(ctx, w)
		if err != nil {
			return delivered, err
		}
		if ok {
			delivered++
		}
	}
	return delivered, nil
}

func (d *Dispatcher) attempt(ctx context.Context, w store.OutboxWrite) (bool, error) {
	writer, ok := d.writers[w.Target]
	if !ok {
		return false, d.finish(ctx, w, w.Attempts, "PARKED_NO_WRITER", "no writer for "+string(w.Target))
	}
	res, err := writer.Apply(ctx, w.OutboundWrite)
	if res.Request != nil {
		if rerr := d.st.RecordRequest(ctx, w.OutboxID, *res.Request); rerr != nil {
			return false, rerr
		}
	}
	if err == nil {
		return true, d.delivered(ctx, w, res)
	}
	attempts := w.Attempts + 1
	var ve *canonical.VendorError
	if !errors.As(err, &ve) {
		ve = &canonical.VendorError{Kind: canonical.ErrRetryable, Message: err.Error()}
	}
	if ve.Kind != canonical.ErrRetryable {
		return false, d.finish(ctx, w, attempts, "PARKED_"+string(ve.Kind), ve.Message)
	}
	if attempts >= d.backoff.MaxAttempts {
		return false, d.finish(ctx, w, attempts, DeadLettered, fmt.Sprintf("gave up after %d attempts: %s", attempts, ve.Message))
	}
	delay := d.backoff.Delay(w.Attempts, ve.RetryAfter)
	if err := d.st.ScheduleRetry(ctx, w.OutboxID, attempts, d.clk.Now().Add(delay), ve.Message); err != nil {
		return false, err
	}
	return false, d.audit(ctx, w, RetryScheduled, fmt.Sprintf("attempt %d to %s failed (%s); retry in %s", attempts, w.Target, ve.Message, delay))
}

// delivered records what the write proved: the target's record id (so the
// next change links instead of matching) and a hash of each value written
// (so its echo is recognised). The outbox row is marked last: a crash
// before that re-sends a write that is already harmless to repeat.
func (d *Dispatcher) delivered(ctx context.Context, w store.OutboxWrite, res canonical.WriteResult) error {
	var conflict string
	err := d.st.Tx(ctx, func(tx *store.Tx) error {
		if res.ExternalID != "" {
			if _, has, err := tx.XrefIn(w.CanonicalID, w.Target); err != nil {
				return err
			} else if !has {
				ref := canonical.ExternalRef{System: w.Target, ObjectType: res.ObjectType, ExternalID: res.ExternalID}
				if err := tx.PutXref(w.CanonicalID, w.Entity, ref, d.clk.Now()); errors.Is(err, store.ErrXrefTaken) {
					other, _, _ := tx.LookupXref(ref)
					conflict = fmt.Sprintf("%s %s %s is already linked to %s; the link was left alone for a person to resolve",
						w.Target, res.ObjectType, res.ExternalID, other)
				} else if err != nil {
					return err
				}
			}
		}
		for f, v := range w.Fields {
			fs, _, err := tx.GetFieldState(w.CanonicalID, f)
			if err != nil {
				return err
			}
			fs.AddWritten(ValueHash(f, v))
			if err := tx.PutFieldState(w.CanonicalID, f, fs); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := d.st.MarkDelivered(ctx, w.OutboxID); err != nil {
		return err
	}
	if conflict != "" {
		if err := d.audit(ctx, w, XrefConflict, conflict); err != nil {
			return err
		}
	}
	how := "updated"
	if res.Created {
		how = "created"
	}
	return d.audit(ctx, w, Delivered, fmt.Sprintf("%s %s %s %s: %s", how, w.Target, res.ObjectType, res.ExternalID, fieldList(w.Fields)))
}

func (d *Dispatcher) finish(ctx context.Context, w store.OutboxWrite, attempts int, status, msg string) error {
	if err := d.st.FinishWrite(ctx, w.OutboxID, attempts, status, msg); err != nil {
		return err
	}
	return d.audit(ctx, w, status, fmt.Sprintf("write to %s: %s", w.Target, msg))
}

func (d *Dispatcher) audit(ctx context.Context, w store.OutboxWrite, decision, reason string) error {
	d.log.Info("dispatch", "canonical_id", w.CanonicalID, "outbox_id", w.OutboxID, "target", string(w.Target), "decision", decision, "reason", reason)
	return d.st.Audit(ctx, store.AuditEntry{At: d.clk.Now(), CanonicalID: w.CanonicalID, Source: "dispatcher",
		SourceEventID: fmt.Sprintf("outbox:%d", w.OutboxID), Decision: decision, Reason: reason})
}

func fieldList(m map[canonical.Field]string) string {
	parts := make([]string, 0, len(m))
	for f, v := range m {
		parts = append(parts, fmt.Sprintf("%s=%s", f, v))
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}
