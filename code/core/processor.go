package core

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"doit-pbc/canonical"
	"doit-pbc/clock"
	"doit-pbc/store"
)

// Outcome is what Handle decided for one change.
type Outcome struct {
	Status      string
	CanonicalID string
}

// Processor applies canonical changes to the store.
type Processor struct {
	st     *store.Store
	policy Policy
	clk    clock.Clock
	log    *slog.Logger
}

// NewProcessor builds a processor.
func NewProcessor(st *store.Store, p Policy, clk clock.Clock, log *slog.Logger) *Processor {
	if log == nil {
		log = slog.Default()
	}
	return &Processor{st: st, policy: p, clk: clk, log: log}
}

// Handle processes one change in one transaction: inbox, identity,
// ownership, lifecycle, audit, queued writes and events commit together
// or not at all.
func (p *Processor) Handle(ctx context.Context, c canonical.SourceChange) (Outcome, error) {
	if err := c.Validate(); err != nil {
		return Outcome{}, err
	}
	var out Outcome
	var logs []store.AuditEntry
	err := p.st.Tx(ctx, func(tx *store.Tx) error {
		r := &run{p: p, tx: tx, c: c, now: p.clk.Now(), trace: canonical.NewTraceID(), writes: map[canonical.SystemID]*canonical.OutboundWrite{}}
		var err error
		out, err = r.handle()
		logs = r.logs
		return err
	})
	if err != nil {
		return Outcome{}, fmt.Errorf("core: %s %s: %w", c.Source, c.SourceEventID, err)
	}
	for _, e := range logs { // logged only once committed
		p.log.Info("decision", "canonical_id", e.CanonicalID, "source", e.Source, "source_event_id", e.SourceEventID,
			"field", string(e.Field), "decision", e.Decision, "reason", e.Reason)
	}
	return out, nil
}

// run is the state of one Handle call.
type run struct {
	p      *Processor
	tx     *store.Tx
	c      canonical.SourceChange
	now    time.Time
	trace  string // shared by every event this change publishes
	logs   []store.AuditEntry
	writes map[canonical.SystemID]*canonical.OutboundWrite
}

// publish queues an event in this change's transaction, under its trace id.
func (r *run) publish(eventType string, subject canonical.Subject, data any) error {
	_, err := r.tx.EnqueueEvent(eventType, r.trace, subject, data, r.now)
	return err
}

func (r *run) audit(id string, f canonical.Field, decision, reason string, detail map[string]any) error {
	e := store.AuditEntry{At: r.now, CanonicalID: id, Source: string(r.c.Source), SourceEventID: r.c.SourceEventID,
		Subject: r.c.Subject, Field: f, Decision: decision, Reason: reason, Detail: detail}
	r.logs = append(r.logs, e)
	return r.tx.Audit(e)
}

func (r *run) handle() (Outcome, error) {
	inboxID, dup, err := r.tx.InsertInbox(r.c, r.now)
	if err != nil {
		return Outcome{}, err
	}
	if dup {
		id, _, err := r.tx.LookupXref(r.c.Subject)
		if err != nil {
			return Outcome{}, err
		}
		return Outcome{Duplicate, id}, r.audit(id, "", Duplicate, "this delivery was already processed", nil)
	}
	var out Outcome
	switch {
	case r.c.Kind == canonical.KindUnsupported:
		out, err = r.parkUnhandled(ParkedUnsupported)
	case r.c.Kind == canonical.KindUntranslatable:
		out, err = r.parkUnhandled(ParkedUntranslatable)
	case len(r.c.Unmapped) > 0:
		out, err = r.parkUnmapped()
	case r.c.Kind == canonical.KindOrganizationObserved:
		out, err = r.organization()
	default:
		out, err = r.deal()
	}
	if err != nil {
		return out, err
	}
	reason := ""
	if strings.HasPrefix(out.Status, "PARKED_") && len(r.logs) > 0 {
		reason = r.logs[len(r.logs)-1].Reason
	}
	return out, r.tx.SetInboxStatus(inboxID, out.Status, reason)
}

// parkUnmapped holds a change carrying a value with no canonical meaning:
// nothing is guessed, and the raw value is kept for a human.
func (r *run) parkUnmapped() (Outcome, error) {
	id, _, err := r.tx.LookupXref(r.c.Subject)
	if err != nil {
		return Outcome{}, err
	}
	for _, u := range r.c.Unmapped {
		reason := fmt.Sprintf("%s has no canonical value for %q; add it to the mapping, then replay", u.Field, u.Raw)
		if err := r.audit(id, u.Field, ParkedUnmapped, reason, map[string]any{"raw": u.Raw}); err != nil {
			return Outcome{}, err
		}
	}
	return Outcome{ParkedUnmapped, id}, nil
}

// parkUnhandled holds a change the adapter reported but could not turn into
// a decision, with the adapter's note as the reason a person reads.
func (r *run) parkUnhandled(status string) (Outcome, error) {
	id, _, err := r.tx.LookupXref(r.c.Subject)
	if err != nil {
		return Outcome{}, err
	}
	return Outcome{status, id}, r.audit(id, "", status, r.c.Note, nil)
}

func sortedFields(m map[canonical.Field]string) []canonical.Field {
	out := make([]canonical.Field, 0, len(m))
	for f := range m {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// queueWrite adds a field to the write for a target that already holds a
// record for this identity. Targets without one are not written here: a
// lifecycle write creates the record (queueLifecycleWrite).
func (r *run) queueWrite(id string, target canonical.SystemID, f canonical.Field, v string) error {
	ref, ok, err := r.tx.XrefIn(id, target)
	if err != nil || !ok {
		return err
	}
	r.writeFor(id, target, ref.ExternalID).Fields[f] = v
	return nil
}

func (r *run) writeFor(id string, target canonical.SystemID, externalID string) *canonical.OutboundWrite {
	w := r.writes[target]
	if w == nil {
		w = &canonical.OutboundWrite{Target: target, Entity: canonical.EntityOrganization, CanonicalID: id,
			ExternalID: externalID, Fields: map[canonical.Field]string{}}
		r.writes[target] = w
	}
	return w
}

// flushWrites puts the collected writes in the outbox, one per target.
func (r *run) flushWrites() error {
	targets := make([]string, 0, len(r.writes))
	for t := range r.writes {
		targets = append(targets, string(t))
	}
	sort.Strings(targets)
	for _, t := range targets {
		w := r.writes[canonical.SystemID(t)]
		if _, err := r.tx.EnqueueWrite(*w, r.now); err != nil {
			return err
		}
		var parts []string
		for _, f := range sortedFields(w.Fields) {
			parts = append(parts, fmt.Sprintf("%s=%s", f, w.Fields[f]))
		}
		if err := r.audit(w.CanonicalID, "", WriteQueued, fmt.Sprintf("to %s: %s", t, strings.Join(parts, ", ")), nil); err != nil {
			return err
		}
	}
	return nil
}
