package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"doit-pbc/canonical"
	"github.com/oklog/ulid/v2"
)

// LookupXref finds the canonical id cross-referenced to an external record.
func (t *Tx) LookupXref(ref canonical.ExternalRef) (string, bool, error) {
	var id string
	err := t.tx.QueryRow(`SELECT canonical_id FROM identity_xref WHERE system = ? AND object_type = ? AND external_id = ?`,
		string(ref.System), ref.ObjectType, ref.ExternalID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// PutXref links an external record to a canonical id. It never re-points
// an existing link: that is an identity decision for a person, so linking
// a record already linked elsewhere returns ErrXrefTaken. A link is never
// changed once made, so its created_at and updated_at are both now.
func (t *Tx) PutXref(canonicalID string, e canonical.EntityType, ref canonical.ExternalRef, now time.Time) error {
	if _, err := t.tx.Exec(`INSERT INTO identity_xref (canonical_id, entity_type, system, object_type, external_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (system, object_type, external_id) DO NOTHING`,
		canonicalID, string(e), string(ref.System), ref.ObjectType, ref.ExternalID, ms(now), ms(now)); err != nil {
		return err
	}
	if id, _, err := t.LookupXref(ref); err != nil {
		return err
	} else if id != canonicalID {
		return ErrXrefTaken
	}
	return nil
}

// XrefIn returns the external record a canonical id has in one system.
func (t *Tx) XrefIn(canonicalID string, sys canonical.SystemID) (canonical.ExternalRef, bool, error) {
	ref := canonical.ExternalRef{System: sys}
	err := t.tx.QueryRow(`SELECT object_type, external_id FROM identity_xref WHERE canonical_id = ? AND system = ? ORDER BY rowid LIMIT 1`,
		canonicalID, string(sys)).Scan(&ref.ObjectType, &ref.ExternalID)
	if errors.Is(err, sql.ErrNoRows) {
		return canonical.ExternalRef{}, false, nil
	}
	return ref, err == nil, err
}

// FindByKey returns the canonical ids holding a matching key.
func (t *Tx) FindByKey(keyType, value string) ([]string, error) {
	rows, err := t.tx.Query(`SELECT canonical_id FROM identity_keys WHERE key_type = ? AND key_value = ? ORDER BY canonical_id`, keyType, value)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// PutKey records a matching key (keyType "domain" or "email").
func (t *Tx) PutKey(canonicalID, keyType, value string, now time.Time) error {
	_, err := t.tx.Exec(`INSERT INTO identity_keys (key_type, key_value, canonical_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, keyType, value, canonicalID, ms(now), ms(now))
	return err
}

// DeleteKey removes a matching key from one canonical id.
func (t *Tx) DeleteKey(canonicalID, keyType, value string) error {
	_, err := t.tx.Exec(`DELETE FROM identity_keys WHERE key_type = ? AND key_value = ? AND canonical_id = ?`, keyType, value, canonicalID)
	return err
}

// OpenConflict records an ambiguous match for a human to resolve.
func (t *Tx) OpenConflict(keyType, keyValue string, subject canonical.ExternalRef, candidates []string, now time.Time) (string, error) {
	id := "cfl_" + ulid.Make().String()
	subj, _ := json.Marshal(subject)
	cands, _ := json.Marshal(candidates)
	_, err := t.tx.Exec(`INSERT INTO identity_conflicts (id, key_type, key_value, subject, candidates, status, opened_at)
		VALUES (?, ?, ?, ?, ?, 'OPEN', ?)`, id, keyType, keyValue, string(subj), string(cands), ms(now))
	return id, err
}
