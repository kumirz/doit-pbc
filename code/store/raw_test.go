package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"doit-pbc/canonical"
)

func rawChange(eventID, raw string) canonical.SourceChange {
	return canonical.SourceChange{Source: "sys-a", SourceEventID: eventID, Kind: canonical.KindOrganizationObserved,
		Subject: canonical.ExternalRef{System: "sys-a", ObjectType: "company", ExternalID: "9001"}, OccurredAt: ft0,
		Origin: canonical.OriginOther, Organization: &canonical.OrganizationPatch{}, Raw: json.RawMessage(raw)}
}

func inboxRaw(t *testing.T, s *Store, eventID string) string {
	t.Helper()
	raw, err := s.InboxRaw(context.Background(), "sys-a", eventID)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The inbox keeps the vendor's event byte for byte, spacing and fields
// the adapter does not read included, and leaves it out of the payload.
func TestInboxKeepsTheRawEventAsReceived(t *testing.T) {
	s := openStore(t)
	sent := `{"eventId": 1001,  "objectId": 9001, "aFieldNobodyReads": [1, 2]}`
	if err := s.Tx(context.Background(), func(tx *Tx) error {
		_, _, err := tx.InsertInbox(rawChange("1001", sent), ft0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := inboxRaw(t, s, "1001"); got != sent {
		t.Fatalf("raw = %s, want the event as sent: %s", got, sent)
	}
	var payload string
	if err := s.db.QueryRow(`SELECT payload FROM inbox WHERE source_event_id = '1001'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload, "aFieldNobodyReads") {
		t.Fatalf("payload carries the raw event: %s", payload)
	}
}

// A redelivery is a duplicate: the first copy's bytes stay.
func TestRedeliveryKeepsTheFirstRawEvent(t *testing.T) {
	s := openStore(t)
	for _, raw := range []string{`{"attemptNumber":0}`, `{"attemptNumber":1}`} {
		if err := s.Tx(context.Background(), func(tx *Tx) error {
			_, _, err := tx.InsertInbox(rawChange("1001", raw), ft0)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if got := inboxRaw(t, s, "1001"); got != `{"attemptNumber":0}` {
		t.Fatalf("raw = %s, want the first delivery's", got)
	}
}

func TestInboxRawIsEmptyWhenNoneWasGiven(t *testing.T) {
	s := openStore(t)
	if err := s.Tx(context.Background(), func(tx *Tx) error {
		_, _, err := tx.InsertInbox(rawChange("1001", ""), ft0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := inboxRaw(t, s, "1001"); got != "" {
		t.Fatalf("raw = %q, want empty", got)
	}
}

func inboxReads(t *testing.T, s *Store, eventID string) string {
	t.Helper()
	reads, err := s.InboxReads(context.Background(), "sys-a", eventID)
	if err != nil {
		t.Fatal(err)
	}
	return reads
}

// The fetches the adapter made while translating are kept beside the
// event, with the vendor's answers; a change that needed none has none.
func TestInboxKeepsTheReadsTheTranslationUsed(t *testing.T) {
	s := openStore(t)
	fetched := rawChange("1001", `{"eventId":1001}`)
	fetched.Reads = []canonical.VendorRead{{Method: "GET", Path: "/companies/9001", Status: 200,
		Body: json.RawMessage(`{"id": "9001", "properties": {"name": "Acme"}}`)}}
	if err := s.Tx(context.Background(), func(tx *Tx) error {
		if _, _, err := tx.InsertInbox(fetched, ft0); err != nil {
			return err
		}
		_, _, err := tx.InsertInbox(rawChange("1002", `{"eventId":1002}`), ft0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var got []canonical.VendorRead
	if err := json.Unmarshal([]byte(inboxReads(t, s, "1001")), &got); err != nil {
		t.Fatal(err)
	}
	// JSON encoding drops the body's insignificant whitespace; the content is the same.
	if len(got) != 1 || got[0].Path != "/companies/9001" || got[0].Status != 200 || string(got[0].Body) != `{"id":"9001","properties":{"name":"Acme"}}` {
		t.Fatalf("reads = %+v, want the one fetch as made", got)
	}
	if r := inboxReads(t, s, "1002"); r != "" {
		t.Fatalf("a change with no fetch has reads %q, want empty", r)
	}
}

// Each attempt replaces the request: the row shows what was last sent.
// Recording a request against an event does nothing: its raw is the
// envelope as published (see TestEventRawIsTheEnvelopeAsPublished).
func TestRecordRequestKeepsTheLastRequestSent(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	var eventID int64
	if err := s.Tx(ctx, func(tx *Tx) error {
		if _, err := tx.EnqueueWrite(canonical.OutboundWrite{Target: "sys-b", Entity: canonical.EntityOrganization, CanonicalID: "org_A",
			Fields: map[canonical.Field]string{canonical.FieldName: "Acme"}}, ft0); err != nil {
			return err
		}
		if _, err := tx.EnqueueEvent("pbc.OrganizationIdentified", "tr", canonical.Subject{Type: canonical.EntityOrganization, ID: "org_A"}, map[string]string{}, ft0); err != nil {
			return err
		}
		return tx.tx.QueryRow(`SELECT id FROM outbox WHERE kind = 'EVENT'`).Scan(&eventID)
	}); err != nil {
		t.Fatal(err)
	}
	ws, err := s.Writes(ctx)
	if err != nil || len(ws) != 1 {
		t.Fatalf("writes = %+v, %v", ws, err)
	}
	if ws[0].Raw != "" {
		t.Fatalf("a write never attempted has raw %q, want empty", ws[0].Raw)
	}
	first := canonical.VendorRequest{Method: "POST", Path: "/first", Body: json.RawMessage(`{"n":1}`)}
	second := canonical.VendorRequest{Method: "POST", Path: "/second", Body: json.RawMessage(`{"n":2}`)}
	for _, r := range []canonical.VendorRequest{first, second} {
		if err := s.RecordRequest(ctx, ws[0].OutboxID, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RecordRequest(ctx, eventID, first); err != nil {
		t.Fatal(err)
	}
	if ws, err = s.Writes(ctx); err != nil {
		t.Fatal(err)
	}
	var got canonical.VendorRequest
	if err := json.Unmarshal([]byte(ws[0].Raw), &got); err != nil {
		t.Fatalf("raw %q is not a request: %v", ws[0].Raw, err)
	}
	if got.Method != "POST" || got.Path != "/second" || string(got.Body) != `{"n":2}` {
		t.Fatalf("raw = %s, want the second request", ws[0].Raw)
	}
	var eventRaw, eventPayload string
	if err := s.db.QueryRow(`SELECT raw, payload FROM outbox WHERE id = ?`, eventID).Scan(&eventRaw, &eventPayload); err != nil {
		t.Fatal(err)
	}
	if eventRaw != eventPayload {
		t.Fatalf("event raw = %q after RecordRequest, want it left as the envelope %q", eventRaw, eventPayload)
	}
}

// An event is published as stored: nothing translates it on the way out,
// so its raw is the envelope, the same bytes as its payload, and the
// bytes the feed serves.
func TestEventRawIsTheEnvelopeAsPublished(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	var env canonical.EventEnvelope
	if err := s.Tx(ctx, func(tx *Tx) error {
		var err error
		env, err = tx.EnqueueEvent("pbc.OrganizationIdentified", "tr", canonical.Subject{Type: canonical.EntityOrganization, ID: "org_A"},
			canonical.OrganizationIdentifiedData{How: "CREATED"}, ft0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var raw, payload string
	if err := s.db.QueryRow(`SELECT raw, payload FROM outbox WHERE kind = 'EVENT'`).Scan(&raw, &payload); err != nil {
		t.Fatal(err)
	}
	if raw == "" || raw != payload {
		t.Fatalf("raw = %q, want the envelope as published: %q", raw, payload)
	}
	var published canonical.EventEnvelope
	if err := json.Unmarshal([]byte(raw), &published); err != nil || published.EventID != env.EventID || published.EventType != "pbc.OrganizationIdentified" {
		t.Fatalf("raw %s does not decode to the published envelope (%v)", raw, err)
	}
}

func TestOpenAddsRawAndReadsToAnOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE inbox (id INTEGER PRIMARY KEY, source TEXT NOT NULL, source_event_id TEXT NOT NULL, subject_key TEXT NOT NULL,
			status TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', payload TEXT NOT NULL, received_at INTEGER NOT NULL,
			UNIQUE (source, source_event_id))`,
		`INSERT INTO inbox (source, source_event_id, subject_key, status, payload, received_at) VALUES ('sys-a', 'old', 'k', 'APPLIED', '{}', 0)`,
		`CREATE TABLE outbox (id INTEGER PRIMARY KEY, kind TEXT NOT NULL CHECK (kind IN ('VENDOR_WRITE', 'EVENT')),
			target TEXT NOT NULL DEFAULT '', subject_id TEXT NOT NULL, sequence INTEGER NOT NULL DEFAULT 0, payload TEXT NOT NULL,
			status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, next_attempt_at INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL)`,
		`INSERT INTO outbox (kind, target, subject_id, payload, status, created_at)
			VALUES ('VENDOR_WRITE', 'sys-b', 'org_OLD', '{"target":"sys-b","canonicalId":"org_OLD","fields":{"name":"Old Co"}}', 'PENDING', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatalf("opening an old database: %v", err)
	}
	defer s.Close()
	if got := inboxRaw(t, s, "old"); got != "" {
		t.Fatalf("old inbox row raw = %q, want empty", got)
	}
	if got := inboxReads(t, s, "old"); got != "" {
		t.Fatalf("old inbox row reads = %q, want empty", got)
	}
	ws, err := s.Writes(context.Background())
	if err != nil || len(ws) != 1 || ws[0].Raw != "" {
		t.Fatalf("old write = %+v, %v; want one with empty raw", ws, err)
	}
}
