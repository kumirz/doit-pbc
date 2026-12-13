package salesforce_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"doit-pbc/adapters/salesforce"
	"doit-pbc/canonical"
	"doit-pbc/fixtures"
)

// The event keeps its bytes, header fields this adapter does not read
// (commitNumber) included.
func TestChangeEventKeepsItsBytesAsReceived(t *testing.T) {
	b, err := fixtures.Read("salesforce/account_multi_update.json")
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.TrimSpace(b) // the event is the JSON value, not the file's final newline
	ev := load(t, "account_multi_update.json")
	if string(ev.Raw) != string(b) || !strings.Contains(string(ev.Raw), "commitNumber") {
		t.Fatalf("raw = %s, want the event as delivered", ev.Raw)
	}
}

// One CDC event naming two Accounts becomes two changes, and each keeps
// the whole event; so does an event the adapter parks as untranslatable.
func TestSourceAttachesTheRawEventToEachChange(t *testing.T) {
	multi, err := fixtures.Read("salesforce/account_multi_update.json")
	if err != nil {
		t.Fatal(err)
	}
	multi = bytes.TrimSpace(multi)
	broken := load(t, "opportunity_gap_update.json") // its re-read fails: the org has no such Opportunity
	src := salesforce.Source{Events: []salesforce.ChangeEvent{load(t, "account_multi_update.json"), broken}, Translator: newTranslator(salesforce.NewFakeOrg())}
	var got []canonical.SourceChange
	if err := src.Run(context.Background(), func(c canonical.SourceChange) error { got = append(got, c); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) < 3 {
		t.Fatalf("got %d changes, want the two Accounts and the parked Opportunity", len(got))
	}
	for _, c := range got[:2] {
		if string(c.Raw) != string(multi) {
			t.Errorf("%s raw = %s, want the whole event", c.SourceEventID, c.Raw)
		}
	}
	last := got[len(got)-1]
	if last.Kind != canonical.KindUntranslatable || string(last.Raw) != string(broken.Raw) {
		t.Errorf("parked change = %+v, want it to keep the event it could not translate", last)
	}
}

// An event built in code has no bytes as received; Body encodes it in
// the shape Salesforce sends, header and fields side by side.
func TestBodyEncodesAnEventBuiltInCode(t *testing.T) {
	ev := salesforce.ChangeEvent{Header: salesforce.ChangeEventHeader{EntityName: "Account", RecordIDs: []string{acmeAccount}},
		Fields: map[string]any{"Name": "Acme Inc"}}
	var back salesforce.ChangeEvent
	if err := json.Unmarshal(ev.Body(), &back); err != nil {
		t.Fatal(err)
	}
	if back.Header.EntityName != "Account" || back.Fields["Name"] != "Acme Inc" {
		t.Fatalf("Body() = %s, want header and fields to round-trip", ev.Body())
	}
}

func request(t *testing.T, res canonical.WriteResult) (canonical.VendorRequest, map[string]any) {
	t.Helper()
	if res.Request == nil {
		t.Fatal("the writer returned no request")
	}
	var body map[string]any
	if err := json.Unmarshal(res.Request.Body, &body); err != nil {
		t.Fatalf("request body %s: %v", res.Request.Body, err)
	}
	return *res.Request, body
}

// The request is the REST call the org stands in for: an upsert on the
// External ID, or an update by Id for an Account the PBC linked.
func TestWriterReturnsTheRequestItSent(t *testing.T) {
	org := salesforce.NewFakeOrg()
	res, err := salesforce.Writer{Org: org}.Apply(context.Background(), write("org_01JF8Y2C3D4E5F6G7H8J9K0M1N"))
	if err != nil {
		t.Fatal(err)
	}
	req, body := request(t, res)
	if req.Method != "PATCH" || req.Path != "/sobjects/Account/Canonical_Id__c/org_01JF8Y2C3D4E5F6G7H8J9K0M1N" || body["NumberOfEmployees"] != 51.0 {
		t.Fatalf("upsert request = %s %s %s", req.Method, req.Path, req.Body)
	}

	org.Put("Account", acmeAccount, map[string]any{"Name": "Acme Inc"})
	linked := write("org_01JF8Y2C3D4E5F6G7H8J9K0M1N")
	linked.ExternalID = acmeAccount
	res, err = salesforce.Writer{Org: org}.Apply(context.Background(), linked)
	if err != nil {
		t.Fatal(err)
	}
	req, body = request(t, res)
	if req.Path != "/sobjects/Account/"+acmeAccount || body["Canonical_Id__c"] != "org_01JF8Y2C3D4E5F6G7H8J9K0M1N" {
		t.Fatalf("update request = %s %s", req.Path, req.Body)
	}
}

func TestWriterReturnsTheRequestWithAFailure(t *testing.T) {
	org := salesforce.NewFakeOrg()
	org.FailNext(&salesforce.APIError{Status: 503, ErrorCode: "SERVER_UNAVAILABLE", Message: "down"})
	res, err := salesforce.Writer{Org: org}.Apply(context.Background(), write("org_X"))
	if err == nil {
		t.Fatal("want the scripted failure")
	}
	if req, _ := request(t, res); req.Path != "/sobjects/Account/Canonical_Id__c/org_X" {
		t.Fatalf("request = %+v", req)
	}
}

func onlyRead(t *testing.T, c canonical.SourceChange) canonical.VendorRead {
	t.Helper()
	if len(c.Reads) != 1 {
		t.Fatalf("reads = %+v, want one fetch", c.Reads)
	}
	return c.Reads[0]
}

// A GAP event carries no values, so the adapter fetches the record; the
// change keeps that fetch and the record Salesforce returned.
func TestGapEventKeepsTheRecordFetch(t *testing.T) {
	c := translateOne(t, newTranslator(orgWithOpportunity()), "opportunity_gap_update.json")
	r := onlyRead(t, c)
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatal(err)
	}
	if r.Method != "GET" || r.Path != "/sobjects/Opportunity/"+acmeOpp || r.Status != 200 || body["StageName"] != "Closed Won" {
		t.Fatalf("read = %+v", r)
	}
}

// An UPDATE without AccountId makes the adapter fetch the Opportunity for it.
func TestUpdateWithoutAccountIdKeepsTheFetch(t *testing.T) {
	c := translateOne(t, newTranslator(orgWithOpportunity()), "opportunity_closed_won.json")
	if r := onlyRead(t, c); r.Path != "/sobjects/Opportunity/"+acmeOpp || !strings.Contains(string(r.Body), acmeAccount) {
		t.Fatalf("read = %+v, want the Opportunity with its AccountId", r)
	}
}

func TestEventCarryingEverythingFetchesNothing(t *testing.T) {
	c := translateOne(t, newTranslator(salesforce.NewFakeOrg()), "account_create.json")
	if len(c.Reads) != 0 {
		t.Fatalf("reads = %+v, want none", c.Reads)
	}
}

// The fetch that failed is why the event is parked, so the parked change
// keeps it: Salesforce's status and error body, or only the error when
// there was no answer.
func TestFailedFetchStaysOnTheParkedChange(t *testing.T) {
	org := salesforce.NewFakeOrg() // no such Opportunity: the fetch is a 404
	src := salesforce.Source{Events: []salesforce.ChangeEvent{load(t, "opportunity_gap_update.json")}, Translator: newTranslator(org)}
	var got []canonical.SourceChange
	if err := src.Run(context.Background(), func(c canonical.SourceChange) error { got = append(got, c); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != canonical.KindUntranslatable {
		t.Fatalf("got %+v, want one parked change", got)
	}
	if r := onlyRead(t, got[0]); r.Status != 404 || !strings.Contains(string(r.Body), "NOT_FOUND") {
		t.Fatalf("read = %+v, want the 404 and its error body", r)
	}

	org.FailNext(errors.New("connection reset by peer"))
	got = nil
	if err := src.Run(context.Background(), func(c canonical.SourceChange) error { got = append(got, c); return nil }); err != nil {
		t.Fatal(err)
	}
	if r := onlyRead(t, got[0]); r.Status != 0 || len(r.Body) != 0 || !strings.Contains(r.Error, "connection reset") {
		t.Fatalf("read = %+v, want only the error", r)
	}
}
