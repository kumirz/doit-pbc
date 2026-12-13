package hubspot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"doit-pbc/canonical"
)

// Writer applies canonical writes to HubSpot companies with the CRM v3
// batch APIs: update by record id when the company is known, otherwise
// upsert keyed on idProperty=canonical_id, so a retry after a lost response
// updates the same company instead of creating a second one.
type Writer struct {
	BaseURL string
	HTTP    *http.Client
}

// System returns the system this writer serves.
func (Writer) System() canonical.SystemID { return System }

// Apply upserts the company holding the canonical id.
func (w Writer) Apply(ctx context.Context, ow canonical.OutboundWrite) (canonical.WriteResult, error) {
	if ow.Entity != canonical.EntityOrganization {
		return canonical.WriteResult{}, &canonical.VendorError{Kind: canonical.ErrValidation, Message: "hubspot writer: only organizations in this slice"}
	}
	props := map[string]string{}
	for f, v := range ow.Fields {
		switch f {
		case canonical.FieldName:
			props["name"] = v
		case canonical.FieldPrimaryDomain:
			props["domain"] = v
		case canonical.FieldLifecycleStage:
			hs, ok := lifecycleOut[canonical.LifecycleStage(v)]
			if !ok {
				return canonical.WriteResult{}, &canonical.VendorError{Kind: canonical.ErrValidation, Message: fmt.Sprintf("hubspot writer: no lifecyclestage for %q", v)}
			}
			props["lifecyclestage"] = hs
		case canonical.FieldIndustrySector:
			// Never written: a sector cannot be expanded back to one of
			// HubSpot's ~150 values.
		default:
			// Refuse rather than skip: a skipped field would be marked
			// DELIVERED without ever reaching HubSpot.
			return canonical.WriteResult{}, &canonical.VendorError{Kind: canonical.ErrValidation, Message: fmt.Sprintf("hubspot writer: no company property for %s", f)}
		}
	}
	// A known company is updated by record id, stamping canonical_id: one the
	// PBC linked has never carried it, so an upsert on it would create a
	// duplicate. An unknown one is upserted on canonical_id, which makes a
	// retry after a lost response update the company the first try created.
	path, input := "/crm/v3/objects/companies/batch/upsert", map[string]any{"idProperty": "canonical_id", "id": ow.CanonicalID, "properties": props}
	if ow.ExternalID != "" {
		props["canonical_id"] = ow.CanonicalID
		path, input = "/crm/v3/objects/companies/batch/update", map[string]any{"id": ow.ExternalID, "properties": props}
	}
	body, _ := json.Marshal(map[string]any{"inputs": []map[string]any{input}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return canonical.WriteResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	sent := &canonical.VendorRequest{Method: http.MethodPost, Path: path, Body: body}
	hc := w.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return canonical.WriteResult{Request: sent}, classifyTransport(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return canonical.WriteResult{Request: sent}, classifyStatus(resp)
	}
	var out struct {
		Results []struct {
			ID  string `json:"id"`
			New bool   `json:"new"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Results) != 1 {
		return canonical.WriteResult{Request: sent}, &canonical.VendorError{Kind: canonical.ErrRetryable, Status: resp.StatusCode, Message: "hubspot: unreadable upsert response"}
	}
	return canonical.WriteResult{ExternalID: out.Results[0].ID, ObjectType: "company", Created: out.Results[0].New, Request: sent}, nil
}

// classifyTransport turns a network failure into a canonical error. A
// timeout is retryable: the upsert key makes a repeat harmless even if the
// first request was applied.
func classifyTransport(err error) error {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return &canonical.VendorError{Kind: canonical.ErrRetryable, Message: "hubspot: timeout: " + err.Error()}
	}
	return &canonical.VendorError{Kind: canonical.ErrRetryable, Message: "hubspot: transport: " + err.Error()}
}

// classifyStatus turns an HTTP error response into a canonical error.
func classifyStatus(resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	ve := &canonical.VendorError{Status: resp.StatusCode, Message: fmt.Sprintf("hubspot %d: %s", resp.StatusCode, bytes.TrimSpace(msg))}
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		ve.Kind = canonical.ErrRetryable
		if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
			ve.RetryAfter = time.Duration(s) * time.Second
		}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		ve.Kind = canonical.ErrPermission
	case resp.StatusCode == http.StatusNotFound:
		ve.Kind = canonical.ErrNotFound
	case resp.StatusCode == http.StatusConflict:
		ve.Kind = canonical.ErrDuplicateRule
	default:
		ve.Kind = canonical.ErrValidation
	}
	return ve
}
