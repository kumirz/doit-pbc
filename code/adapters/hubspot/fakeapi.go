package hubspot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

// Failure scripts the next request's misbehaviour. Status 0 means answer
// normally (after Delay). ApplyFirst applies the write before failing or
// delaying, like a request that succeeded but whose response was lost.
type Failure struct {
	Status     int
	RetryAfter string
	Delay      time.Duration
	ApplyFirst bool
}

// FakeAPI is an in-process HubSpot CRM v3 API for companies, served over
// real HTTP so the writer exercises status codes, headers and timeouts.
type FakeAPI struct {
	mu        sync.Mutex
	srv       *httptest.Server
	companies map[string]map[string]string
	failures  []Failure
	webhooks  []WebhookEvent
	upserts   []map[string]string
	nextID    int64
	eventSeq  int64
	// Now stamps echo webhooks; tests set it to their fake clock.
	Now func() time.Time
}

// NewFakeAPI starts the fake.
func NewFakeAPI() *FakeAPI {
	f := &FakeAPI{companies: map[string]map[string]string{}, nextID: 1000000, eventSeq: 5000, Now: time.Now}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /crm/v3/objects/companies/batch/upsert", f.batchUpsert)
	mux.HandleFunc("POST /crm/v3/objects/companies/batch/update", f.batchUpdate)
	mux.HandleFunc("GET /crm/v3/objects/companies/{id}", f.getCompany)
	f.srv = httptest.NewServer(mux)
	return f
}

// URL is the fake's base URL.
func (f *FakeAPI) URL() string { return f.srv.URL }

// Close stops the server.
func (f *FakeAPI) Close() { f.srv.Close() }

// PutCompany seeds a company.
func (f *FakeAPI) PutCompany(id string, props map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := map[string]string{}
	for k, v := range props {
		cp[k] = v
	}
	f.companies[id] = cp
}

// Company returns a copy of a company's properties.
func (f *FakeAPI) Company(id string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := map[string]string{}
	for k, v := range f.companies[id] {
		cp[k] = v
	}
	return cp
}

// CompanyCount is the number of companies.
func (f *FakeAPI) CompanyCount() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.companies) }

// Upserts returns the properties of every write input received (upsert or
// update), in order.
func (f *FakeAPI) Upserts() []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]string(nil), f.upserts...)
}

// FailNext scripts the next request.
func (f *FakeAPI) FailNext(fl Failure) {
	f.mu.Lock()
	f.failures = append(f.failures, fl)
	f.mu.Unlock()
}

// Webhooks drains the queued webhook events (echoes of writes).
func (f *FakeAPI) Webhooks() []WebhookEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.webhooks
	f.webhooks = nil
	return out
}

func (f *FakeAPI) nextFailure() (Failure, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.failures) == 0 {
		return Failure{}, false
	}
	fl := f.failures[0]
	f.failures = f.failures[1:]
	return fl, true
}

func writeError(w http.ResponseWriter, fl Failure) {
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	if fl.RetryAfter != "" {
		w.Header().Set("Retry-After", fl.RetryAfter)
	}
	w.WriteHeader(fl.Status)
	body := map[string]any{"status": "error", "message": "internal error", "category": "INTERNAL_ERROR", "correlationId": "b8f1c3e0-0000-4000-8000-000000000001"}
	switch {
	case fl.Status == 429:
		body = map[string]any{"status": "error", "message": "You have reached your secondly limit.", "errorType": "RATE_LIMIT",
			"correlationId": "b8f1c3e0-0000-4000-8000-000000000002", "policyName": "SECONDLY"}
	case fl.Status == 400:
		body = map[string]any{"status": "error", "message": "Property values were not valid", "category": "VALIDATION_ERROR",
			"correlationId": "b8f1c3e0-0000-4000-8000-000000000003"}
	}
	_ = json.NewEncoder(w).Encode(body)
}

// batchUpdate mimics POST /crm/v3/objects/companies/batch/update: update
// existing companies by record id; an unknown id is a 404.
func (f *FakeAPI) batchUpdate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Inputs []struct {
			ID         string            `json:"id"`
			Properties map[string]string `json:"properties"`
		} `json:"inputs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, Failure{Status: 400})
		return
	}
	fl, failing := f.nextFailure()
	if failing && !fl.ApplyFirst && fl.Status != 0 {
		time.Sleep(fl.Delay)
		writeError(w, fl)
		return
	}
	var results []map[string]any
	for _, in := range req.Inputs {
		f.mu.Lock()
		_, ok := f.companies[in.ID]
		f.mu.Unlock()
		if !ok {
			w.Header().Set("Content-Type", "application/json;charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "error", "message": "Object not found. objectId are usually numeric.", "category": "OBJECT_NOT_FOUND"})
			return
		}
		results = append(results, f.update(in.ID, in.Properties))
	}
	if failing {
		time.Sleep(fl.Delay)
		if fl.Status != 0 {
			writeError(w, fl)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "COMPLETE", "results": results})
}

func (f *FakeAPI) update(id string, in map[string]string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserts = append(f.upserts, in)
	props := f.companies[id]
	for k, v := range in {
		if props[k] != v {
			props[k] = v
			f.queue(id, "company.propertyChange", k, v)
		}
	}
	out := map[string]string{}
	for k, v := range props {
		out[k] = v
	}
	return map[string]any{"id": id, "properties": out, "archived": false}
}

type upsertInput struct {
	IDProperty string            `json:"idProperty"`
	ID         string            `json:"id"`
	Properties map[string]string `json:"properties"`
}

func (f *FakeAPI) batchUpsert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Inputs []upsertInput `json:"inputs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, Failure{Status: 400})
		return
	}
	fl, failing := f.nextFailure()
	if failing && !fl.ApplyFirst && fl.Status != 0 {
		time.Sleep(fl.Delay)
		writeError(w, fl)
		return
	}
	var results []map[string]any
	if !failing || fl.ApplyFirst || fl.Status == 0 {
		for _, in := range req.Inputs {
			if in.IDProperty != "canonical_id" {
				writeError(w, Failure{Status: 400})
				return
			}
			results = append(results, f.apply(in))
		}
	}
	if failing {
		time.Sleep(fl.Delay)
		if fl.Status != 0 {
			writeError(w, fl)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "COMPLETE", "results": results})
}

// apply upserts one company by its unique canonical_id property and queues
// the webhook events HubSpot would send for the change.
func (f *FakeAPI) apply(in upsertInput) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserts = append(f.upserts, in.Properties)
	var id string
	for cid, props := range f.companies {
		if props["canonical_id"] == in.ID {
			id = cid
		}
	}
	created := id == ""
	if created {
		f.nextID++
		id = fmt.Sprint(f.nextID)
		f.companies[id] = map[string]string{"canonical_id": in.ID}
		f.queue(id, "company.creation", "", "")
	}
	props := f.companies[id]
	for k, v := range in.Properties {
		if props[k] != v {
			props[k] = v
			f.queue(id, "company.propertyChange", k, v)
		}
	}
	out := map[string]string{}
	for k, v := range props {
		out[k] = v
	}
	return map[string]any{"id": id, "properties": out, "new": created, "archived": false}
}

func (f *FakeAPI) queue(id, subType, prop, value string) {
	f.eventSeq++
	var objID int64
	fmt.Sscan(id, &objID)
	f.webhooks = append(f.webhooks, WebhookEvent{
		EventID: f.eventSeq, SubscriptionID: 2716224, PortalID: 62515, AppID: AppID, OccurredAt: f.Now().UnixMilli(),
		SubscriptionType: subType, ObjectID: objID, PropertyName: prop, PropertyValue: value,
		ChangeSource: "INTEGRATION", SourceID: ownSourceID,
	})
}

func (f *FakeAPI) getCompany(w http.ResponseWriter, r *http.Request) {
	if fl, failing := f.nextFailure(); failing {
		time.Sleep(fl.Delay)
		if fl.Status != 0 {
			writeError(w, fl)
			return
		}
	}
	id := strings.TrimSpace(r.PathValue("id"))
	f.mu.Lock()
	props, ok := f.companies[id]
	out := map[string]string{}
	for k, v := range props {
		out[k] = v
	}
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "error", "message": "Object not found.", "category": "OBJECT_NOT_FOUND"})
		return
	}
	w.Header().Set("Content-Type", "application/json;charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "properties": out, "archived": false})
}
