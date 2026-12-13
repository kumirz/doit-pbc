// Package salesforce adapts Salesforce to the PBC. It reads Change Data
// Capture events (as delivered by the Pub/Sub API, decoded from Avro), maps
// them to canonical SourceChanges, and writes canonical values back through
// upserts keyed on the PBC's own id (Canonical_Id__c). Salesforce field and
// object names exist only in this package.
package salesforce

import (
	"encoding/json"
	"strings"
)

// System is this adapter's system id.
const System = "salesforce"

// ClientName tags API calls the PBC makes (Sforce-Call-Options: client=...),
// so CDC reports them back with this changeOrigin and echoes can be spotted.
const ClientName = "customer-lifecycle-pbc"

// ChangeEventHeader is the CDC ChangeEventHeader.
type ChangeEventHeader struct {
	EntityName      string   `json:"entityName"`
	RecordIDs       []string `json:"recordIds"`
	ChangeType      string   `json:"changeType"`
	ChangeOrigin    string   `json:"changeOrigin"`
	TransactionKey  string   `json:"transactionKey"`
	SequenceNumber  int      `json:"sequenceNumber"`
	CommitTimestamp int64    `json:"commitTimestamp"`
	CommitUser      string   `json:"commitUser"`
	ChangedFields   []string `json:"changedFields"`
	NulledFields    []string `json:"nulledFields"`
}

// ChangeEvent is one CDC event: the header plus the record's fields.
// In an UPDATE only changed fields are present; a missing field means
// "not sent", never "cleared" (cleared fields are listed in NulledFields).
type ChangeEvent struct {
	Header ChangeEventHeader `json:"ChangeEventHeader"`
	Fields map[string]any    `json:"-"`
	// Raw is the event exactly as Salesforce sent it, when it was decoded
	// from JSON: header fields this adapter does not read included.
	Raw json.RawMessage `json:"-"`
}

// Body is the event as Salesforce sent it, or, for an event built in
// code, encoded in the same shape: the record's fields beside the header.
func (e ChangeEvent) Body() json.RawMessage {
	if len(e.Raw) > 0 {
		return e.Raw
	}
	doc := map[string]any{"ChangeEventHeader": e.Header}
	for k, v := range e.Fields {
		doc[k] = v
	}
	b, err := json.Marshal(doc)
	if err != nil {
		return nil // a field value JSON cannot encode: nothing faithful to keep
	}
	return b
}

// UnmarshalJSON splits the header from the record fields.
func (e *ChangeEvent) UnmarshalJSON(b []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if h, ok := raw["ChangeEventHeader"]; ok {
		if err := json.Unmarshal(h, &e.Header); err != nil {
			return err
		}
		delete(raw, "ChangeEventHeader")
	}
	e.Raw = append(json.RawMessage(nil), b...)
	e.Fields = map[string]any{}
	for k, v := range raw {
		var val any
		if err := json.Unmarshal(v, &val); err != nil {
			return err
		}
		e.Fields[k] = val
	}
	return nil
}

func (e ChangeEvent) isGap() bool { return strings.HasPrefix(e.Header.ChangeType, "GAP_") }
