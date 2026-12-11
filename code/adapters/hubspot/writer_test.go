package hubspot_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"doit-pbc/adapters/hubspot"
	"doit-pbc/canonical"
)

const orgID = "org_01JF8Y2C3D4E5F6G7H8J9K0M1N"

func newWriter(t *testing.T, timeout time.Duration) (hubspot.Writer, *hubspot.FakeAPI) {
	t.Helper()
	api := hubspot.NewFakeAPI()
	t.Cleanup(api.Close)
	return hubspot.Writer{BaseURL: api.URL(), HTTP: &http.Client{Timeout: timeout}}, api
}

func lifecycleWrite(stage canonical.LifecycleStage) canonical.OutboundWrite {
	return canonical.OutboundWrite{Target: "hubspot", Entity: canonical.EntityOrganization, CanonicalID: orgID,
		Fields: map[canonical.Field]string{canonical.FieldLifecycleStage: string(stage), canonical.FieldName: "Acme Inc", canonical.FieldPrimaryDomain: "acme.com"}}
}

func vendorErr(t *testing.T, err error) *canonical.VendorError {
	t.Helper()
	var ve *canonical.VendorError
	if !errors.As(err, &ve) {
		t.Fatalf("err = %v, want *canonical.VendorError", err)
	}
	return ve
}

func TestWriterUpsertCreatesThenUpdates(t *testing.T) {
	w, api := newWriter(t, time.Second)
	r1, err := w.Apply(context.Background(), lifecycleWrite(canonical.StageActiveDeal))
	if err != nil {
		t.Fatal(err)
	}
	r2, err := w.Apply(context.Background(), lifecycleWrite(canonical.StageCustomer))
	if err != nil {
		t.Fatal(err)
	}
	if !r1.Created || r2.Created || r1.ExternalID != r2.ExternalID || r1.ObjectType != "company" {
		t.Fatalf("results = %+v / %+v", r1, r2)
	}
	if api.CompanyCount() != 1 {
		t.Fatalf("companies = %d, want 1", api.CompanyCount())
	}
	c := api.Company(r1.ExternalID)
	if c["lifecyclestage"] != "customer" || c["canonical_id"] != orgID || c["domain"] != "acme.com" {
		t.Fatalf("company = %v", c)
	}
}

func TestWriter429IsRetryableWithRetryAfter(t *testing.T) {
	w, api := newWriter(t, time.Second)
	api.FailNext(hubspot.Failure{Status: 429, RetryAfter: "10"})
	_, err := w.Apply(context.Background(), lifecycleWrite(canonical.StageCustomer))
	ve := vendorErr(t, err)
	if ve.Kind != canonical.ErrRetryable || ve.RetryAfter != 10*time.Second || ve.Status != 429 {
		t.Fatalf("vendor error = %+v", ve)
	}
	if api.CompanyCount() != 0 {
		t.Fatal("a rejected request must not create anything")
	}
}

func TestWriter503IsRetryable(t *testing.T) {
	w, api := newWriter(t, time.Second)
	api.FailNext(hubspot.Failure{Status: 503})
	_, err := w.Apply(context.Background(), lifecycleWrite(canonical.StageCustomer))
	if ve := vendorErr(t, err); ve.Kind != canonical.ErrRetryable || ve.Status != 503 {
		t.Fatalf("vendor error = %+v", ve)
	}
}

func TestWriterTimeoutIsRetryable(t *testing.T) {
	w, api := newWriter(t, 50*time.Millisecond)
	api.FailNext(hubspot.Failure{Delay: 200 * time.Millisecond})
	_, err := w.Apply(context.Background(), lifecycleWrite(canonical.StageCustomer))
	if ve := vendorErr(t, err); ve.Kind != canonical.ErrRetryable {
		t.Fatalf("vendor error = %+v", ve)
	}
}

func TestWriter400IsValidation(t *testing.T) {
	w, api := newWriter(t, time.Second)
	api.FailNext(hubspot.Failure{Status: 400})
	_, err := w.Apply(context.Background(), lifecycleWrite(canonical.StageCustomer))
	if ve := vendorErr(t, err); ve.Kind != canonical.ErrValidation {
		t.Fatalf("vendor error = %+v", ve)
	}
}

func TestWriterNeverWritesIndustry(t *testing.T) {
	w, api := newWriter(t, time.Second)
	wr := lifecycleWrite(canonical.StageCustomer)
	wr.Fields[canonical.FieldIndustrySector] = string(canonical.SectorTechnology)
	r, err := w.Apply(context.Background(), wr)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := api.Company(r.ExternalID)["industry"]; ok {
		t.Fatal("a sector cannot be expanded back to a HubSpot industry; it must never be written")
	}
}

func TestOwnWritesQueueEchoWebhooks(t *testing.T) {
	w, api := newWriter(t, time.Second)
	r, _ := w.Apply(context.Background(), lifecycleWrite(canonical.StageCustomer))
	var sawLifecycle bool
	for _, ev := range api.Webhooks() {
		if ev.PropertyName == "lifecyclestage" && ev.PropertyValue == "customer" && ev.SourceID == "integration:4242" && ev.ObjectID != 0 {
			sawLifecycle = true
		}
	}
	if !sawLifecycle {
		t.Fatalf("expected an echo webhook for company %s", r.ExternalID)
	}
	if len(api.Webhooks()) != 0 {
		t.Fatal("Webhooks() should drain the queue")
	}
}

// A company the PBC linked (rather than created) has no canonical_id yet,
// so the write must go to its record id and stamp the id, never upsert on
// canonical_id and create a second company.
func TestWriterUpdatesLinkedCompanyByID(t *testing.T) {
	w, api := newWriter(t, time.Second)
	api.PutCompany("9001", map[string]string{"name": "Acme", "domain": "acme.com", "lifecyclestage": "salesqualifiedlead"})
	wr := lifecycleWrite(canonical.StageCustomer)
	wr.ExternalID = "9001"
	r, err := w.Apply(context.Background(), wr)
	if err != nil {
		t.Fatal(err)
	}
	if r.ExternalID != "9001" || r.Created || api.CompanyCount() != 1 {
		t.Fatalf("result %+v, companies %d; want company 9001 updated in place", r, api.CompanyCount())
	}
	if c := api.Company("9001"); c["canonical_id"] != orgID || c["lifecyclestage"] != "customer" {
		t.Fatalf("company = %v, want canonical_id stamped and lifecycle customer", c)
	}
}

func TestWriterUpdateOfMissingCompanyIsNotFound(t *testing.T) {
	w, _ := newWriter(t, time.Second)
	wr := lifecycleWrite(canonical.StageCustomer)
	wr.ExternalID = "424242"
	_, err := w.Apply(context.Background(), wr)
	if ve := vendorErr(t, err); ve.Kind != canonical.ErrNotFound {
		t.Fatalf("vendor error = %+v, want NOT_FOUND", ve)
	}
}

// A field the writer has no HubSpot property for must fail the write, not
// be skipped while the row is marked DELIVERED. Industry is the one
// deliberate exception (TestWriterNeverWritesIndustry).
func TestWriterRefusesFieldItCannotMap(t *testing.T) {
	for name, edit := range map[string]func(canonical.OutboundWrite){
		"unmapped field":    func(w canonical.OutboundWrite) { w.Fields[canonical.FieldEmployeeBand] = "51-200" },
		"unknown lifecycle": func(w canonical.OutboundWrite) { w.Fields[canonical.FieldLifecycleStage] = "BOGUS" },
	} {
		w, api := newWriter(t, time.Second)
		wr := lifecycleWrite(canonical.StageCustomer)
		edit(wr)
		_, err := w.Apply(context.Background(), wr)
		if err == nil {
			t.Fatalf("%s: write succeeded", name)
		}
		if ve := vendorErr(t, err); ve.Kind != canonical.ErrValidation {
			t.Fatalf("%s: vendor error = %+v, want VALIDATION", name, ve)
		}
		if api.CompanyCount() != 0 {
			t.Fatalf("%s: a partial write reached HubSpot", name)
		}
	}
}
