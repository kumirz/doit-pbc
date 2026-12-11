package store

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"
)

// Row is one row of a canonical table, flattened for display: pbc demo
// --verbose diffs these before and after each change to show which
// canonical entities it created or updated, field by field.
type Row struct {
	Table string
	Key   string
	// Cols holds the row's values by name. JSON columns are flattened:
	// a record's fields appear under their own names, its extensions as
	// ext.<namespace>.<key>, and a lifecycle's deals as deal.<id>.
	Cols map[string]string
}

// Value renders Cols as "name=value" pairs in name order.
func (r Row) Value() string {
	names := make([]string, 0, len(r.Cols))
	for k := range r.Cols {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, k := range names {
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
	add := func(table, key string, cols map[string]string) {
		rows = append(rows, Row{Table: table, Key: key, Cols: cols})
	}

	err := s.each(ctx, `SELECT canonical_id, entity_type, fields, extensions FROM canonical_record ORDER BY canonical_id`,
		func(scan func(...any) error) error {
			var id, entity, fields, ext string
			if err := scan(&id, &entity, &fields, &ext); err != nil {
				return err
			}
			cols := map[string]string{"entity": entity}
			var fs map[string]string
			if err := json.Unmarshal([]byte(fields), &fs); err != nil {
				return err
			}
			maps.Copy(cols, fs)
			var es map[string]map[string]any
			if err := json.Unmarshal([]byte(ext), &es); err != nil {
				return err
			}
			for ns, kv := range es {
				for k, v := range kv {
					cols["ext."+ns+"."+k] = fmt.Sprint(v)
				}
			}
			add("canonical_record", id, cols)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = s.each(ctx, `SELECT canonical_id, stage, marketing_stage, deals FROM lifecycle_state ORDER BY canonical_id`,
		func(scan func(...any) error) error {
			var id, stage, mkt, deals string
			if err := scan(&id, &stage, &mkt, &deals); err != nil {
				return err
			}
			cols := map[string]string{"stage": orNone(stage)}
			if mkt != "" {
				cols["marketingStage"] = mkt
			}
			var ds map[string]string
			if err := json.Unmarshal([]byte(deals), &ds); err != nil {
				return err
			}
			for d, outcome := range ds {
				cols["deal."+d] = outcome
			}
			add("lifecycle_state", id, cols)
			return nil
		})
	if err != nil {
		return nil, err
	}

	err = s.each(ctx, `SELECT system || '/' || object_type || '/' || external_id, canonical_id, entity_type FROM identity_xref ORDER BY 1`,
		func(scan func(...any) error) error {
			var ref, id, entity string
			if err := scan(&ref, &id, &entity); err != nil {
				return err
			}
			add("identity_xref", ref, map[string]string{"canonicalId": id, "entity": entity})
			return nil
		})
	if err != nil {
		return nil, err
	}

	// A key can point at several identities (that is an ambiguous match),
	// so the canonical id is part of the row's key.
	err = s.each(ctx, `SELECT key_type || '=' || key_value, canonical_id FROM identity_keys ORDER BY 1, 2`,
		func(scan func(...any) error) error {
			var key, id string
			if err := scan(&key, &id); err != nil {
				return err
			}
			add("identity_keys", key+" "+id, map[string]string{"canonicalId": id})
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

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
