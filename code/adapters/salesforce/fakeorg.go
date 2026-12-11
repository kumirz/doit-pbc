package salesforce

import (
	"context"
	"fmt"
	"sync"
)

// APIError is a Salesforce REST error ([{"errorCode": ..., "message": ...}]).
type APIError struct {
	Status    int
	ErrorCode string
	Message   string
}

func (e *APIError) Error() string { return fmt.Sprintf("%d %s: %s", e.Status, e.ErrorCode, e.Message) }

// RecordReader reads one record by id (REST GET /sobjects/{object}/{id}).
type RecordReader interface {
	Get(ctx context.Context, object, id string) (map[string]any, error)
}

// FakeOrg is an in-memory Salesforce org: records by object and id, with
// injectable failures.
type FakeOrg struct {
	mu       sync.Mutex
	records  map[string]map[string]map[string]any
	failNext []error
	seq      int
}

// NewFakeOrg returns an empty org.
func NewFakeOrg() *FakeOrg { return &FakeOrg{records: map[string]map[string]map[string]any{}} }

// Put stores a record.
func (o *FakeOrg) Put(object, id string, fields map[string]any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.records[object] == nil {
		o.records[object] = map[string]map[string]any{}
	}
	cp := map[string]any{"Id": id}
	for k, v := range fields {
		cp[k] = v
	}
	o.records[object][id] = cp
}

// FailNext makes the next API call return err.
func (o *FakeOrg) FailNext(err error) {
	o.mu.Lock()
	o.failNext = append(o.failNext, err)
	o.mu.Unlock()
}

func (o *FakeOrg) popFailure() error {
	if len(o.failNext) == 0 {
		return nil
	}
	err := o.failNext[0]
	o.failNext = o.failNext[1:]
	return err
}

// Get returns a copy of a record, or a 404 NOT_FOUND APIError.
func (o *FakeOrg) Get(_ context.Context, object, id string) (map[string]any, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.popFailure(); err != nil {
		return nil, err
	}
	rec, ok := o.records[object][id]
	if !ok {
		return nil, &APIError{Status: 404, ErrorCode: "NOT_FOUND", Message: "The requested resource does not exist"}
	}
	cp := map[string]any{}
	for k, v := range rec {
		cp[k] = v
	}
	return cp, nil
}

// Count returns the number of records of an object type.
func (o *FakeOrg) Count(object string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.records[object])
}

// UpsertByExternalID mimics PATCH /sobjects/{object}/{extField}/{extValue}:
// update the record holding that External ID, or create one.
func (o *FakeOrg) UpsertByExternalID(object, extField, extValue string, fields map[string]any) (string, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.popFailure(); err != nil {
		return "", false, err
	}
	if o.records[object] == nil {
		o.records[object] = map[string]map[string]any{}
	}
	for id, rec := range o.records[object] {
		if rec[extField] == extValue {
			for k, v := range fields {
				rec[k] = v
			}
			return id, false, nil
		}
	}
	o.seq++
	prefix := map[string]string{"Account": "001", "Contact": "003", "Lead": "00Q", "Opportunity": "006"}[object]
	id := fmt.Sprintf("%sHs%013d", prefix, o.seq)
	rec := map[string]any{"Id": id, extField: extValue}
	for k, v := range fields {
		rec[k] = v
	}
	o.records[object][id] = rec
	return id, true, nil
}

// UpdateByID mimics PATCH /sobjects/{object}/{id}; an unknown id is a 404.
func (o *FakeOrg) UpdateByID(object, id string, fields map[string]any) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.popFailure(); err != nil {
		return err
	}
	rec, ok := o.records[object][id]
	if !ok {
		return &APIError{Status: 404, ErrorCode: "NOT_FOUND", Message: "Provided external ID field does not exist or is not accessible: " + id}
	}
	for k, v := range fields {
		rec[k] = v
	}
	return nil
}
