package e2e_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"doit-pbc/canonical"
	"doit-pbc/core"
	"doit-pbc/store"
)

const holdingsAccount = "001Hs000034HoldAAA"

// Sales creates a second Account on acme.com while the organization
// already has Salesforce's Acme Inc. The PBC does not guess: the change is
// parked, a conflict names the candidate, the event announces it, and
// Acme's organization is left exactly as it was. A redelivery opens no
// second conflict.
func TestE2EDuplicateAccountParksForAPerson(t *testing.T) {
	h := newHarness(t, time.Second)
	h.sf(sfEvent(t, "account_create.json"))
	h.hs(hsEvent(t, "webhook_company_creation.json"))
	h.drain()
	org := h.orgID()
	before, writesBefore := h.record(org), len(h.writes())

	dup := sfEvent(t, "account_duplicate_create.json")
	h.sf(dup)
	h.drain()

	hd := dup.Header
	eventID := hd.TransactionKey + ":1:" + holdingsAccount
	if st, err := h.a.Store.InboxStatus(h.ctx, "salesforce", eventID); err != nil || st != core.ParkedAmbiguous {
		t.Fatalf("duplicate's inbox status = %q, %v; want %s", st, err, core.ParkedAmbiguous)
	}
	conflicts, err := h.a.Store.OpenConflicts(h.ctx)
	if err != nil || len(conflicts) != 1 {
		t.Fatalf("open conflicts = %+v, %v; want one", conflicts, err)
	}
	c := conflicts[0]
	wantSubject := canonical.ExternalRef{System: "salesforce", ObjectType: "Account", ExternalID: holdingsAccount}
	if c.KeyType != "domain" || c.KeyValue != "acme.com" || c.Subject != wantSubject || !reflect.DeepEqual(c.Candidates, []string{org}) {
		t.Fatalf("conflict = %+v, want acme.com naming the duplicate and %s", c, org)
	}

	var announced int
	rows, err := h.a.Store.Events(h.ctx, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.EventType != canonical.EventIdentityConflictDetected {
			continue
		}
		announced++
		var d canonical.IdentityConflictDetectedData
		if err := json.Unmarshal(r.Data, &d); err != nil || d.ConflictID != c.ID {
			t.Fatalf("conflict event %s (%v), want conflict %s", r.Data, err, c.ID)
		}
	}
	if announced != 1 {
		t.Fatalf("conflict events = %d, want 1", announced)
	}

	if after := h.record(org); !reflect.DeepEqual(after.Fields, before.Fields) {
		t.Fatalf("Acme's organization changed:\n before %v\n after  %v", before.Fields, after.Fields)
	}
	if n := len(h.writes()); n != writesBefore {
		t.Fatalf("writes = %d, want %d: nothing may be sent for a parked change", n, writesBefore)
	}
	if hist := h.history(); !strings.Contains(hist, core.ParkedAmbiguous) || !strings.Contains(hist, c.ID) {
		t.Fatalf("Acme's history should show the parked duplicate and its conflict:\n%s", hist)
	}

	h.sf(dup)
	if again, _ := h.a.Store.OpenConflicts(h.ctx); len(again) != 1 {
		t.Fatalf("after a redelivery, open conflicts = %d, want still 1", len(again))
	}
}

func (h *harness) record(id string) store.Record {
	h.t.Helper()
	var rec store.Record
	if err := h.a.Store.Tx(h.ctx, func(tx *store.Tx) error {
		var err error
		rec, _, err = tx.GetRecord(id)
		return err
	}); err != nil {
		h.t.Fatal(err)
	}
	return rec
}
