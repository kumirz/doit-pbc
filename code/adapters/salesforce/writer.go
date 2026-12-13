package salesforce

import (
	"context"
	"encoding/json"
	"errors"

	"doit-pbc/canonical"
)

// Writer applies canonical writes to Salesforce by upserting on the
// Canonical_Id__c External ID, so a retry after a lost response can never
// create a second record.
type Writer struct{ Org *FakeOrg }

// System returns the system this writer serves.
func (Writer) System() canonical.SystemID { return System }

// Apply upserts the Account holding the canonical id.
func (w Writer) Apply(_ context.Context, ow canonical.OutboundWrite) (canonical.WriteResult, error) {
	if ow.Entity != canonical.EntityOrganization {
		return canonical.WriteResult{}, &canonical.VendorError{Kind: canonical.ErrValidation, Message: "salesforce writer: only organizations in this slice"}
	}
	fields := map[string]any{}
	for f, v := range ow.Fields {
		switch f {
		case canonical.FieldName:
			fields["Name"] = v
		case canonical.FieldPrimaryDomain:
			fields["Website"] = "https://" + v
		case canonical.FieldEmployeeBand:
			fields["NumberOfEmployees"] = canonical.EmployeeBand(v).LowerBound() // lossy: a band becomes its lower bound
		case canonical.FieldCountryCode:
			fields["BillingCountryCode"] = v
		}
	}
	// A known Account is updated by Id, stamping Canonical_Id__c (one the PBC
	// linked has never carried it); an unknown one is upserted on it.
	// The request kept for the outbox is the REST call each FakeOrg method
	// stands in for.
	if ow.ExternalID != "" {
		fields["Canonical_Id__c"] = ow.CanonicalID
		sent := patch("/sobjects/Account/"+ow.ExternalID, fields)
		if err := w.Org.UpdateByID("Account", ow.ExternalID, fields); err != nil {
			return canonical.WriteResult{Request: sent}, toVendorError(err)
		}
		return canonical.WriteResult{ExternalID: ow.ExternalID, ObjectType: "Account", Request: sent}, nil
	}
	sent := patch("/sobjects/Account/Canonical_Id__c/"+ow.CanonicalID, fields)
	id, created, err := w.Org.UpsertByExternalID("Account", "Canonical_Id__c", ow.CanonicalID, fields)
	if err != nil {
		return canonical.WriteResult{Request: sent}, toVendorError(err)
	}
	return canonical.WriteResult{ExternalID: id, ObjectType: "Account", Created: created, Request: sent}, nil
}

// patch is a PATCH of these fields to a REST path.
func patch(path string, fields map[string]any) *canonical.VendorRequest {
	body, _ := json.Marshal(fields) // strings and integers always encode
	return &canonical.VendorRequest{Method: "PATCH", Path: path, Body: body}
}

func toVendorError(err error) error {
	var api *APIError
	if errors.As(err, &api) {
		return &canonical.VendorError{Kind: ClassifyError(api.Status, api.ErrorCode), Status: api.Status, Message: api.ErrorCode + ": " + api.Message}
	}
	return &canonical.VendorError{Kind: canonical.ErrRetryable, Message: err.Error()}
}

// ClassifyError sorts a Salesforce error into a canonical error kind, which
// decides whether to retry and who fixes it.
func ClassifyError(status int, errorCode string) canonical.ErrorKind {
	switch errorCode {
	case "REQUEST_LIMIT_EXCEEDED", "UNABLE_TO_LOCK_ROW", "SERVER_UNAVAILABLE", "QUERY_TIMEOUT":
		return canonical.ErrRetryable // REQUEST_LIMIT_EXCEEDED arrives as HTTP 403, not 429
	case "INVALID_OR_NULL_FOR_RESTRICTED_PICKLIST", "INACTIVE_OWNER_OR_USER", "BAD_VALUE_FOR_RESTRICTED_PICKLIST":
		return canonical.ErrPicklist
	case "DUPLICATES_DETECTED", "DUPLICATE_VALUE":
		return canonical.ErrDuplicateRule
	case "INSUFFICIENT_ACCESS_OR_READONLY", "INSUFFICIENT_ACCESS", "INVALID_FIELD_FOR_INSERT_UPDATE":
		return canonical.ErrPermission
	case "FIELD_CUSTOM_VALIDATION_EXCEPTION", "CANNOT_EXECUTE_FLOW_TRIGGER":
		return canonical.ErrValidation
	case "STRING_TOO_LONG", "REQUIRED_FIELD_MISSING", "INVALID_EMAIL_ADDRESS", "NUMBER_OUTSIDE_VALID_RANGE":
		return canonical.ErrValue
	case "NOT_FOUND", "ENTITY_IS_DELETED":
		return canonical.ErrNotFound
	}
	switch {
	case status == 429 || status >= 500:
		return canonical.ErrRetryable
	case status == 404:
		return canonical.ErrNotFound
	case status >= 400:
		return canonical.ErrValidation
	}
	return canonical.ErrRetryable
}
