package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"doit-pbc/canonical"
)

// Row is one row of a table, as pbc demo --verbose prints it: the demo
// diffs these before and after each change and each dispatcher run to show
// which rows it created or updated.
type Row struct {
	Table string
	// Group names the printed table the row belongs in: its Table, or a
	// part of it when one table holds rows of different shapes, such as
	// "canonical_record (DEAL)" or "outbox (EVENT)".
	Group string
	// Key identifies the row within its table, for diffing.
	Key string
	// Cols holds the row's values under the table's own column names.
	// canonical_record's fields and extensions columns hold JSON, so they
	// are spread out: each field under its own name, each extension as
	// ext.<namespace>.<key>.
	Cols map[string]string
	// Order lists the names in Cols in the order to print them.
	Order []string
}

// Value renders the row as "name=value" pairs in Order.
func (r Row) Value() string {
	parts := make([]string, len(r.Order))
	for i, k := range r.Order {
		parts[i] = k + "=" + r.Cols[k]
	}
	return strings.Join(parts, " ")
}

// CanonicalRows reads every row of the tables that hold canonical
// entities and identity: canonical_record, lifecycle_state, identity_xref
// and identity_keys. Sync bookkeeping (inbox, outbox, field_state, audit)
// is left out. Rows come back ordered by table, then key.
func (s *Store) CanonicalRows(ctx context.Context) ([]Row, error) {
	var rows []Row
	// Every table ends with when the row was created and last updated.
	add := func(table, key string, names []string, values ...string) {
		names = append(names, "created_at", "updated_at")
		cols := make(map[string]string, len(names))
		for i, n := range names {
			cols[n] = values[i]
		}
		group := table
		if table == "canonical_record" {
			group += " (" + cols["entity_type"] + ")"
		}
		rows = append(rows, Row{Table: table, Group: group, Key: key, Cols: cols, Order: names})
	}

	err := s.each(ctx, `SELECT canonical_id, entity_type, fields, extensions, created_at, updated_at FROM canonical_record ORDER BY canonical_id`,
		func(scan func(...any) error) error {
			var id, entity, fields, ext string
			var created, updated int64
			if err := scan(&id, &entity, &fields, &ext, &created, &updated); err != nil {
				return err
			}
			var fs map[string]string
			if err := json.Unmarshal([]byte(fields), &fs); err != nil {
				return err
			}
			var es map[string]map[string]any
			if err := json.Unmarshal([]byte(ext), &es); err != nil {
				return err
			}
			names, values := []string{"canonical_id", "entity_type"}, []string{id, entity}
			for _, k := range sortedKeys(fs) {
				names, values = append(names, k), append(values, fs[k])
			}
			for _, ns := range sortedKeys(es) {
				for _, k := range sortedKeys(es[ns]) {
					names, values = append(names, "ext."+ns+"."+k), append(values, fmt.Sprint(es[ns][k]))
				}
			}
			add("canonical_record", id, names, append(values, stamp(created), stamp(updated))...)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = s.each(ctx, `SELECT canonical_id, stage, marketing_stage, CASE WHEN deals = '{}' THEN '' ELSE deals END, created_at, updated_at
		FROM lifecycle_state ORDER BY canonical_id`,
		func(scan func(...any) error) error {
			var id, stage, mkt, deals string
			var created, updated int64
			if err := scan(&id, &stage, &mkt, &deals, &created, &updated); err != nil {
				return err
			}
			add("lifecycle_state", id, []string{"canonical_id", "stage", "marketing_stage", "deals"}, id, stage, mkt, deals, stamp(created), stamp(updated))
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = s.each(ctx, `SELECT system, object_type, external_id, canonical_id, entity_type, created_at, updated_at FROM identity_xref ORDER BY 1, 2, 3`,
		func(scan func(...any) error) error {
			var sys, obj, ext, id, entity string
			var created, updated int64
			if err := scan(&sys, &obj, &ext, &id, &entity, &created, &updated); err != nil {
				return err
			}
			add("identity_xref", sys+"/"+obj+"/"+ext, []string{"system", "object_type", "external_id", "canonical_id", "entity_type"},
				sys, obj, ext, id, entity, stamp(created), stamp(updated))
			return nil
		})
	if err != nil {
		return nil, err
	}

	// A key can point at several identities (that is an ambiguous match),
	// so the canonical id is part of the row's key.
	err = s.each(ctx, `SELECT key_type, key_value, canonical_id, created_at, updated_at FROM identity_keys ORDER BY 1, 2, 3`,
		func(scan func(...any) error) error {
			var typ, val, id string
			var created, updated int64
			if err := scan(&typ, &val, &id, &created, &updated); err != nil {
				return err
			}
			add("identity_keys", typ+"="+val+" "+id, []string{"key_type", "key_value", "canonical_id"}, typ, val, id, stamp(created), stamp(updated))
			return nil
		})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// SyncRows reads every row of the PBC's bookkeeping tables: inbox,
// outbox, field_state, audit_log and identity_conflicts. JSON columns are
// spread into their own columns: an inbox row's change kind, a vendor
// write's target id and fields, an event's type, ids and data, an audit
// entry's detail. Rows come back ordered by table, then key.
func (s *Store) SyncRows(ctx context.Context) ([]Row, error) {
	var rows []Row
	add := func(table, group, key string, names, values []string) {
		cols := make(map[string]string, len(names))
		for i, n := range names {
			cols[n] = values[i]
		}
		rows = append(rows, Row{Table: table, Group: group, Key: key, Cols: cols, Order: names})
	}

	err := s.each(ctx, `SELECT id, source, source_event_id, subject_key, status, reason, payload, received_at FROM inbox ORDER BY id`,
		func(scan func(...any) error) error {
			var id, received int64
			var source, evt, subject, status, reason, payload string
			if err := scan(&id, &source, &evt, &subject, &status, &reason, &payload, &received); err != nil {
				return err
			}
			var c struct {
				Kind string `json:"kind"`
			}
			if err := json.Unmarshal([]byte(payload), &c); err != nil {
				return err
			}
			add("inbox", "inbox", fmt.Sprint(id),
				[]string{"id", "source", "source_event_id", "subject_key", "kind", "status", "reason", "received_at"},
				[]string{fmt.Sprint(id), source, evt, subject, c.Kind, status, reason, stamp(received)})
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = s.each(ctx, `SELECT id, kind, target, subject_id, sequence, payload, status, attempts, next_attempt_at, last_error, created_at
		FROM outbox ORDER BY id`,
		func(scan func(...any) error) error {
			var id, seq, next, created int64
			var attempts int
			var kind, target, subject, payload, status, lastErr string
			if err := scan(&id, &kind, &target, &subject, &seq, &payload, &status, &attempts, &next, &lastErr, &created); err != nil {
				return err
			}
			key := fmt.Sprint(id)
			if kind == "EVENT" {
				var env struct {
					EventType string                     `json:"eventType"`
					EventID   string                     `json:"event_id"`
					TraceID   string                     `json:"trace_id"`
					Data      map[string]json.RawMessage `json:"data"`
				}
				if err := json.Unmarshal([]byte(payload), &env); err != nil {
					return err
				}
				names := []string{"id", "subject_id", "sequence", "status", "eventType", "event_id", "trace_id"}
				values := []string{key, subject, fmt.Sprint(seq), status, env.EventType, env.EventID, env.TraceID}
				for _, k := range sortedKeys(env.Data) {
					names, values = append(names, "data."+k), append(values, jsonText(env.Data[k]))
				}
				add("outbox", "outbox (EVENT)", key, append(names, "created_at"), append(values, stamp(created)))
				return nil
			}
			var w struct {
				ExternalID string            `json:"externalId"`
				Fields     map[string]string `json:"fields"`
			}
			if err := json.Unmarshal([]byte(payload), &w); err != nil {
				return err
			}
			names := []string{"id", "target", "subject_id", "externalId"}
			values := []string{key, target, subject, w.ExternalID}
			for _, k := range sortedKeys(w.Fields) {
				names, values = append(names, "fields."+k), append(values, w.Fields[k])
			}
			names = append(names, "status", "attempts", "next_attempt_at", "last_error", "created_at")
			values = append(values, status, fmt.Sprint(attempts), stamp(next), lastErr, stamp(created))
			add("outbox", "outbox ("+kind+")", key, names, values)
			return nil
		})
	if err != nil {
		return nil, err
	}

	// written_hash keeps up to 8 hashes of values the PBC wrote, newest
	// first; each is cut to its first 8 characters, enough to tell apart.
	err = s.each(ctx, `SELECT canonical_id, field, applied_at, source, written_hash FROM field_state ORDER BY canonical_id, field`,
		func(scan func(...any) error) error {
			var id, field, source, hashes string
			var applied int64
			if err := scan(&id, &field, &applied, &source, &hashes); err != nil {
				return err
			}
			short := strings.Fields(hashes)
			for i, h := range short {
				short[i] = h[:min(8, len(h))]
			}
			add("field_state", "field_state", id+" "+field, []string{"canonical_id", "field", "source", "applied_at", "written_hash"},
				[]string{id, field, source, stamp(applied), strings.Join(short, " ")})
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = s.each(ctx, `SELECT id, at, canonical_id, source, source_event_id, subject, field, decision, reason, detail FROM audit_log ORDER BY id`,
		func(scan func(...any) error) error {
			var id, at int64
			var canonicalID, source, evt, subject, field, decision, reason, detail string
			if err := scan(&id, &at, &canonicalID, &source, &evt, &subject, &field, &decision, &reason, &detail); err != nil {
				return err
			}
			var d map[string]json.RawMessage
			if err := json.Unmarshal([]byte(detail), &d); err != nil {
				return err
			}
			names := []string{"id", "canonical_id", "source", "source_event_id", "subject", "field", "decision", "reason"}
			values := []string{fmt.Sprint(id), canonicalID, source, evt, refText(subject), field, decision, reason}
			for _, k := range sortedKeys(d) {
				names, values = append(names, "detail."+k), append(values, jsonText(d[k]))
			}
			add("audit_log", "audit_log", fmt.Sprint(id), append(names, "at"), append(values, stamp(at)))
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = s.each(ctx, `SELECT id, key_type, key_value, subject, candidates, status, opened_at FROM identity_conflicts ORDER BY id`,
		func(scan func(...any) error) error {
			var id, keyType, keyValue, subject, candidates, status string
			var opened int64
			if err := scan(&id, &keyType, &keyValue, &subject, &candidates, &status, &opened); err != nil {
				return err
			}
			add("identity_conflicts", "identity_conflicts", id,
				[]string{"id", "key_type", "key_value", "subject", "candidates", "status", "opened_at"},
				[]string{id, keyType, keyValue, refText(subject), candidates, status, stamp(opened)})
			return nil
		})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// jsonText renders a JSON value for a table cell: a string without its
// quotes, anything else as compact JSON.
func jsonText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

// refText renders a subject the way inbox.subject_key stores one
// (system|objectType|externalId): identity_conflicts keeps it as JSON,
// audit_log already in that form, which passes through unchanged.
func refText(raw string) string {
	var r canonical.ExternalRef
	if json.Unmarshal([]byte(raw), &r) != nil || r.ExternalID == "" {
		return raw
	}
	return SubjectKey(r)
}

// each runs a read-only query and calls fn once per row.
func (s *Store) each(ctx context.Context, query string, fn func(scan func(...any) error) error) error {
	rs, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		if err := fn(rs.Scan); err != nil {
			return err
		}
	}
	return rs.Err()
}

// stamp renders a stored epoch-millisecond time as UTC with milliseconds,
// so two writes in the same second still read as different. 0 means the
// row predates the column, and shows as empty.
func stamp(msec int64) string {
	if msec == 0 {
		return ""
	}
	return fromMS(msec).Format("2006-01-02T15:04:05.000Z")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
