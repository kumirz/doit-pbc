package hubspot_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"doit-pbc/adapters/hubspot"
	"doit-pbc/canonical"
	"doit-pbc/fixtures"
)

// HubSpot posts a batch; each event keeps its own bytes, including
// properties this adapter does not read.
func TestWebhookEventKeepsItsBytesAsReceived(t *testing.T) {
	first := `{"eventId": 1, "objectId": 9001, "subscriptionType": "company.propertyChange", "propertyName": "name", "propertyValue": "Acme", "occurredAt": 1796807700000, "newInSomeLaterVersion": true}`
	second := `{"eventId":2,"objectId":9002,"subscriptionType":"company.creation","occurredAt":1796807700000}`
	var evs []hubspot.WebhookEvent
	if err := json.Unmarshal([]byte("[ "+first+",\n  "+second+" ]"), &evs); err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 || string(evs[0].Raw) != first || string(evs[1].Raw) != second {
		t.Fatalf("raw = %q / %q, want each event as sent", evs[0].Raw, evs[1].Raw)
	}
	if evs[0].EventID != 1 || evs[0].PropertyValue != "Acme" || evs[1].SubscriptionType != "company.creation" {
		t.Fatalf("decoded = %+v", evs)
	}
}

// Every change the source emits carries the event it came from: one it
// translated, one it parked as untranslatable, and one the fake API built
// in code, which is encoded as it would have been sent.
func TestWebhookSourceAttachesTheRawEventToEachChange(t *testing.T) {
	tr, _ := translator(t)
	fixture, err := fixtures.Read("hubspot/webhook_name_change.json")
	if err != nil {
		t.Fatal(err)
	}
	fixture = bytes.TrimSpace(fixture) // the event is the JSON value, not the file's final newline
	built := lifecycleChange("customer")
	untranslatable := hubspot.WebhookEvent{EventID: 88, SubscriptionType: "company.deletion", ObjectID: 9001, OccurredAt: 1796812200000}
	src := hubspot.WebhookSource{Events: []hubspot.WebhookEvent{load(t, "webhook_name_change.json"), built, untranslatable}, Translator: tr}
	var got []canonical.SourceChange
	if err := src.Run(context.Background(), func(c canonical.SourceChange) error { got = append(got, c); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d changes, want 3", len(got))
	}
	if string(got[0].Raw) != string(fixture) {
		t.Errorf("translated change raw = %s, want the fixture as delivered: %s", got[0].Raw, fixture)
	}
	want, _ := json.Marshal(built)
	if string(got[1].Raw) != string(want) {
		t.Errorf("built event raw = %s, want %s", got[1].Raw, want)
	}
	if got[2].Kind != canonical.KindUntranslatable || !json.Valid(got[2].Raw) || len(got[2].Raw) == 0 {
		t.Errorf("untranslatable change = %+v, want it to keep the event it could not translate", got[2])
	}
}

func sentRequest(t *testing.T, res canonical.WriteResult) (canonical.VendorRequest, map[string]any) {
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

// The request comes back with the result: an upsert on canonical_id for
// a company the PBC has no id for, an update by id for one it has.
func TestWriterReturnsTheRequestItSent(t *testing.T) {
	w, _ := newWriter(t, time.Second)
	created, err := w.Apply(context.Background(), lifecycleWrite(canonical.StageActiveDeal))
	if err != nil {
		t.Fatal(err)
	}
	req, body := sentRequest(t, created)
	if req.Method != http.MethodPost || req.Path != "/crm/v3/objects/companies/batch/upsert" {
		t.Fatalf("first request = %s %s, want the upsert", req.Method, req.Path)
	}
	input := body["inputs"].([]any)[0].(map[string]any)
	if input["idProperty"] != "canonical_id" || input["id"] != orgID || input["properties"].(map[string]any)["lifecyclestage"] != "opportunity" {
		t.Fatalf("upsert body = %s", req.Body)
	}

	update := lifecycleWrite(canonical.StageCustomer)
	update.ExternalID = created.ExternalID
	updated, err := w.Apply(context.Background(), update)
	if err != nil {
		t.Fatal(err)
	}
	req, body = sentRequest(t, updated)
	input = body["inputs"].([]any)[0].(map[string]any)
	if req.Path != "/crm/v3/objects/companies/batch/update" || input["id"] != created.ExternalID {
		t.Fatalf("second request = %s %s", req.Path, req.Body)
	}
}

// A failed write is when the request matters most, so it comes back with
// the error too.
func TestWriterReturnsTheRequestWithAFailure(t *testing.T) {
	w, api := newWriter(t, time.Second)
	api.FailNext(hubspot.Failure{Status: 429, RetryAfter: "1"})
	res, err := w.Apply(context.Background(), lifecycleWrite(canonical.StageCustomer))
	if ve := vendorErr(t, err); ve.Status != 429 {
		t.Fatalf("status = %d, want 429", ve.Status)
	}
	if req, _ := sentRequest(t, res); req.Path != "/crm/v3/objects/companies/batch/upsert" {
		t.Fatalf("request = %+v", req)
	}
}

// A write refused before any request is made has no request to show.
func TestWriterRefusedBeforeSendingReturnsNoRequest(t *testing.T) {
	w, _ := newWriter(t, time.Second)
	bad := lifecycleWrite(canonical.StageCustomer)
	bad.Fields = map[canonical.Field]string{canonical.FieldEmployeeBand: "51-200"}
	res, err := w.Apply(context.Background(), bad)
	if err == nil || res.Request != nil {
		t.Fatalf("result %+v, err %v; want a refusal with no request", res, err)
	}
}
