package e2e_test

import (
	"strings"
	"testing"
	"time"

	"doit-pbc/app"
	"doit-pbc/canonical"
	"doit-pbc/store"
)

const (
	globexCompany = "9002"
	globexAccount = "001Hs000034GlobAAA"
)

// globex resolves the organization Marketing created first.
func (h *harness) globex() (string, store.Record) {
	h.t.Helper()
	id, ok, err := h.a.Store.Resolve(h.ctx, "globex.com")
	if err != nil || !ok {
		h.t.Fatalf("globex.com does not resolve: %v", err)
	}
	var rec store.Record
	if err := h.a.Store.Tx(h.ctx, func(tx *store.Tx) error { rec, _, err = tx.GetRecord(id); return err }); err != nil {
		h.t.Fatal(err)
	}
	return id, rec
}

func (h *harness) historyOf(id string) string {
	h.t.Helper()
	entries, err := h.a.Store.History(h.ctx, id)
	if err != nil {
		h.t.Fatal(err)
	}
	return app.FormatHistory(entries)
}

// renameInHubSpot is a marketer editing the company, then its webhook.
func (h *harness) renameInHubSpot(name, fixture string) {
	h.t.Helper()
	c := h.a.HS.Company(globexCompany)
	c["name"] = name
	h.a.HS.PutCompany(globexCompany, c)
	h.hs(hsEvent(h.t, fixture))
	h.drain()
}

// A company Marketing creates in HubSpot before Sales has an Account:
// HubSpot may set and change its values while Salesforce has no record
// (they are provisional). Once Salesforce links an Account, Salesforce's
// values replace them, are written back to HubSpot, and HubSpot's later
// edits are rejected.
func TestE2EHubSpotFirstThenSalesforceTakesOver(t *testing.T) {
	h := newHarness(t, time.Second)
	h.a.HS.PutCompany(globexCompany, map[string]string{"name": "Globex", "domain": "globex.com", "lifecyclestage": "lead"})

	h.hs(hsEvent(t, "webhook_globex_company_creation.json"))
	h.drain()
	id, rec := h.globex()
	if got := rec.Fields[canonical.FieldName]; got != "Globex" {
		t.Fatalf("name = %q, want HubSpot's Globex while Salesforce has no record", got)
	}

	h.renameInHubSpot("Globex Industries", "webhook_globex_name_change.json")
	if _, rec := h.globex(); rec.Fields[canonical.FieldName] != "Globex Industries" {
		t.Fatalf("name = %q, want HubSpot's rename accepted while Salesforce has no record", rec.Fields[canonical.FieldName])
	}
	if n := strings.Count(h.historyOf(id), "provisional"); n < 2 {
		t.Fatalf("history should mark both HubSpot names provisional (found %d):\n%s", n, h.historyOf(id))
	}
	for _, w := range h.writes() {
		if w.Target == "salesforce" {
			t.Fatalf("nothing may be written to Salesforce before it has a record: %+v", w)
		}
	}

	h.a.SF.Put("Account", globexAccount, map[string]any{"Name": "Globex Corporation", "Website": "https://globex.com"})
	h.sf(sfEvent(t, "globex_account_create.json"))
	h.drain()
	sfID, rec := h.globex()
	if sfID != id {
		t.Fatalf("the Account created %s, want it linked by domain to %s", sfID, id)
	}
	if got := rec.Fields[canonical.FieldName]; got != "Globex Corporation" {
		t.Fatalf("name = %q, want Salesforce's value over the provisional one", got)
	}
	c := h.a.HS.Company(globexCompany)
	if c["name"] != "Globex Corporation" || c["canonical_id"] != id {
		t.Fatalf("hubspot company = %v, want Salesforce's name written back and the canonical id stamped", c)
	}
	if n := h.a.HS.CompanyCount(); n != 2 {
		t.Fatalf("hubspot companies = %d, want 2 (Acme's and Globex's, none duplicated)", n)
	}

	h.renameInHubSpot("Globex!!", "webhook_globex_name_change_after_salesforce.json")
	if got := h.a.HS.Company(globexCompany)["name"]; got != "Globex Corporation" {
		t.Fatalf("hubspot name = %q, want Salesforce's restored now that Salesforce owns it", got)
	}
	if hist := h.historyOf(id); !strings.Contains(hist, "REJECTED_NOT_OWNER  name is owned by salesforce") {
		t.Fatalf("history does not explain the rejection:\n%s", hist)
	}
}
