package core_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"doit-pbc/canonical"
	"doit-pbc/core"
	"doit-pbc/ports"
	"doit-pbc/store"
)

// stubWriter returns scripted results in order; after the script runs out
// it repeats the last step.
type stubWriter struct {
	sys   canonical.SystemID
	steps []stubStep
	calls []canonical.OutboundWrite
}

type stubStep struct {
	res canonical.WriteResult
	err error
}

func (s *stubWriter) System() canonical.SystemID { return s.sys }

func (s *stubWriter) Apply(_ context.Context, w canonical.OutboundWrite) (canonical.WriteResult, error) {
	s.calls = append(s.calls, w)
	i := len(s.calls) - 1
	if i >= len(s.steps) {
		i = len(s.steps) - 1
	}
	return s.steps[i].res, s.steps[i].err
}

func testBackoff() core.Backoff {
	return core.Backoff{Base: 15 * time.Second, Cap: 15 * time.Minute, MaxAttempts: 8, Jitter: func(d time.Duration) time.Duration { return d }}
}

func retryable(after time.Duration) error {
	return &canonical.VendorError{Kind: canonical.ErrRetryable, Status: 429, RetryAfter: after, Message: "rate limited"}
}

// dispatchEnv has one org and one queued write to hs.
func dispatchEnv(t *testing.T, steps ...stubStep) (*env, *core.Dispatcher, *stubWriter, string) {
	t.Helper()
	e := newEnv(t)
	out := e.handle(orgChange(sf, "sf-1", "A1", t0, canonical.OrganizationPatch{Name: ptr("Acme Inc"), PrimaryDomain: ptr("acme.com")}))
	err := e.st.Tx(context.Background(), func(tx *store.Tx) error {
		_, err := tx.EnqueueWrite(canonical.OutboundWrite{Target: hs, Entity: canonical.EntityOrganization, CanonicalID: out.CanonicalID,
			Fields: map[canonical.Field]string{canonical.FieldLifecycleStage: "CUSTOMER", canonical.FieldName: "Acme Inc"}}, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &stubWriter{sys: hs, steps: steps}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return e, core.NewDispatcher(e.st, []ports.Writer{w}, testBackoff(), e.clk, log), w, out.CanonicalID
}

func (e *env) runOnce(d *core.Dispatcher) int {
	e.t.Helper()
	n, err := d.RunOnce(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestBackoffHonoursRetryAfter(t *testing.T) {
	b := testBackoff()
	for _, c := range []struct {
		attempt    int
		retryAfter time.Duration
		want       time.Duration
	}{
		{0, 10 * time.Minute, 10 * time.Minute},
		{0, 0, 15 * time.Second},
		{3, 0, 2 * time.Minute},
		{10, 0, 15 * time.Minute},
		{60, 0, 15 * time.Minute}, // no overflow at large attempts
	} {
		if got := b.Delay(c.attempt, c.retryAfter); got != c.want {
			t.Errorf("Delay(%d, %s) = %s, want %s", c.attempt, c.retryAfter, got, c.want)
		}
	}
	d := core.DefaultBackoff()
	if d.Base != 15*time.Second || d.Cap != 15*time.Minute || d.MaxAttempts != 8 || d.Jitter == nil {
		t.Fatalf("default backoff = %+v", d)
	}
	for i := 0; i < 50; i++ {
		if got := d.Delay(2, 0); got < 0 || got > time.Minute {
			t.Fatalf("jittered Delay(2,0) = %s, want within [0, 1m]", got)
		}
	}
}

func TestRetryThenSuccess(t *testing.T) {
	e, d, _, org := dispatchEnv(t, stubStep{err: retryable(10 * time.Second)}, stubStep{res: canonical.WriteResult{ExternalID: "901", ObjectType: "company"}})
	if n := e.runOnce(d); n != 0 {
		t.Fatalf("first run delivered %d, want 0", n)
	}
	if !strings.Contains(e.history(org), "RETRY_SCHEDULED") {
		t.Fatal("history should show the scheduled retry")
	}
	e.clk.Advance(5 * time.Second)
	if n := e.runOnce(d); n != 0 {
		t.Fatalf("at +5s delivered %d; the retry is not due yet", n)
	}
	e.clk.Advance(11 * time.Second)
	if n := e.runOnce(d); n != 1 {
		t.Fatalf("at +16s delivered %d, want 1", n)
	}
	ws := e.writes()
	if ws[len(ws)-1].Status != store.WriteDelivered || ws[len(ws)-1].Attempts != 2 {
		t.Fatalf("write = %+v, want DELIVERED after 2 attempts", ws[len(ws)-1])
	}
	if !strings.Contains(e.history(org), "DELIVERED") {
		t.Fatal("history should show the delivery")
	}
}

func TestDeadLetterAfterMaxAttempts(t *testing.T) {
	e, d, w, org := dispatchEnv(t, stubStep{err: retryable(0)})
	for i := 0; i < 20; i++ {
		e.runOnce(d)
		e.clk.Advance(16 * time.Minute)
	}
	if len(w.calls) != 8 {
		t.Fatalf("attempts = %d, want 8", len(w.calls))
	}
	ws := e.writes()
	if got := ws[len(ws)-1]; got.Status != store.WriteDeadLettered || got.Attempts != 8 || got.LastError == "" {
		t.Fatalf("write = %+v, want DEAD_LETTERED after 8 attempts with the last error", got)
	}
	if !strings.Contains(e.history(org), "DEAD_LETTERED") {
		t.Fatal("history should show the dead letter")
	}
}

func TestValidationIsParkedNotRetried(t *testing.T) {
	e, d, w, org := dispatchEnv(t, stubStep{err: &canonical.VendorError{Kind: canonical.ErrValidation, Status: 400, Message: "Property values were not valid"}})
	e.runOnce(d)
	e.clk.Advance(time.Hour)
	e.runOnce(d)
	if len(w.calls) != 1 {
		t.Fatalf("attempts = %d, want 1: a validation error is not retried", len(w.calls))
	}
	ws := e.writes()
	if got := ws[len(ws)-1].Status; got != "PARKED_VALIDATION" {
		t.Fatalf("status = %s, want PARKED_VALIDATION", got)
	}
	if !strings.Contains(e.history(org), "Property values were not valid") {
		t.Fatal("history should carry the vendor's message")
	}
}

func TestNonVendorErrorIsRetryable(t *testing.T) {
	e, d, _, _ := dispatchEnv(t, stubStep{err: io.ErrUnexpectedEOF})
	e.runOnce(d)
	ws := e.writes()
	if got := ws[len(ws)-1]; got.Status != store.WritePending || got.Attempts != 1 {
		t.Fatalf("write = %+v, want PENDING with 1 attempt", got)
	}
}

func TestDeliveryRecordsXrefAndWrittenHash(t *testing.T) {
	e, d, _, org := dispatchEnv(t, stubStep{res: canonical.WriteResult{ExternalID: "901", ObjectType: "company", Created: true}})
	if n := e.runOnce(d); n != 1 {
		t.Fatalf("delivered %d, want 1", n)
	}
	_ = e.st.Tx(context.Background(), func(tx *store.Tx) error {
		id, ok, _ := tx.LookupXref(canonical.ExternalRef{System: hs, ObjectType: "company", ExternalID: "901"})
		if !ok || id != org {
			t.Errorf("xref for created hs company = %q %v, want %s", id, ok, org)
		}
		fs, _, _ := tx.GetFieldState(org, canonical.FieldLifecycleStage)
		if !fs.Wrote(core.ValueHash(canonical.FieldLifecycleStage, "CUSTOMER")) {
			t.Errorf("lifecycleStage written hashes = %q", fs.WrittenHashes)
		}
		name, _, _ := tx.GetFieldState(org, canonical.FieldName)
		if !name.Wrote(core.ValueHash(canonical.FieldName, "Acme Inc")) || name.Source != sf || !name.AppliedAt.Equal(t0) {
			t.Errorf("name state = %+v; the hash must be added without losing source and appliedAt", name)
		}
		return nil
	})
}

// Each attempt's request lands in outbox.raw as soon as it is made, so a
// write that is failing shows exactly what was last sent.
func TestEachAttemptRecordsTheRequestItSent(t *testing.T) {
	first := &canonical.VendorRequest{Method: "POST", Path: "/batch/upsert", Body: json.RawMessage(`{"attempt":1}`)}
	second := &canonical.VendorRequest{Method: "POST", Path: "/batch/upsert", Body: json.RawMessage(`{"attempt":2}`)}
	e, d, _, _ := dispatchEnv(t,
		stubStep{res: canonical.WriteResult{Request: first}, err: retryable(0)},
		stubStep{res: canonical.WriteResult{ExternalID: "9001", ObjectType: "company", Request: second}})
	lastSent := func() string {
		t.Helper()
		ws, err := e.st.Writes(context.Background())
		if err != nil || len(ws) != 1 {
			t.Fatalf("writes = %+v, %v", ws, err)
		}
		var r canonical.VendorRequest
		if err := json.Unmarshal([]byte(ws[0].Raw), &r); err != nil {
			t.Fatalf("raw %q: %v", ws[0].Raw, err)
		}
		return ws[0].Status + " " + string(r.Body)
	}
	e.runOnce(d)
	if got := lastSent(); got != store.WritePending+` {"attempt":1}` {
		t.Fatalf("after the failed attempt: %s", got)
	}
	e.clk.Advance(time.Hour)
	e.runOnce(d)
	if got := lastSent(); got != core.Delivered+` {"attempt":2}` {
		t.Fatalf("after delivery: %s", got)
	}
}

func TestMissingWriterIsParked(t *testing.T) {
	e, _, _, _ := dispatchEnv(t, stubStep{})
	d := core.NewDispatcher(e.st, nil, testBackoff(), e.clk, nil)
	e.runOnce(d)
	ws := e.writes()
	if got := ws[len(ws)-1].Status; got != "PARKED_NO_WRITER" {
		t.Fatalf("status = %s, want PARKED_NO_WRITER", got)
	}
}

// Several writes can land before their echoes come back: the echo of an
// earlier, superseded write is still the PBC's own write, not a person.
func TestSupersededOwnWriteIsStillEcho(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ok := &stubWriter{sys: hs, steps: []stubStep{{res: canonical.WriteResult{ExternalID: "H1", ObjectType: "org"}}}}
	d := core.NewDispatcher(e.st, []ports.Writer{ok}, testBackoff(), e.clk, log)
	e.runOnce(d) // SALES_QUALIFIED lands
	e.handle(dealChange("sf-2", "D1", "A1", t0.Add(2*time.Minute), canonical.OutcomeOpen))
	e.runOnce(d) // ACTIVE_DEAL lands
	e.handle(dealChange("sf-3", "D1", "", t0.Add(3*time.Minute), canonical.OutcomeWon))
	e.runOnce(d) // CUSTOMER lands; the echoes have not come back yet
	n := len(e.writes())
	late := orgChange(hs, "hs-echo-1", "H1", t0.Add(4*time.Minute), canonical.OrganizationPatch{MarketingStage: ptr(canonical.StageActiveDeal)})
	late.Origin = canonical.OriginPBC
	if out := e.handle(late); out.Status != core.SkippedEcho {
		t.Fatalf("late echo of our ACTIVE_DEAL write: status %s, want SKIPPED_ECHO", out.Status)
	}
	if len(e.writes()) != n {
		t.Fatal("a late echo must not queue a write")
	}
	if e.stage(org) != canonical.StageCustomer {
		t.Fatalf("stage = %s", e.stage(org))
	}
}

// A write waiting on a retry must not be overtaken by a newer write for the
// same record and then land on top of it.
func TestNewerWriteIsNotOverwrittenByRetry(t *testing.T) {
	e := newEnv(t)
	e.seedLinked()
	w := &stubWriter{sys: hs, steps: []stubStep{{res: canonical.WriteResult{ExternalID: "H1", ObjectType: "org"}}, {err: retryable(10 * time.Second)},
		{res: canonical.WriteResult{ExternalID: "H1", ObjectType: "org"}}}}
	d := core.NewDispatcher(e.st, []ports.Writer{w}, testBackoff(), e.clk, nil)
	e.runOnce(d) // the seed's write
	e.handle(orgChange(sf, "sf-r1", "A1", t0.Add(5*time.Minute), canonical.OrganizationPatch{Name: ptr("Acme Corp")}))
	e.runOnce(d) // 429
	e.handle(orgChange(sf, "sf-r2", "A1", t0.Add(6*time.Minute), canonical.OrganizationPatch{Name: ptr("Acme Corporation")}))
	e.runOnce(d)
	e.clk.Advance(time.Minute)
	e.runOnce(d)
	e.clk.Advance(time.Hour)
	e.runOnce(d)
	last := w.calls[len(w.calls)-1].Fields[canonical.FieldName]
	if last != "Acme Corporation" {
		t.Fatalf("hs ends with name %q after %d calls; the newer value must win", last, len(w.calls))
	}
}

// A delivery whose target record is already linked to a different
// organization must not silently re-point the link.
func TestDeliveryToRecordLinkedElsewhereRaisesConflict(t *testing.T) {
	e, d, _, org := dispatchEnv(t, stubStep{res: canonical.WriteResult{ExternalID: "901", ObjectType: "company"}})
	ref := canonical.ExternalRef{System: hs, ObjectType: "company", ExternalID: "901"}
	_ = e.st.Tx(context.Background(), func(tx *store.Tx) error { return tx.PutXref("org_OTHER", canonical.EntityOrganization, ref, t0) })
	if n := e.runOnce(d); n != 1 {
		t.Fatalf("delivered %d, want 1", n)
	}
	_ = e.st.Tx(context.Background(), func(tx *store.Tx) error {
		if id, _, _ := tx.LookupXref(ref); id != "org_OTHER" {
			t.Errorf("xref re-pointed to %s", id)
		}
		return nil
	})
	if !strings.Contains(e.history(org), core.XrefConflict) {
		t.Fatalf("history should flag the conflict:\n%s", e.history(org))
	}
}
