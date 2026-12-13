package store

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Storage format versions. Each says how this code writes a JSON document
// it stores, so a later version can still read rows an earlier one wrote.
//
// They are internal and unrelated to the semver schemaVersion that event
// envelopes publish: that is the contract with consumers, these are how the
// PBC keeps its own rows. Bump one only when an existing value changes
// shape (say amount from "GBP 4800000" to an object); adding a key needs no
// bump, because records and payloads round-trip keys this code does not
// know. A bump comes with a step in the matching upgrade table that turns
// the previous version into the new one.
const (
	// RecordFormat covers canonical_record.fields and .extensions.
	RecordFormat = 1
	// WriteFormat covers the payload of a VENDOR_WRITE outbox row, a
	// canonical.OutboundWrite. Pending writes outlive a deploy, so the new
	// dispatcher reads rows the old code queued.
	WriteFormat = 1
	// EventFormat covers the payload of an EVENT outbox row, a
	// canonical.EventEnvelope as stored.
	EventFormat = 1
)

// ErrNewerFormat reports a row written by newer code than this. It is never
// guessed at or rewritten: during a rolling deploy the old code stops on it
// rather than overwrite a shape it does not understand.
var ErrNewerFormat = errors.New("store: row is in a newer format than this code reads")

// recordDoc is the part of a canonical_record row a format version covers.
type recordDoc struct {
	Fields, Extensions []byte
}

// format is one versioned document kind and how to bring an old row up to
// date. steps[v] turns version v into version v+1.
type format[T any] struct {
	name    string
	current int
	steps   map[int]func(T) (T, error)
}

var (
	recordFormat = format[recordDoc]{name: "canonical_record", current: RecordFormat, steps: map[int]func(recordDoc) (recordDoc, error){}}
	writeFormat  = format[[]byte]{name: "outbox VENDOR_WRITE", current: WriteFormat, steps: map[int]func([]byte) ([]byte, error){}}
	eventFormat  = format[[]byte]{name: "outbox EVENT", current: EventFormat, steps: map[int]func([]byte) ([]byte, error){}}
)

// upgrade brings doc, stored at version v, to the current version. A
// version newer than current is ErrNewerFormat; a missing step is an error
// rather than a silent pass-through.
func (f format[T]) upgrade(doc T, v int) (T, error) {
	switch {
	case v > f.current:
		return doc, fmt.Errorf("%w: %s format %d, this code reads up to %d", ErrNewerFormat, f.name, v, f.current)
	case v < 1:
		return doc, fmt.Errorf("store: %s has invalid format %d", f.name, v)
	}
	for ; v < f.current; v++ {
		step, ok := f.steps[v]
		if !ok {
			return doc, fmt.Errorf("store: %s has no upgrade from format %d to %d", f.name, v, v+1)
		}
		var err error
		if doc, err = step(doc); err != nil {
			return doc, fmt.Errorf("store: upgrading %s from format %d: %w", f.name, v, err)
		}
	}
	return doc, nil
}

// decodeWrite reads a VENDOR_WRITE payload stored at version v.
func decodeWrite(raw []byte, v int, into any) error {
	doc, err := writeFormat.upgrade(raw, v)
	if err != nil {
		return err
	}
	return json.Unmarshal(doc, into)
}

// decodeEvent reads an EVENT payload stored at version v.
func decodeEvent(raw []byte, v int, into any) error {
	doc, err := eventFormat.upgrade(raw, v)
	if err != nil {
		return err
	}
	return json.Unmarshal(doc, into)
}
