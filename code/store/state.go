package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"doit-pbc/canonical"
)

// FieldState is what the PBC knows about one field of one record: when the
// last applied change happened at its source (for staleness), which system
// supplied it, and hashes of the values the PBC recently wrote (for
// echoes). Several are kept, newest first, because writes can land faster
// than their echoes return: the echo of a superseded write is still ours.
type FieldState struct {
	AppliedAt     time.Time
	Source        canonical.SystemID
	WrittenHashes []string
}

// maxWrittenHashes bounds how many recent writes count as echo candidates.
const maxWrittenHashes = 8

// Wrote reports whether the PBC recently wrote the value with this hash.
func (fs FieldState) Wrote(hash string) bool {
	for _, h := range fs.WrittenHashes {
		if h == hash {
			return true
		}
	}
	return false
}

// AddWritten records a value the PBC wrote, keeping the newest few.
func (fs *FieldState) AddWritten(hash string) {
	out := []string{hash}
	for _, h := range fs.WrittenHashes {
		if h != hash && len(out) < maxWrittenHashes {
			out = append(out, h)
		}
	}
	fs.WrittenHashes = out
}

// GetFieldState reads a field's state.
func (t *Tx) GetFieldState(id string, f canonical.Field) (FieldState, bool, error) {
	var at int64
	var fs FieldState
	var src, hashes string
	err := t.tx.QueryRow(`SELECT applied_at, source, written_hash FROM field_state WHERE canonical_id = ? AND field = ?`,
		id, string(f)).Scan(&at, &src, &hashes)
	if errors.Is(err, sql.ErrNoRows) {
		return FieldState{}, false, nil
	}
	if err != nil {
		return FieldState{}, false, err
	}
	fs.AppliedAt, fs.Source, fs.WrittenHashes = fromMS(at), canonical.SystemID(src), strings.Fields(hashes)
	return fs, true, nil
}

// PutFieldState writes a field's state.
func (t *Tx) PutFieldState(id string, f canonical.Field, fs FieldState) error {
	_, err := t.tx.Exec(`INSERT INTO field_state (canonical_id, field, applied_at, source, written_hash) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (canonical_id, field) DO UPDATE SET applied_at = excluded.applied_at, source = excluded.source, written_hash = excluded.written_hash`,
		id, string(f), ms(fs.AppliedAt), string(fs.Source), strings.Join(fs.WrittenHashes, " "))
	return err
}

// LifecycleState is the derived lifecycle stage and the facts behind it.
type LifecycleState struct {
	Stage          canonical.LifecycleStage
	MarketingStage canonical.LifecycleStage
	Deals          map[canonical.DealID]canonical.DealOutcome
}

// GetLifecycle reads an Organization's lifecycle state.
func (t *Tx) GetLifecycle(id string) (LifecycleState, bool, error) {
	var ls LifecycleState
	var stage, mkt, deals string
	err := t.tx.QueryRow(`SELECT stage, marketing_stage, deals FROM lifecycle_state WHERE canonical_id = ?`, id).Scan(&stage, &mkt, &deals)
	if errors.Is(err, sql.ErrNoRows) {
		return LifecycleState{Deals: map[canonical.DealID]canonical.DealOutcome{}}, false, nil
	}
	if err != nil {
		return ls, false, err
	}
	ls.Stage, ls.MarketingStage = canonical.LifecycleStage(stage), canonical.LifecycleStage(mkt)
	ls.Deals = map[canonical.DealID]canonical.DealOutcome{}
	if err := json.Unmarshal([]byte(deals), &ls.Deals); err != nil {
		return ls, false, err
	}
	return ls, true, nil
}

// PutLifecycle writes an Organization's lifecycle state at now: created_at
// is set on the first write and kept; updated_at moves only when the state
// differs, so rewriting the same state is not recorded as a change.
func (t *Tx) PutLifecycle(id string, ls LifecycleState, now time.Time) error {
	deals, err := json.Marshal(ls.Deals)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(`INSERT INTO lifecycle_state (canonical_id, stage, marketing_stage, deals, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (canonical_id) DO UPDATE SET stage = excluded.stage, marketing_stage = excluded.marketing_stage, deals = excluded.deals,
		updated_at = excluded.updated_at
		WHERE lifecycle_state.stage IS NOT excluded.stage OR lifecycle_state.marketing_stage IS NOT excluded.marketing_stage
		OR lifecycle_state.deals IS NOT excluded.deals`,
		id, string(ls.Stage), string(ls.MarketingStage), string(deals), ms(now), ms(now))
	return err
}

// Record is a row of the canonical read table: the current canonical
// fields of one identity, never vendor ids.
type Record struct {
	Entity     canonical.EntityType
	Fields     map[canonical.Field]string
	Extensions canonical.Extensions
	UpdatedAt  time.Time
}

// GetRecord reads a canonical record.
func (t *Tx) GetRecord(id string) (Record, bool, error) {
	var r Record
	var entity, fields, ext string
	var at int64
	var version int
	err := t.tx.QueryRow(`SELECT entity_type, fields, extensions, updated_at, format_version FROM canonical_record WHERE canonical_id = ?`, id).
		Scan(&entity, &fields, &ext, &at, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{Fields: map[canonical.Field]string{}, Extensions: canonical.Extensions{}}, false, nil
	}
	if err != nil {
		return r, false, err
	}
	// An older row is brought up to date here, so nothing above the store
	// ever sees an old shape. PutRecord then writes it back as current.
	doc, err := recordFormat.upgrade(recordDoc{Fields: []byte(fields), Extensions: []byte(ext)}, version)
	if err != nil {
		return r, false, fmt.Errorf("canonical record %s: %w", id, err)
	}
	r.Entity, r.UpdatedAt = canonical.EntityType(entity), fromMS(at)
	r.Fields, r.Extensions = map[canonical.Field]string{}, canonical.Extensions{}
	if err := json.Unmarshal(doc.Fields, &r.Fields); err != nil {
		return r, false, err
	}
	if err := json.Unmarshal(doc.Extensions, &r.Extensions); err != nil {
		return r, false, err
	}
	return r, true, nil
}

// PutRecord writes a canonical record at now: created_at is set on the
// first write and kept; updated_at moves only when the fields or
// extensions differ (json.Marshal sorts map keys, so equal content is
// equal text), so rewriting the same record is not recorded as a change.
// It always writes RecordFormat, so a row read at an older format is
// stored as current the next time it is put; that rewrite counts as a
// change, since the stored row is different.
func (t *Tx) PutRecord(id string, r Record, now time.Time) error {
	fields, err := json.Marshal(r.Fields)
	if err != nil {
		return err
	}
	if r.Extensions == nil {
		r.Extensions = canonical.Extensions{}
	}
	ext, err := json.Marshal(r.Extensions)
	if err != nil {
		return err
	}
	_, err = t.tx.Exec(`INSERT INTO canonical_record (canonical_id, entity_type, fields, extensions, created_at, updated_at, format_version) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (canonical_id) DO UPDATE SET fields = excluded.fields, extensions = excluded.extensions, updated_at = excluded.updated_at,
		format_version = excluded.format_version
		WHERE canonical_record.fields IS NOT excluded.fields OR canonical_record.extensions IS NOT excluded.extensions
		OR canonical_record.format_version IS NOT excluded.format_version`,
		id, string(r.Entity), string(fields), string(ext), ms(now), ms(now), recordFormat.current)
	return err
}
