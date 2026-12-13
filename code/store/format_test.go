package store

// Internal tests: they swap in a format with a second version and a real
// upgrade step, which the shipped code does not have yet, and read the
// stored rows directly.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"doit-pbc/canonical"
)

var ft0 = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "pbc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// withFormat replaces a format table for one test.
func withFormat[T any](t *testing.T, f *format[T], replacement format[T]) {
	t.Helper()
	saved := *f
	*f = replacement
	t.Cleanup(func() { *f = saved })
}

// renameKey is a v1 to v2 step for a JSON object: the key old becomes new.
func renameKey(doc []byte, old, new string) ([]byte, error) {
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(doc, &m); err != nil {
		return nil, err
	}
	if v, ok := m[old]; ok {
		m[new] = v
		delete(m, old)
	}
	return json.Marshal(m)
}

func storedVersion(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var v int
	if err := s.db.QueryRow(query, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestUpgradeRunsEveryStepInOrder(t *testing.T) {
	f := format[[]byte]{name: "doc", current: 3, steps: map[int]func([]byte) ([]byte, error){
		1: func(b []byte) ([]byte, error) { return append(b, "+2"...), nil },
		2: func(b []byte) ([]byte, error) { return append(b, "+3"...), nil },
	}}
	for v, want := range map[int]string{1: "v+2+3", 2: "v+3", 3: "v"} {
		got, err := f.upgrade([]byte("v"), v)
		if err != nil || string(got) != want {
			t.Errorf("upgrade from %d = %q, %v; want %q", v, got, err, want)
		}
	}
}

func TestUpgradeRefusesWhatItCannotRead(t *testing.T) {
	f := format[[]byte]{name: "doc", current: 3, steps: map[int]func([]byte) ([]byte, error){
		2: func(b []byte) ([]byte, error) { return b, nil },
	}}
	if _, err := f.upgrade(nil, 4); !errors.Is(err, ErrNewerFormat) {
		t.Errorf("a newer format should be ErrNewerFormat, got %v", err)
	}
	if _, err := f.upgrade(nil, 0); err == nil || errors.Is(err, ErrNewerFormat) {
		t.Errorf("format 0 should be invalid, got %v", err)
	}
	if _, err := f.upgrade(nil, 1); err == nil || !strings.Contains(err.Error(), "no upgrade from format 1") {
		t.Errorf("a missing step must fail, not pass the old shape through; got %v", err)
	}
}

// The shipped formats are all at their first version, so every upgrade
// table must be empty: a step for a version that does not exist yet would
// mean a constant was not bumped.
func TestShippedFormatsAreConsistent(t *testing.T) {
	for name, c := range map[string]struct{ cur, steps, want int }{
		"record": {recordFormat.current, len(recordFormat.steps), RecordFormat},
		"write":  {writeFormat.current, len(writeFormat.steps), WriteFormat},
		"event":  {eventFormat.current, len(eventFormat.steps), EventFormat},
	} {
		if c.cur != c.want || c.steps != c.cur-1 {
			t.Errorf("%s format: current %d (constant %d) with %d steps; want one step per version after the first", name, c.cur, c.want, c.steps)
		}
	}
}

func TestNewRowsCarryTheCurrentFormat(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	err := s.Tx(ctx, func(tx *Tx) error {
		if err := tx.PutRecord("org_1", Record{Entity: canonical.EntityOrganization, Fields: map[canonical.Field]string{"name": "Acme"}}, ft0); err != nil {
			return err
		}
		if _, err := tx.EnqueueWrite(canonical.OutboundWrite{Target: "sys-b", CanonicalID: "org_1", Fields: map[canonical.Field]string{"name": "Acme"}}, ft0); err != nil {
			return err
		}
		_, err := tx.EnqueueEvent("pbc.Test", "tr", canonical.Subject{Type: canonical.EntityOrganization, ID: "org_1"}, map[string]string{}, ft0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if v := storedVersion(t, s, `SELECT format_version FROM canonical_record WHERE canonical_id = 'org_1'`); v != RecordFormat {
		t.Errorf("record format = %d, want %d", v, RecordFormat)
	}
	if v := storedVersion(t, s, `SELECT format_version FROM outbox WHERE kind = 'VENDOR_WRITE'`); v != WriteFormat {
		t.Errorf("write format = %d, want %d", v, WriteFormat)
	}
	if v := storedVersion(t, s, `SELECT format_version FROM outbox WHERE kind = 'EVENT'`); v != EventFormat {
		t.Errorf("event format = %d, want %d", v, EventFormat)
	}
}

// A record written at format 1 is read through the upgrade step, and the
// next PutRecord stores it at format 2.
func TestRecordIsUpgradedOnReadAndStoredCurrentOnWrite(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`INSERT INTO canonical_record (canonical_id, entity_type, fields, extensions, updated_at, format_version)
		VALUES ('org_1', 'ORGANIZATION', '{"company":"Acme"}', '{}', 0, 1)`); err != nil {
		t.Fatal(err)
	}
	withFormat(t, &recordFormat, format[recordDoc]{name: "canonical_record", current: 2, steps: map[int]func(recordDoc) (recordDoc, error){
		1: func(d recordDoc) (recordDoc, error) {
			f, err := renameKey(d.Fields, "company", "name")
			return recordDoc{Fields: f, Extensions: d.Extensions}, err
		},
	}})

	err := s.Tx(ctx, func(tx *Tx) error {
		rec, ok, err := tx.GetRecord("org_1")
		if err != nil || !ok {
			t.Fatalf("GetRecord = %v, %v", ok, err)
		}
		if rec.Fields["name"] != "Acme" || rec.Fields["company"] != "" {
			t.Errorf("fields = %v, want the v2 shape {name: Acme}", rec.Fields)
		}
		return tx.PutRecord("org_1", rec, ft0)
	})
	if err != nil {
		t.Fatal(err)
	}
	var fields string
	var v int
	if err := s.db.QueryRow(`SELECT fields, format_version FROM canonical_record WHERE canonical_id = 'org_1'`).Scan(&fields, &v); err != nil {
		t.Fatal(err)
	}
	if v != 2 || fields != `{"name":"Acme"}` {
		t.Errorf("stored row = %s at format %d, want {\"name\":\"Acme\"} at format 2", fields, v)
	}
}

// Even when an upgrade leaves the JSON text unchanged, putting the record
// must move it to the current format.
func TestPutRecordMovesAnUnchangedRowToTheCurrentFormat(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`INSERT INTO canonical_record (canonical_id, entity_type, fields, extensions, updated_at, format_version)
		VALUES ('org_1', 'ORGANIZATION', '{"name":"Acme"}', '{}', 0, 1)`); err != nil {
		t.Fatal(err)
	}
	withFormat(t, &recordFormat, format[recordDoc]{name: "canonical_record", current: 2, steps: map[int]func(recordDoc) (recordDoc, error){
		1: func(d recordDoc) (recordDoc, error) { return d, nil },
	}})
	if err := s.Tx(ctx, func(tx *Tx) error {
		rec, _, err := tx.GetRecord("org_1")
		if err != nil {
			return err
		}
		return tx.PutRecord("org_1", rec, ft0)
	}); err != nil {
		t.Fatal(err)
	}
	if v := storedVersion(t, s, `SELECT format_version FROM canonical_record WHERE canonical_id = 'org_1'`); v != 2 {
		t.Errorf("format after put = %d, want 2", v)
	}
}

func TestRecordInANewerFormatIsRefused(t *testing.T) {
	s := openStore(t)
	if _, err := s.db.Exec(`INSERT INTO canonical_record (canonical_id, entity_type, fields, extensions, updated_at, format_version)
		VALUES ('org_1', 'ORGANIZATION', '{"name":{"legal":"Acme Inc"}}', '{}', 0, 2)`); err != nil {
		t.Fatal(err)
	}
	err := s.Tx(context.Background(), func(tx *Tx) error {
		_, _, err := tx.GetRecord("org_1")
		return err
	})
	if !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("GetRecord on a newer row = %v, want ErrNewerFormat", err)
	}
}

func insertWrite(t *testing.T, s *Store, subject, payload string, version int) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO outbox (kind, target, subject_id, payload, status, next_attempt_at, created_at, format_version)
		VALUES ('VENDOR_WRITE', 'sys-b', ?, ?, 'PENDING', 0, 0, ?)`, subject, payload, version); err != nil {
		t.Fatal(err)
	}
}

// A pending write queued at format 1 is read through the upgrade step,
// absorbs the new fields, and is stored back at format 2.
func TestPendingWriteIsUpgradedWhenANewWriteMergesIntoIt(t *testing.T) {
	s := openStore(t)
	insertWrite(t, s, "org_1", `{"target":"sys-b","entity":"ORGANIZATION","canonicalId":"org_1","values":{"name":"Acme"}}`, 1)
	withFormat(t, &writeFormat, format[[]byte]{name: "outbox VENDOR_WRITE", current: 2, steps: map[int]func([]byte) ([]byte, error){
		1: func(b []byte) ([]byte, error) { return renameKey(b, "values", "fields") },
	}})
	err := s.Tx(context.Background(), func(tx *Tx) error {
		_, err := tx.EnqueueWrite(canonical.OutboundWrite{Target: "sys-b", Entity: canonical.EntityOrganization, CanonicalID: "org_1",
			Fields: map[canonical.Field]string{"lifecycleStage": "CUSTOMER"}}, ft0)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	ws, err := s.Writes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 || ws[0].Fields["name"] != "Acme" || ws[0].Fields["lifecycleStage"] != "CUSTOMER" {
		t.Fatalf("writes = %+v, want one write carrying both the old and the new field", ws)
	}
	if v := storedVersion(t, s, `SELECT format_version FROM outbox WHERE kind = 'VENDOR_WRITE'`); v != 2 {
		t.Errorf("merged write format = %d, want 2", v)
	}
}

func TestPendingWriteInANewerFormatRefusesTheMerge(t *testing.T) {
	s := openStore(t)
	insertWrite(t, s, "org_1", `{"target":"sys-b","canonicalId":"org_1","fields":{"name":{"v":"Acme"}}}`, 2)
	err := s.Tx(context.Background(), func(tx *Tx) error {
		_, err := tx.EnqueueWrite(canonical.OutboundWrite{Target: "sys-b", CanonicalID: "org_1", Fields: map[canonical.Field]string{"name": "Acme"}}, ft0)
		return err
	})
	if !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("merging into a newer pending write = %v, want ErrNewerFormat", err)
	}
	if v := storedVersion(t, s, `SELECT COUNT(*) FROM outbox`); v != 1 {
		t.Errorf("outbox rows = %d, want the one newer row untouched", v)
	}
}

// During a rolling deploy an old dispatcher must keep delivering what it
// can read and leave newer writes alone, not stop on them.
func TestDueWritesLeavesNewerWritesToNewerCode(t *testing.T) {
	s := openStore(t)
	insertWrite(t, s, "org_old", `{"target":"sys-b","canonicalId":"org_old","fields":{"name":"Acme"}}`, 1)
	insertWrite(t, s, "org_new", `{"target":"sys-b","canonicalId":"org_new","fields":{"name":{"v":"Globex"}}}`, 2)
	due, err := s.DueWrites(context.Background(), ft0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].CanonicalID != "org_old" {
		t.Fatalf("due = %+v, want only org_old", due)
	}
	if _, err := s.Writes(context.Background()); !errors.Is(err, ErrNewerFormat) {
		t.Errorf("listing every write should name the newer row, got %v", err)
	}
}

func TestEventInANewerFormatIsRefused(t *testing.T) {
	s := openStore(t)
	if _, err := s.db.Exec(`INSERT INTO outbox (kind, subject_id, sequence, payload, status, created_at, format_version)
		VALUES ('EVENT', 'org_1', 1, '{}', 'PUBLISHED', 0, 2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Events(context.Background(), 0, 10); !errors.Is(err, ErrNewerFormat) {
		t.Fatalf("Events on a newer row = %v, want ErrNewerFormat", err)
	}
}

// A database made before format_version existed gets the column on open,
// and its rows read as format 1, which is what they are.
func TestOpenAddsFormatVersionToAnOldDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE canonical_record (canonical_id TEXT PRIMARY KEY, entity_type TEXT NOT NULL, fields TEXT NOT NULL,
			extensions TEXT NOT NULL DEFAULT '{}', created_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL)`,
		`CREATE TABLE outbox (id INTEGER PRIMARY KEY, kind TEXT NOT NULL CHECK (kind IN ('VENDOR_WRITE', 'EVENT')),
			target TEXT NOT NULL DEFAULT '', subject_id TEXT NOT NULL, sequence INTEGER NOT NULL DEFAULT 0, payload TEXT NOT NULL,
			status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, next_attempt_at INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL)`,
		`INSERT INTO canonical_record (canonical_id, entity_type, fields, updated_at) VALUES ('org_OLD', 'ORGANIZATION', '{"name":"Old Co"}', 0)`,
		`INSERT INTO outbox (kind, target, subject_id, payload, status, created_at)
			VALUES ('VENDOR_WRITE', 'sys-b', 'org_OLD', '{"target":"sys-b","canonicalId":"org_OLD","fields":{"name":"Old Co"}}', 'PENDING', 0)`,
		`INSERT INTO outbox (kind, subject_id, sequence, payload, status, created_at)
			VALUES ('EVENT', 'org_OLD', 1, '{"eventType":"pbc.OrganizationIdentified","trace_id":"tr"}', 'PUBLISHED', 0)`,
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
	ctx := context.Background()
	if err := s.Tx(ctx, func(tx *Tx) error {
		rec, ok, err := tx.GetRecord("org_OLD")
		if err != nil || !ok || rec.Fields["name"] != "Old Co" {
			t.Errorf("old record = %+v, %v, %v", rec, ok, err)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if due, err := s.DueWrites(ctx, ft0, 10); err != nil || len(due) != 1 {
		t.Errorf("old pending write should still be due: %+v, %v", due, err)
	}
	if evs, err := s.Events(ctx, 0, 10); err != nil || len(evs) != 1 || evs[0].EventType != "pbc.OrganizationIdentified" {
		t.Errorf("old event should still read: %+v, %v", evs, err)
	}
	rows, err := s.db.Query(`SELECT format_version FROM canonical_record UNION ALL SELECT format_version FROM outbox`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var versions []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, v)
	}
	if len(versions) != 3 || versions[0] != 1 || versions[1] != 1 || versions[2] != 1 {
		t.Errorf("format versions of the old rows = %v, want [1 1 1]", versions)
	}
}
