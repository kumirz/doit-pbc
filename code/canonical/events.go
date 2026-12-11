package canonical

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
)

// Subject is what an event is about. In JSON its type is written as
// DESIGN §4.2 shows it ("Organization"), not as the upper-case EntityType
// used inside the PBC.
type Subject struct {
	Type EntityType `json:"type"`
	ID   string     `json:"id"`
}

var subjectTypeNames = map[EntityType]string{EntityOrganization: "Organization", EntityPerson: "Person", EntityDeal: "Deal"}

// MarshalJSON writes the subject with its published type name.
func (s Subject) MarshalJSON() ([]byte, error) {
	name, ok := subjectTypeNames[s.Type]
	if !ok {
		return nil, fmt.Errorf("event subject: unknown type %q", s.Type)
	}
	return json.Marshal(struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}{name, s.ID})
}

// UnmarshalJSON reads a subject written by MarshalJSON.
func (s *Subject) UnmarshalJSON(b []byte) error {
	var raw struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	for t, name := range subjectTypeNames {
		if name == raw.Type {
			*s = Subject{Type: t, ID: raw.ID}
			return nil
		}
	}
	return fmt.Errorf("event subject: unknown type %q", raw.Type)
}

// EventEnvelope wraps every published event; only Data differs by type.
// Consumers deduplicate on event_id; trace_id is shared by every event one
// inbound change publishes.
type EventEnvelope struct {
	EventType     string          `json:"eventType"`
	EventID       string          `json:"event_id"`
	TraceID       string          `json:"trace_id"`
	SchemaVersion string          `json:"schemaVersion"`
	OccurredAt    time.Time       `json:"occurredAt"`
	Subject       Subject         `json:"subject"`
	Sequence      int64           `json:"sequence"`
	Data          json.RawMessage `json:"data"`
}

// Published event types (DESIGN §4.2).
const (
	EventCustomerLifecycleChanged = "pbc.CustomerLifecycleChanged"
	EventOrganizationIdentified   = "pbc.OrganizationIdentified"
	EventIdentityConflictDetected = "pbc.IdentityConflictDetected"
	EventDealWon                  = "pbc.DealWon"
	EventDealLost                 = "pbc.DealLost"
)

// NewTraceID returns a random 16-byte id, base64url-encoded (22 characters),
// the size of a W3C trace id.
func NewTraceID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// DealOutcomeData is the payload of pbc.DealWon and pbc.DealLost.
type DealOutcomeData struct {
	DealID         DealID         `json:"dealId"`
	OrganizationID OrganizationID `json:"organizationId"`
	Amount         *Money         `json:"amount,omitempty"`
	ClosedOn       *Date          `json:"closedOn,omitempty"`
}

// LifecycleReason says why a lifecycle stage changed.
type LifecycleReason struct {
	Kind   string  `json:"kind"`
	DealID *DealID `json:"dealId,omitempty"`
}

// CustomerLifecycleChangedData is the payload of pbc.CustomerLifecycleChanged.
type CustomerLifecycleChangedData struct {
	PreviousStage LifecycleStage  `json:"previousStage"`
	Stage         LifecycleStage  `json:"stage"`
	Reason        LifecycleReason `json:"reason"`
}

// OrganizationIdentifiedData is the payload of pbc.OrganizationIdentified.
type OrganizationIdentifiedData struct {
	How string `json:"how"` // CREATED or LINKED
}

// IdentityConflictDetectedData is the payload of pbc.IdentityConflictDetected.
type IdentityConflictDetectedData struct {
	ConflictID   string   `json:"conflictId"`
	KeyType      string   `json:"keyType"`
	CandidateIDs []string `json:"candidateIds"`
}
