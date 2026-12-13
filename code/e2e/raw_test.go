package e2e_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"doit-pbc/canonical"
	"doit-pbc/fixtures"
	"doit-pbc/store"
)

func fixtureBytes(t *testing.T, name string) string {
	t.Helper()
	b, err := fixtures.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(bytes.TrimSpace(b))
}

// Through the whole app: each inbox row keeps the vendor event it came
// from and any fetch its translation needed, and the delivered write keeps
// the request HubSpot was sent.
func TestE2EInboxAndOutboxKeepWhatCrossedTheBoundary(t *testing.T) {
	h := newHarness(t, time.Second)
	account := sfEvent(t, "account_create.json")
	h.sf(account)
	h.hs(hsEvent(t, "webhook_company_creation.json"))
	h.drain()

	hd := account.Header
	sfID := fmt.Sprintf("%s:%d:%s", hd.TransactionKey, hd.SequenceNumber, hd.RecordIDs[0])
	if got, err := h.a.Store.InboxRaw(h.ctx, "salesforce", sfID); err != nil || got != fixtureBytes(t, "salesforce/account_create.json") {
		t.Fatalf("Salesforce inbox raw = %s, %v; want the CDC event as delivered", got, err)
	}
	if got, err := h.a.Store.InboxRaw(h.ctx, "hubspot", "1001"); err != nil || got != fixtureBytes(t, "hubspot/webhook_company_creation.json") {
		t.Fatalf("HubSpot inbox raw = %s, %v; want the webhook as delivered", got, err)
	}
	if got, err := h.a.Store.InboxReads(h.ctx, "salesforce", sfID); err != nil || got != "" {
		t.Fatalf("Salesforce inbox reads = %s, %v; the CDC event carried everything, so want none", got, err)
	}
	reads, err := h.a.Store.InboxReads(h.ctx, "hubspot", "1001")
	if err != nil {
		t.Fatal(err)
	}
	var fetched []canonical.VendorRead
	if err := json.Unmarshal([]byte(reads), &fetched); err != nil || len(fetched) != 1 ||
		!strings.HasPrefix(fetched[0].Path, "/crm/v3/objects/companies/9001?") || !strings.Contains(string(fetched[0].Body), `"domain":"acme.com"`) {
		t.Fatalf("HubSpot inbox reads = %s (%v), want the company fetch the creation webhook needed", reads, err)
	}

	var delivered []store.OutboxWrite
	for _, w := range h.writes() {
		if w.Status == store.WriteDelivered {
			delivered = append(delivered, w)
		}
	}
	if len(delivered) != 1 {
		t.Fatalf("delivered writes = %+v, want the name and stage written back to HubSpot", delivered)
	}
	var req canonical.VendorRequest
	if err := json.Unmarshal([]byte(delivered[0].Raw), &req); err != nil {
		t.Fatalf("outbox raw %q: %v", delivered[0].Raw, err)
	}
	body := string(req.Body)
	if req.Path != "/crm/v3/objects/companies/batch/update" || !strings.Contains(body, `"name":"Acme Inc"`) || !strings.Contains(body, `"lifecyclestage":"salesqualifiedlead"`) {
		t.Fatalf("outbox raw = %s %s, want the update HubSpot was sent", req.Path, body)
	}
}
