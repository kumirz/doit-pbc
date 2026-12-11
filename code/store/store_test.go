package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"doit-pbc/canonical"
	"doit-pbc/store"
)

var t0 = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func open(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(filepath.Join(t.TempDir(), "pbc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func change(id string) canonical.SourceChange {
	return canonical.SourceChange{
		Source: "sys-a", SourceEventID: id, Kind: canonical.KindOrganizationObserved,
		Subject:    canonical.ExternalRef{System: "sys-a", ObjectType: "org", ExternalID: "A1"},
		OccurredAt: t0, Organization: &canonical.OrganizationPatch{},
	}
}

func TestInboxDeduplicates(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	var dups []bool
	for i := 0; i < 2; i++ {
		err := s.Tx(ctx, func(tx *store.Tx) error {
			_, dup, err := tx.InsertInbox(change("evt-1"), t0)
			dups = append(dups, dup)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if dups[0] || !dups[1] {
		t.Fatalf("duplicate flags = %v, want [false true]", dups)
	}
	if n, _ := s.InboxCount(ctx); n != 1 {
		t.Fatalf("inbox rows = %d, want 1", n)
	}
}

func TestTxRollsBack(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	ref := canonical.ExternalRef{System: "sys-a", ObjectType: "org", ExternalID: "A1"}
	boom := errors.New("boom")
	err := s.Tx(ctx, func(tx *store.Tx) error {
		if err := tx.PutXref("org_X", canonical.EntityOrganization, ref, t0); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Tx error = %v, want boom", err)
	}
	_ = s.Tx(ctx, func(tx *store.Tx) error {
		if _, ok, _ := tx.LookupXref(ref); ok {
			t.Fatal("xref survived a rolled-back transaction")
		}
		return nil
	})
}

func TestEventSequencePerSubject(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	a := canonical.Subject{Type: canonical.EntityOrganization, ID: "org_A"}
	b := canonical.Subject{Type: canonical.EntityOrganization, ID: "org_B"}
	var seqs []int64
	err := s.Tx(ctx, func(tx *store.Tx) error {
		for _, sub := range []canonical.Subject{a, a, b} {
			env, err := tx.EnqueueEvent(canonical.EventOrganizationIdentified, "trace", sub, canonical.OrganizationIdentifiedData{How: "CREATED"}, t0)
			if err != nil {
				return err
			}
			seqs = append(seqs, env.Sequence)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seqs[0] != 1 || seqs[1] != 2 || seqs[2] != 1 {
		t.Fatalf("sequences = %v, want [1 2 1]", seqs)
	}
	rows, err := s.Events(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Cursor >= rows[1].Cursor || rows[2].Subject.ID != "org_B" {
		t.Fatalf("events = %+v, want 3 in cursor order", rows)
	}
}

func TestDueWritesRespectsNextAttempt(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	var id int64
	_ = s.Tx(ctx, func(tx *store.Tx) error {
		var err error
		id, err = tx.EnqueueWrite(canonical.OutboundWrite{Target: "sys-b", Entity: canonical.EntityOrganization, CanonicalID: "org_A",
			Fields: map[canonical.Field]string{canonical.FieldLifecycleStage: "CUSTOMER"}}, t0)
		return err
	})
	if err := s.ScheduleRetry(ctx, id, 1, t0.Add(time.Minute), "429"); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.DueWrites(ctx, t0, 10); len(due) != 0 {
		t.Fatalf("write due too early: %+v", due)
	}
	due, _ := s.DueWrites(ctx, t0.Add(2*time.Minute), 10)
	if len(due) != 1 || due[0].Attempts != 1 || due[0].Fields[canonical.FieldLifecycleStage] != "CUSTOMER" || due[0].OutboxID != id {
		t.Fatalf("due = %+v, want the one write with attempts 1", due)
	}
}

func TestResolveByDomain(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	_ = s.Tx(ctx, func(tx *store.Tx) error { return tx.PutKey("org_A", "domain", "acme.com", t0) })
	id, ok, err := s.Resolve(ctx, "acme.com")
	if err != nil || !ok || id != "org_A" {
		t.Fatalf("Resolve(acme.com) = %q, %v, %v", id, ok, err)
	}
	if id, ok, _ := s.Resolve(ctx, "org_Z"); !ok || id != "org_Z" {
		t.Fatalf("an org id should pass through, got %q %v", id, ok)
	}
}

func TestStateRoundTrips(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	err := s.Tx(ctx, func(tx *store.Tx) error {
		if err := tx.PutFieldState("org_A", canonical.FieldName, store.FieldState{AppliedAt: t0, Source: "sys-a", WrittenHashes: []string{"h"}}); err != nil {
			return err
		}
		if err := tx.PutLifecycle("org_A", store.LifecycleState{Stage: canonical.StageCustomer, Deals: map[canonical.DealID]canonical.DealOutcome{"deal_1": canonical.OutcomeWon}}, t0); err != nil {
			return err
		}
		return tx.PutRecord("org_A", store.Record{Entity: canonical.EntityOrganization, Fields: map[canonical.Field]string{canonical.FieldName: "Acme"}}, t0)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Tx(ctx, func(tx *store.Tx) error {
		fs, ok, _ := tx.GetFieldState("org_A", canonical.FieldName)
		if !ok || !fs.AppliedAt.Equal(t0) || !fs.Wrote("h") {
			t.Fatalf("field state = %+v %v", fs, ok)
		}
		ls, ok, _ := tx.GetLifecycle("org_A")
		if !ok || ls.Stage != canonical.StageCustomer || ls.Deals["deal_1"] != canonical.OutcomeWon {
			t.Fatalf("lifecycle = %+v %v", ls, ok)
		}
		r, ok, _ := tx.GetRecord("org_A")
		if !ok || r.Fields[canonical.FieldName] != "Acme" {
			t.Fatalf("record = %+v %v", r, ok)
		}
		return nil
	})
}

func TestEnqueueWriteCoalescesPending(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	w := func(f map[canonical.Field]string) canonical.OutboundWrite {
		return canonical.OutboundWrite{Target: "sys-b", Entity: canonical.EntityOrganization, CanonicalID: "org_A", Fields: f}
	}
	_ = st.Tx(ctx, func(tx *store.Tx) error {
		_, err := tx.EnqueueWrite(w(map[canonical.Field]string{canonical.FieldName: "Old", canonical.FieldCountryCode: "GB"}), t0)
		return err
	})
	_ = st.Tx(ctx, func(tx *store.Tx) error {
		_, err := tx.EnqueueWrite(w(map[canonical.Field]string{canonical.FieldName: "New"}), t0.Add(time.Second))
		return err
	})
	ws, _ := st.Writes(ctx)
	if len(ws) != 1 || ws[0].Fields[canonical.FieldName] != "New" || ws[0].Fields[canonical.FieldCountryCode] != "GB" {
		t.Fatalf("writes = %+v, want one pending write with the newest name and the older country", ws)
	}
	_ = st.MarkDelivered(ctx, ws[0].OutboxID)
	_ = st.Tx(ctx, func(tx *store.Tx) error {
		_, err := tx.EnqueueWrite(w(map[canonical.Field]string{canonical.FieldName: "Newer"}), t0.Add(2*time.Second))
		return err
	})
	if ws, _ = st.Writes(ctx); len(ws) != 2 {
		t.Fatalf("after delivery a new write must get its own row, got %d rows", len(ws))
	}
}

func TestPutXrefRefusesToRepoint(t *testing.T) {
	st := open(t)
	ref := canonical.ExternalRef{System: "sys-b", ObjectType: "org", ExternalID: "901"}
	err := st.Tx(context.Background(), func(tx *store.Tx) error {
		if err := tx.PutXref("org_A", canonical.EntityOrganization, ref, t0); err != nil {
			return err
		}
		if err := tx.PutXref("org_A", canonical.EntityOrganization, ref, t0); err != nil {
			return fmt.Errorf("re-putting the same link must be a no-op: %w", err)
		}
		if err := tx.PutXref("org_B", canonical.EntityOrganization, ref, t0); !errors.Is(err, store.ErrXrefTaken) {
			return fmt.Errorf("re-pointing returned %v, want ErrXrefTaken", err)
		}
		if id, _, _ := tx.LookupXref(ref); id != "org_A" {
			return fmt.Errorf("xref now points to %s", id)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestParkedListsInboxAndOutbox(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	c := canonical.SourceChange{Source: "sys-a", SourceEventID: "e1", Kind: canonical.KindOrganizationObserved,
		Subject: canonical.ExternalRef{System: "sys-a", ObjectType: "org", ExternalID: "X"}, OccurredAt: t0, Origin: canonical.OriginOther,
		Organization: &canonical.OrganizationPatch{}}
	_ = st.Tx(ctx, func(tx *store.Tx) error {
		id, _, _ := tx.InsertInbox(c, t0)
		_ = tx.SetInboxStatus(id, "PARKED_MISSING_PARENT", "its organization is not known yet")
		_, err := tx.EnqueueWrite(canonical.OutboundWrite{Target: "sys-b", CanonicalID: "org_A", Fields: map[canonical.Field]string{canonical.FieldName: "A"}}, t0)
		return err
	})
	ws, _ := st.Writes(ctx)
	_ = st.FinishWrite(ctx, ws[0].OutboxID, 8, store.WriteDeadLettered, "gave up")
	items, err := st.Parked(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Status != "PARKED_MISSING_PARENT" || items[0].Reason == "" || items[1].Status != store.WriteDeadLettered || items[1].Kind != "outbox" {
		t.Fatalf("parked = %+v", items)
	}
}

// A domain two organizations hold must not quietly pick one: the operator
// would read the wrong record's history without knowing.
func TestResolveAmbiguousDomainNamesEveryMatch(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	_ = s.Tx(ctx, func(tx *store.Tx) error {
		return errors.Join(tx.PutKey("org_B", "domain", "acme.com", t0), tx.PutKey("org_A", "domain", "acme.com", t0))
	})
	id, ok, err := s.Resolve(ctx, "acme.com")
	var amb *store.AmbiguousError
	if !errors.As(err, &amb) || ok || id != "" {
		t.Fatalf("Resolve = %q, %v, %v; want an AmbiguousError", id, ok, err)
	}
	if strings.Join(amb.IDs, ",") != "org_A,org_B" || !strings.Contains(err.Error(), "org_A") || !strings.Contains(err.Error(), "org_B") {
		t.Fatalf("error = %v (ids %v), want both organizations named", err, amb.IDs)
	}
}

// A database error is an error, not "no organization".
func TestResolveReturnsDatabaseErrors(t *testing.T) {
	s := open(t)
	s.Close()
	if _, _, err := s.Resolve(context.Background(), "acme.com"); err == nil {
		t.Fatal("Resolve on a closed store returned no error")
	}
}

func TestCanonicalRowsListsEveryCanonicalTable(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	ref := canonical.ExternalRef{System: "sys-a", ObjectType: "org", ExternalID: "A1"}
	err := s.Tx(ctx, func(tx *store.Tx) error {
		if err := tx.PutRecord("org_1", store.Record{Entity: canonical.EntityOrganization, Fields: map[canonical.Field]string{"name": "Acme Inc"}}, t0); err != nil {
			return err
		}
		if err := tx.PutXref("org_1", canonical.EntityOrganization, ref, t0); err != nil {
			return err
		}
		if err := tx.PutKey("org_1", "domain", "acme.com", t0); err != nil {
			return err
		}
		return tx.PutLifecycle("org_1", store.LifecycleState{Stage: canonical.LifecycleStage("CUSTOMER")}, t0)
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.CanonicalRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Table+" "+r.Key] = r.Value()
	}
	want := map[string]string{
		"canonical_record org_1":              "Acme Inc",
		"identity_xref sys-a/org/A1":          "org_1",
		"identity_keys domain=acme.com org_1": "org_1",
		"lifecycle_state org_1":               "CUSTOMER",
	}
	if rec := rows[0]; rec.Table != "canonical_record" || rec.Cols["name"] != "Acme Inc" || rec.Cols["entity_type"] != "ORGANIZATION" || rec.Cols["canonical_id"] != "org_1" {
		t.Errorf("canonical_record should expose its real columns and each field as its own column, got %+v", rec)
	}
	wantOrder := map[string][]string{
		"canonical_record": {"canonical_id", "entity_type", "name", "created_at", "updated_at"},
		"lifecycle_state":  {"canonical_id", "stage", "marketing_stage", "deals", "created_at", "updated_at"},
		"identity_xref":    {"system", "object_type", "external_id", "canonical_id", "entity_type", "created_at", "updated_at"},
		"identity_keys":    {"key_type", "key_value", "canonical_id", "created_at", "updated_at"},
	}
	for _, r := range rows {
		if w := wantOrder[r.Table]; strings.Join(r.Order, ",") != strings.Join(w, ",") {
			t.Errorf("%s columns in order = %v, want %v", r.Table, r.Order, w)
		}
	}
	for k, sub := range want {
		if v, ok := got[k]; !ok || !strings.Contains(v, sub) {
			t.Errorf("row %q = %q (present %v), want it to mention %q; all rows: %v", k, v, ok, sub, got)
		}
	}
}

// TestOpenAddsTimestampColumnsToAnOldDatabase opens a database made before
// created_at and updated_at existed: Open adds the columns, and rows that
// predate them show the timestamps as unknown rather than failing.
func TestOpenAddsTimestampColumnsToAnOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE canonical_record (canonical_id TEXT PRIMARY KEY, entity_type TEXT NOT NULL, fields TEXT NOT NULL,
			extensions TEXT NOT NULL DEFAULT '{}', updated_at INTEGER NOT NULL)`,
		`CREATE TABLE lifecycle_state (canonical_id TEXT PRIMARY KEY, stage TEXT NOT NULL, marketing_stage TEXT NOT NULL DEFAULT '',
			deals TEXT NOT NULL DEFAULT '{}')`,
		`CREATE TABLE identity_xref (canonical_id TEXT NOT NULL, entity_type TEXT NOT NULL, system TEXT NOT NULL,
			object_type TEXT NOT NULL, external_id TEXT NOT NULL, PRIMARY KEY (system, object_type, external_id))`,
		`CREATE TABLE identity_keys (key_type TEXT NOT NULL, key_value TEXT NOT NULL, canonical_id TEXT NOT NULL,
			PRIMARY KEY (key_type, key_value, canonical_id))`,
		`INSERT INTO identity_keys VALUES ('domain', 'old.example', 'org_OLD')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := store.Open(path)
	if err != nil {
		t.Fatalf("opening an old database: %v", err)
	}
	defer s.Close()
	ctx := context.Background()
	if err := s.Tx(ctx, func(tx *store.Tx) error {
		return tx.PutXref("org_NEW", canonical.EntityOrganization, canonical.ExternalRef{System: "sys-a", ObjectType: "org", ExternalID: "N1"}, t0)
	}); err != nil {
		t.Fatalf("writing after the upgrade: %v", err)
	}
	rows, err := s.CanonicalRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		switch r.Table {
		case "identity_keys":
			if r.Cols["created_at"] != "" || r.Cols["updated_at"] != "" {
				t.Errorf("a row from before the upgrade should have unknown timestamps, got %v", r.Cols)
			}
		case "identity_xref":
			if r.Cols["created_at"] != "2026-12-09T10:00:00.000Z" {
				t.Errorf("a row written after the upgrade should carry its time, got %v", r.Cols)
			}
		}
	}
}

// TestUpdatedAtMovesOnlyWhenContentChanges rewrites a record and a
// lifecycle with the same content, then with new content: updated_at says
// when the row last changed, not when it was last written.
func TestUpdatedAtMovesOnlyWhenContentChanges(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	rec := func(name string) store.Record {
		return store.Record{Entity: canonical.EntityOrganization, Fields: map[canonical.Field]string{"name": name}}
	}
	put := func(at time.Time, name string, stage canonical.LifecycleStage) {
		t.Helper()
		if err := s.Tx(ctx, func(tx *store.Tx) error {
			if err := tx.PutRecord("org_1", rec(name), at); err != nil {
				return err
			}
			return tx.PutLifecycle("org_1", store.LifecycleState{Stage: stage}, at)
		}); err != nil {
			t.Fatal(err)
		}
	}
	updated := func() map[string]string {
		t.Helper()
		rows, err := s.CanonicalRows(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, r := range rows {
			got[r.Table] = r.Cols["updated_at"]
		}
		return got
	}
	put(t0, "Acme", "PROSPECT")
	put(t0.Add(time.Hour), "Acme", "PROSPECT") // same content
	for table, at := range updated() {
		if at != "2026-12-09T10:00:00.000Z" {
			t.Errorf("%s: rewriting the same content moved updated_at to %s", table, at)
		}
	}
	put(t0.Add(2*time.Hour), "Acme Inc", "CUSTOMER") // new content
	for table, at := range updated() {
		if at != "2026-12-09T12:00:00.000Z" {
			t.Errorf("%s: a real change left updated_at at %s", table, at)
		}
	}
}

// TestSyncRowsSpreadsEachBookkeepingTable writes one row to each of the
// five bookkeeping tables and checks SyncRows shows them, with JSON
// payloads spread into readable columns.
func TestSyncRowsSpreadsEachBookkeepingTable(t *testing.T) {
	s := open(t)
	ctx := context.Background()
	ref := canonical.ExternalRef{System: "sys-a", ObjectType: "org", ExternalID: "A1"}
	err := s.Tx(ctx, func(tx *store.Tx) error {
		if _, _, err := tx.InsertInbox(change("e1"), t0); err != nil {
			return err
		}
		if _, err := tx.EnqueueWrite(canonical.OutboundWrite{Target: "sys-b", Entity: canonical.EntityOrganization, CanonicalID: "org_1",
			ExternalID: "B1", Fields: map[canonical.Field]string{"name": "Acme Inc"}}, t0); err != nil {
			return err
		}
		if _, err := tx.EnqueueEvent("pbc.OrganizationIdentified", "trace_1", canonical.Subject{Type: canonical.EntityOrganization, ID: "org_1"},
			map[string]any{"organizationId": "org_1", "reason": map[string]string{"kind": "NEW"}}, t0); err != nil {
			return err
		}
		if err := tx.PutFieldState("org_1", "name", store.FieldState{AppliedAt: t0, Source: "sys-a",
			WrittenHashes: []string{"0123456789abcdef0123", "fedcba9876543210fedc"}}); err != nil {
			return err
		}
		if err := tx.Audit(store.AuditEntry{At: t0, CanonicalID: "org_1", Source: "sys-a", SourceEventID: "e1", Subject: ref,
			Field: "name", Decision: "APPLIED", Reason: "accepted", Detail: map[string]any{"to": "Acme Inc"}}); err != nil {
			return err
		}
		_, err := tx.OpenConflict("domain", "acme.com", ref, []string{"org_1", "org_2"}, t0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.SyncRows(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byGroup := map[string]store.Row{}
	for _, r := range rows {
		byGroup[r.Group] = r
	}
	stamp := "2026-12-09T10:00:00.000Z"
	want := map[string]map[string]string{
		"inbox":                 {"source": "sys-a", "source_event_id": "e1", "status": "RECEIVED", "kind": "ORGANIZATION_OBSERVED", "received_at": stamp},
		"outbox (VENDOR_WRITE)": {"target": "sys-b", "subject_id": "org_1", "status": "PENDING", "externalId": "B1", "fields.name": "Acme Inc", "created_at": stamp},
		"outbox (EVENT)": {"status": "PUBLISHED", "sequence": "1", "eventType": "pbc.OrganizationIdentified", "trace_id": "trace_1",
			"data.organizationId": "org_1", "data.reason": `{"kind":"NEW"}`},
		"field_state":        {"canonical_id": "org_1", "field": "name", "source": "sys-a", "applied_at": stamp, "written_hash": "01234567 fedcba98"},
		"audit_log":          {"canonical_id": "org_1", "subject": "sys-a|org|A1", "field": "name", "decision": "APPLIED", "detail.to": "Acme Inc", "at": stamp},
		"identity_conflicts": {"key_value": "acme.com", "subject": "sys-a|org|A1", "candidates": `["org_1","org_2"]`, "status": "OPEN", "opened_at": stamp},
	}
	for group, cols := range want {
		r, ok := byGroup[group]
		if !ok {
			t.Errorf("no %s row; groups: %v", group, byGroup)
			continue
		}
		for c, v := range cols {
			if r.Cols[c] != v {
				t.Errorf("%s.%s = %q, want %q", group, c, r.Cols[c], v)
			}
		}
		if strings.Contains(r.Value(), "payload") {
			t.Errorf("%s should spread its payload into columns, not print it: %s", group, r.Value())
		}
	}
}
