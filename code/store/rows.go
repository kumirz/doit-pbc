package store

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Row is one row of a canonical table, as pbc demo --verbose prints it:
// the demo diffs these before and after each change to show which
// canonical entities it created or updated.
type Row struct {
	Table string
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
		rows = append(rows, Row{Table: table, Key: key, Cols: cols, Order: names})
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
