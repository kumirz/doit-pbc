// Package e2e drives the whole slice: recorded Salesforce CDC events and
// HubSpot webhooks go in through the real adapters, the core decides, and
// the dispatcher writes to the fake HubSpot API over HTTP.
package e2e_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"doit-pbc/adapters/hubspot"
	"doit-pbc/adapters/salesforce"
	"doit-pbc/app"
	"doit-pbc/canonical"
	"doit-pbc/clock"
	"doit-pbc/core"
	"doit-pbc/fixtures"
	"doit-pbc/store"
)

const (
	acmeAccount = "001Hs000034AcmeAAA"
	acmeOpp     = "006Hs00000AcmeQ1AAC"
	acmeCompany = "9001"
)

var start = time.Date(2026, 12, 9, 10, 16, 0, 0, time.UTC)

type harness struct {
	t   *testing.T
	a   *app.App
	clk *clock.Fake
	ctx context.Context
}

func newHarness(t *testing.T, timeout time.Duration) *harness {
	t.Helper()
	clk := clock.NewFake(start)
	b := core.Backoff{Base: time.Second, Cap: time.Minute, MaxAttempts: 8, Jitter: func(time.Duration) time.Duration { return 0 }}
	a, err := app.New(app.Options{DBPath: filepath.Join(t.TempDir(), "pbc.db"), Clock: clk, HTTPTimeout: timeout,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Backoff: &b})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	a.SF.Put("Account", acmeAccount, map[string]any{"Name": "Acme Inc", "Website": "https://acme.com", "Industry": "Technology"})
	a.SF.Put("Opportunity", acmeOpp, map[string]any{"AccountId": acmeAccount, "Name": "Acme - Platform 2027", "StageName": "Prospecting",
		"IsClosed": false, "IsWon": false, "CloseDate": "2027-01-01"})
	a.HS.PutCompany(acmeCompany, map[string]string{"name": "Acme", "domain": "acme.com", "lifecyclestage": "salesqualifiedlead"})
	return &harness{t: t, a: a, clk: clk, ctx: context.Background()}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := fixtures.Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func sfEvent(t *testing.T, name string) salesforce.ChangeEvent {
	var ev salesforce.ChangeEvent
	readJSON(t, "salesforce/"+name, &ev)
	return ev
}

func hsEvent(t *testing.T, name string) hubspot.WebhookEvent {
	var ev hubspot.WebhookEvent
	readJSON(t, "hubspot/"+name, &ev)
	return ev
}

func (h *harness) sf(evs ...salesforce.ChangeEvent) {
	h.t.Helper()
	if err := h.a.Ingest(h.ctx, salesforce.Source{Events: evs, Translator: h.a.SFTranslator}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) hs(evs ...hubspot.WebhookEvent) {
	h.t.Helper()
	if err := h.a.Ingest(h.ctx, hubspot.WebhookSource{Events: evs, Translator: h.a.HSTranslator}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) drain() {
	h.t.Helper()
	if err := h.a.Drain(h.ctx, 50); err != nil {
		h.t.Fatal(err)
	}
}

// upToOpenDeal: the Account is created in Salesforce, Marketing's company
// links to it by domain, and an Opportunity opens.
func (h *harness) upToOpenDeal() {
	h.sf(sfEvent(h.t, "account_create.json"))
	h.hs(hsEvent(h.t, "webhook_company_creation.json"))
	h.sf(sfEvent(h.t, "opportunity_create.json"))
}

// closeWon marks the Opportunity won in the org, then delivers its CDC event.
func (h *harness) closeWon() {
	h.a.SF.Put("Opportunity", acmeOpp, map[string]any{"AccountId": acmeAccount, "Name": "Acme - Platform 2027", "StageName": "Closed Won",
		"IsClosed": true, "IsWon": true, "CloseDate": "2026-12-09"})
	h.sf(sfEvent(h.t, "opportunity_closed_won.json"))
}

func (h *harness) orgID() string {
	h.t.Helper()
	id, ok, err := h.a.Store.Resolve(h.ctx, "acme.com")
	if err != nil || !ok {
		h.t.Fatalf("acme.com does not resolve: %v", err)
	}
	return id
}

func (h *harness) history() string {
	h.t.Helper()
	entries, err := h.a.Store.History(h.ctx, h.orgID())
	if err != nil {
		h.t.Fatal(err)
	}
	return app.FormatHistory(entries)
}

func (h *harness) lifecycleEvents() []canonical.CustomerLifecycleChangedData {
	h.t.Helper()
	rows, err := h.a.Store.Events(h.ctx, 0, 1000)
	if err != nil {
		h.t.Fatal(err)
	}
	var out []canonical.CustomerLifecycleChangedData
	for _, r := range rows {
		if r.EventType == canonical.EventCustomerLifecycleChanged {
			var d canonical.CustomerLifecycleChangedData
			_ = json.Unmarshal(r.Data, &d)
			out = append(out, d)
		}
	}
	return out
}

func (h *harness) writes() []store.OutboxWrite {
	h.t.Helper()
	ws, err := h.a.Store.Writes(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	return ws
}

func TestE2EClosedWonHappyPath(t *testing.T) {
	h := newHarness(t, time.Second)
	h.upToOpenDeal()
	h.closeWon()
	h.drain()
	c := h.a.HS.Company(acmeCompany)
	if c["lifecyclestage"] != "customer" || c["canonical_id"] != h.orgID() || c["name"] != "Acme Inc" {
		t.Fatalf("hubspot company = %v, want customer, stamped with the canonical id, named by the owner", c)
	}
	if n := h.a.HS.CompanyCount(); n != 1 {
		t.Fatalf("hubspot companies = %d, want 1 (linked, not duplicated)", n)
	}
	lc := h.lifecycleEvents()
	if last := lc[len(lc)-1]; last.Stage != canonical.StageCustomer || last.PreviousStage != canonical.StageActiveDeal || last.Reason.Kind != "DEAL_WON" {
		t.Fatalf("last lifecycle event = %+v", last)
	}
	for _, w := range h.writes() {
		if w.Status != store.WriteDelivered {
			t.Fatalf("write %d is %s, want DELIVERED", w.OutboxID, w.Status)
		}
	}
}

func TestE2EDuplicateCDCDelivery(t *testing.T) {
	h := newHarness(t, time.Second)
	h.upToOpenDeal()
	h.closeWon()
	h.sf(sfEvent(t, "opportunity_closed_won.json")) // the same event again (at-least-once delivery)
	h.drain()
	var customers int
	for _, d := range h.lifecycleEvents() {
		if d.Stage == canonical.StageCustomer {
			customers++
		}
	}
	var sent int
	for _, props := range h.a.HS.Upserts() {
		if props["lifecyclestage"] == "customer" {
			sent++
		}
	}
	if customers != 1 || sent != 1 {
		t.Fatalf("CUSTOMER events = %d, customer writes to hubspot = %d; want 1 and 1", customers, sent)
	}
}

func TestE2EConflictNameReasserted(t *testing.T) {
	h := newHarness(t, time.Second)
	h.upToOpenDeal()
	h.closeWon()
	h.drain()
	c := h.a.HS.Company(acmeCompany)
	c["name"] = "ACME!!" // a marketer renames the company in HubSpot
	h.a.HS.PutCompany(acmeCompany, c)
	h.hs(hsEvent(t, "webhook_name_change.json"))
	h.drain()
	if got := h.a.HS.Company(acmeCompany)["name"]; got != "Acme Inc" {
		t.Fatalf("hubspot name = %q, want the owner's Acme Inc restored", got)
	}
	hist := h.history()
	if !strings.Contains(hist, "REJECTED_NOT_OWNER  name is owned by salesforce (evt 1003)") || !strings.Contains(hist, "REASSERT_QUEUED") {
		t.Fatalf("history does not explain the conflict:\n%s", hist)
	}
}

func TestE2E429ThenRetry(t *testing.T) {
	h := newHarness(t, time.Second)
	h.upToOpenDeal()
	h.drain()
	h.a.HS.FailNext(hubspot.Failure{Status: 429, RetryAfter: "10"})
	h.closeWon()
	h.drain()
	if got := h.a.HS.Company(acmeCompany)["lifecyclestage"]; got != "opportunity" {
		t.Fatalf("after a 429 lifecyclestage = %q, want opportunity until the retry", got)
	}
	h.clk.Advance(11 * time.Second)
	h.drain()
	if got := h.a.HS.Company(acmeCompany)["lifecyclestage"]; got != "customer" {
		t.Fatalf("after the retry lifecyclestage = %q, want customer", got)
	}
	hist := h.history()
	r, d := strings.LastIndex(hist, "RETRY_SCHEDULED"), strings.LastIndex(hist, "DELIVERED")
	if r < 0 || d < r || !strings.Contains(hist, "retry in 10s") {
		t.Fatalf("history should show RETRY_SCHEDULED (10s) then DELIVERED:\n%s", hist)
	}
}

func TestTimeoutAfterApplyDoesNotDuplicate(t *testing.T) {
	h := newHarness(t, 50*time.Millisecond)
	const globex, globexOpp = "001Hs000034GlbxAAA", "006Hs00000GlbxQ1AAC"
	h.a.SF.Put("Account", globex, map[string]any{"Name": "Globex", "Website": "https://globex.com"})
	acct := sfEvent(t, "account_create.json")
	acct.Header.RecordIDs, acct.Header.TransactionKey = []string{globex}, "0011e5f6-0000-4000-8000-0000000000aa"
	acct.Fields["Name"], acct.Fields["Website"], acct.Fields["Industry"] = "Globex", "https://globex.com", "Manufacturing"
	opp := sfEvent(t, "opportunity_create.json")
	opp.Header.RecordIDs, opp.Header.TransactionKey = []string{globexOpp}, "0011e5f6-0000-4000-8000-0000000000bb"
	opp.Fields["AccountId"], opp.Fields["StageName"], opp.Fields["IsClosed"], opp.Fields["IsWon"] = globex, "Closed Won", true, true
	h.sf(acct, opp)

	// The create lands in HubSpot, but its response arrives after the
	// client gave up: the dispatcher sees a timeout and retries.
	h.a.HS.FailNext(hubspot.Failure{Delay: 200 * time.Millisecond, ApplyFirst: true})
	h.drain()
	h.clk.Advance(time.Minute)
	h.drain()
	if n := h.a.HS.CompanyCount(); n != 2 {
		t.Fatalf("hubspot companies = %d, want 2 (the seeded one plus Globex once)", n)
	}
	id, _, _ := h.a.Store.Resolve(h.ctx, "globex.com")
	entries, _ := h.a.Store.History(h.ctx, id)
	hist := app.FormatHistory(entries)
	if !strings.Contains(hist, "RETRY_SCHEDULED") || !strings.Contains(hist, "timeout") || !strings.Contains(hist, "DELIVERED") {
		t.Fatalf("history should show the timeout, the retry and the delivery:\n%s", hist)
	}
}

func TestE2EEchoSuppressed(t *testing.T) {
	h := newHarness(t, time.Second)
	h.upToOpenDeal()
	h.closeWon()
	h.drain()
	n := len(h.writes())
	if err := h.a.EchoBack(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.drain()
	if got := len(h.writes()); got != n {
		t.Fatalf("echoes queued %d new writes, want 0:\n%s", got-n, h.history())
	}
	if hist := h.history(); !strings.Contains(hist, "SKIPPED_ECHO  our own write of lifecycleStage=CUSTOMER") {
		t.Fatalf("history should show the lifecycle echo skipped:\n%s", hist)
	}
}

// Sales objects to HubSpot overwriting Industry: the edit is rejected, and
// the history must not claim a restore the HubSpot writer never sends.
func TestE2EIndustryEditRejectedWithoutFalseRestore(t *testing.T) {
	h := newHarness(t, time.Second)
	h.upToOpenDeal()
	h.drain()
	n := len(h.writes())
	ev := hsEvent(t, "webhook_industry_change.json")
	ev.PropertyValue = "BANKING" // a different sector from Salesforce's TECHNOLOGY
	h.hs(ev)
	h.drain()
	hist := h.history()
	if !strings.Contains(hist, "industrySector  REJECTED_NOT_OWNER  industrySector is owned by salesforce") {
		t.Fatalf("the industry edit should be rejected:\n%s", hist)
	}
	if strings.Contains(hist, "restoring industrySector") || len(h.writes()) != n {
		t.Fatalf("no industry write is ever sent to HubSpot, so none may be queued or claimed:\n%s", hist)
	}
}
