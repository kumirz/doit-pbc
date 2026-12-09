package salesforce_test

import (
	"context"
	"errors"
	"testing"

	"doit-pbc/adapters/salesforce"
	"doit-pbc/canonical"
)

func TestClassifyError(t *testing.T) {
	cases := []struct {
		status int
		code   string
		want   canonical.ErrorKind
	}{
		{403, "REQUEST_LIMIT_EXCEEDED", canonical.ErrRetryable},
		{400, "UNABLE_TO_LOCK_ROW", canonical.ErrRetryable},
		{503, "SERVER_UNAVAILABLE", canonical.ErrRetryable},
		{400, "INVALID_OR_NULL_FOR_RESTRICTED_PICKLIST", canonical.ErrPicklist},
		{400, "DUPLICATES_DETECTED", canonical.ErrDuplicateRule},
		{403, "INSUFFICIENT_ACCESS_OR_READONLY", canonical.ErrPermission},
		{400, "FIELD_CUSTOM_VALIDATION_EXCEPTION", canonical.ErrValidation},
		{400, "STRING_TOO_LONG", canonical.ErrValue},
		{404, "NOT_FOUND", canonical.ErrNotFound},
	}
	for _, c := range cases {
		if got := salesforce.ClassifyError(c.status, c.code); got != c.want {
			t.Errorf("ClassifyError(%d, %s) = %s, want %s", c.status, c.code, got, c.want)
		}
	}
}

func write(id string) canonical.OutboundWrite {
	return canonical.OutboundWrite{Target: salesforce.System, Entity: canonical.EntityOrganization, CanonicalID: id,
		Fields: map[canonical.Field]string{canonical.FieldEmployeeBand: string(canonical.Band51To200)}}
}

func TestWriterUpsertsOnCanonicalID(t *testing.T) {
	org := salesforce.NewFakeOrg()
	w := salesforce.Writer{Org: org}
	r1, err := w.Apply(context.Background(), write("org_01JF8Y2C3D4E5F6G7H8J9K0M1N"))
	if err != nil {
		t.Fatal(err)
	}
	r2, err := w.Apply(context.Background(), write("org_01JF8Y2C3D4E5F6G7H8J9K0M1N"))
	if err != nil {
		t.Fatal(err)
	}
	if !r1.Created || r2.Created || r1.ExternalID != r2.ExternalID || r1.ObjectType != "Account" {
		t.Fatalf("results = %+v / %+v, want one created Account", r1, r2)
	}
	if n := org.Count("Account"); n != 1 {
		t.Fatalf("accounts = %d, want 1", n)
	}
	rec, _ := org.Get(context.Background(), "Account", r1.ExternalID)
	if rec["NumberOfEmployees"] != 51 {
		t.Fatalf("NumberOfEmployees = %v, want the band's lower bound 51", rec["NumberOfEmployees"])
	}
}

func TestWriterClassifiesVendorErrors(t *testing.T) {
	org := salesforce.NewFakeOrg()
	org.FailNext(&salesforce.APIError{Status: 403, ErrorCode: "REQUEST_LIMIT_EXCEEDED", Message: "TotalRequests Limit exceeded."})
	_, err := salesforce.Writer{Org: org}.Apply(context.Background(), write("org_X"))
	var ve *canonical.VendorError
	if !errors.As(err, &ve) || ve.Kind != canonical.ErrRetryable || ve.Status != 403 {
		t.Fatalf("err = %v, want a RETRYABLE VendorError with status 403", err)
	}
}

// An Account the PBC linked has no Canonical_Id__c yet: the write updates
// it by Id and stamps the External ID, instead of creating a second Account.
func TestWriterUpdatesLinkedAccountByID(t *testing.T) {
	org := salesforce.NewFakeOrg()
	org.Put("Account", acmeAccount, map[string]any{"Name": "Acme Inc"})
	wr := write("org_01JF8Y2C3D4E5F6G7H8J9K0M1N")
	wr.ExternalID = acmeAccount
	r, err := salesforce.Writer{Org: org}.Apply(context.Background(), wr)
	if err != nil {
		t.Fatal(err)
	}
	if r.ExternalID != acmeAccount || r.Created || org.Count("Account") != 1 {
		t.Fatalf("result %+v, accounts %d; want %s updated in place", r, org.Count("Account"), acmeAccount)
	}
	rec, _ := org.Get(context.Background(), "Account", acmeAccount)
	if rec["Canonical_Id__c"] != "org_01JF8Y2C3D4E5F6G7H8J9K0M1N" || rec["NumberOfEmployees"] != 51 {
		t.Fatalf("account = %v", rec)
	}
}
