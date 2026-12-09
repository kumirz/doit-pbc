package canonical

import (
	"encoding/json"
	"time"
)

// Subject is what an event is about.
type Subject struct {
	Type EntityType `json:"type"`
	ID   string     `json:"id"`
}

// EventEnvelope wraps every published event; only Data differs by type.
type EventEnvelope struct {
	EventID       string          `json:"eventId"`
	EventType     string          `json:"eventType"`
	SchemaVersion string          `json:"schemaVersion"`
	OccurredAt    time.Time       `json:"occurredAt"`
	Subject       Subject         `json:"subject"`
	Sequence      int64           `json:"sequence"`
	Data          json.RawMessage `json:"data"`
}

// Published event types.
const (
	EventCustomerLifecycleChanged = "CustomerLifecycleChanged"
	EventOrganizationIdentified   = "OrganizationIdentified"
	EventIdentityConflictDetected = "IdentityConflictDetected"
)

// LifecycleReason says why a lifecycle stage changed.
type LifecycleReason struct {
	Kind   string  `json:"kind"`
	DealID *DealID `json:"dealId,omitempty"`
}

// CustomerLifecycleChangedData is the payload of CustomerLifecycleChanged.
type CustomerLifecycleChangedData struct {
	PreviousStage LifecycleStage  `json:"previousStage"`
	Stage         LifecycleStage  `json:"stage"`
	Reason        LifecycleReason `json:"reason"`
}

// OrganizationIdentifiedData is the payload of OrganizationIdentified.
type OrganizationIdentifiedData struct {
	How string `json:"how"` // CREATED or LINKED
}

// IdentityConflictDetectedData is the payload of IdentityConflictDetected.
type IdentityConflictDetectedData struct {
	ConflictID   string   `json:"conflictId"`
	KeyType      string   `json:"keyType"`
	CandidateIDs []string `json:"candidateIds"`
}
