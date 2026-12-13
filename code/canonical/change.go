package canonical

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// SystemID names a connected system. The core treats it as an opaque label;
// only wiring code knows which system is which.
type SystemID string

// EntityType is a canonical entity kind.
type EntityType string

const (
	EntityOrganization EntityType = "ORGANIZATION"
	EntityPerson       EntityType = "PERSON"
	EntityDeal         EntityType = "DEAL"
)

// ExternalRef points at a record in a connected system. ObjectType and
// ExternalID are opaque to the core; they are stored, never interpreted.
type ExternalRef struct {
	System     SystemID `json:"system"`
	ObjectType string   `json:"objectType"`
	ExternalID string   `json:"externalId"`
}

// Field names a canonical field that ownership rules apply to.
type Field string

const (
	FieldName           Field = "name"
	FieldPrimaryDomain  Field = "primaryDomain"
	FieldIndustrySector Field = "industrySector"
	FieldEmployeeBand   Field = "employeeBand"
	FieldCountryCode    Field = "countryCode"
	FieldMarketingStage Field = "marketingStage"
	FieldLifecycleStage Field = "lifecycleStage"

	// Deal fields.
	FieldOrganizationID    Field = "organizationId"
	FieldDealStage         Field = "stage"
	FieldDealOutcome       Field = "outcome"
	FieldAmount            Field = "amount"
	FieldExpectedCloseDate Field = "expectedCloseDate"
	FieldClosedOn          Field = "closedOn"
)

// OrganizationPatch carries the Organization fields a system reported.
// A nil pointer means "not sent"; a pointer to "" means "cleared".
type OrganizationPatch struct {
	Name           *string
	PrimaryDomain  *string
	CountryCode    *string
	IndustrySector *IndustrySector
	EmployeeBand   *EmployeeBand
	MarketingStage *LifecycleStage
}

// Fields flattens the patch to field → value for the ownership engine.
func (p OrganizationPatch) Fields() map[Field]string {
	out := map[Field]string{}
	if p.Name != nil {
		out[FieldName] = *p.Name
	}
	if p.PrimaryDomain != nil {
		out[FieldPrimaryDomain] = *p.PrimaryDomain
	}
	if p.CountryCode != nil {
		out[FieldCountryCode] = *p.CountryCode
	}
	if p.IndustrySector != nil {
		out[FieldIndustrySector] = string(*p.IndustrySector)
	}
	if p.EmployeeBand != nil {
		out[FieldEmployeeBand] = string(*p.EmployeeBand)
	}
	if p.MarketingStage != nil {
		out[FieldMarketingStage] = string(*p.MarketingStage)
	}
	return out
}

// DealPatch carries the Deal fields a system reported.
type DealPatch struct {
	OrganizationRef   *ExternalRef
	Name              *string
	Amount            *Money
	Stage             *DealStage
	Outcome           *DealOutcome
	ExpectedCloseDate *Date
	ClosedOn          *Date
}

// Fields flattens the patch to field → value. Amount is "CUR minorUnits".
// OrganizationRef is not a field: the core resolves it to an id.
func (p DealPatch) Fields() map[Field]string {
	out := map[Field]string{}
	if p.Name != nil {
		out[FieldName] = *p.Name
	}
	if p.Stage != nil {
		out[FieldDealStage] = string(*p.Stage)
	}
	if p.Outcome != nil {
		out[FieldDealOutcome] = string(*p.Outcome)
	}
	if p.Amount != nil {
		out[FieldAmount] = fmt.Sprintf("%s %d", p.Amount.Currency, p.Amount.MinorUnits)
	}
	if p.ExpectedCloseDate != nil {
		out[FieldExpectedCloseDate] = string(*p.ExpectedCloseDate)
	}
	if p.ClosedOn != nil {
		out[FieldClosedOn] = string(*p.ClosedOn)
	}
	return out
}

// ChangeKind says what a SourceChange describes.
type ChangeKind string

const (
	KindOrganizationObserved ChangeKind = "ORGANIZATION_OBSERVED"
	KindDealObserved         ChangeKind = "DEAL_OBSERVED"
	// KindUnsupported is a change the source reported but this version does
	// not handle (a delete, say); Note says what it was.
	KindUnsupported ChangeKind = "UNSUPPORTED"
	// KindUntranslatable is a source event the adapter could not translate;
	// Note carries the adapter's reason.
	KindUntranslatable ChangeKind = "UNTRANSLATABLE"
)

// Origin says who made a change: the PBC itself (an echo of our own write)
// or anyone else.
type Origin string

const (
	OriginOther Origin = "OTHER"
	OriginPBC   Origin = "PBC"
)

// UnmappedValue is a vendor value the adapter could not map to the
// canonical model. The raw value is kept so nothing is guessed.
type UnmappedValue struct {
	Field Field  `json:"field"`
	Raw   string `json:"raw"`
}

// SourceChange is the canonical form of one inbound change from one
// system. Adapters produce it; the core consumes nothing else.
type SourceChange struct {
	Source        SystemID           `json:"source"`
	SourceEventID string             `json:"sourceEventId"`
	Kind          ChangeKind         `json:"kind"`
	Subject       ExternalRef        `json:"subject"`
	OccurredAt    time.Time          `json:"occurredAt"`
	Origin        Origin             `json:"origin"`
	Note          string             `json:"note,omitempty"`
	Organization  *OrganizationPatch `json:"organization,omitempty"`
	Deal          *DealPatch         `json:"deal,omitempty"`
	Unmapped      []UnmappedValue    `json:"unmapped,omitempty"`
	Extensions    Extensions         `json:"extensions,omitempty"`
	// Raw is the vendor's event exactly as the adapter received it. The
	// inbox keeps it beside the translation, so the original can be read,
	// or translated again under a corrected mapping. It is not part of the
	// canonical form, so the payload never carries it.
	Raw json.RawMessage `json:"-"`
	// Reads are the fetches the adapter made while translating Raw: the
	// event did not carry everything, so it asked the vendor. The inbox
	// keeps them beside Raw, so the vendor data behind every translated
	// value is on record, a failed fetch included.
	Reads []VendorRead `json:"-"`
}

// VendorRead is one fetch an adapter made: its request, and the vendor's
// answer. A fetch that got no answer has only Error. Body is the response
// as JSON: stored, it loses only insignificant whitespace.
type VendorRead struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Status int             `json:"status,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// ResponseBody makes a vendor's response body safe to keep in a
// VendorRead: JSON as is, anything else (an HTML error page) as a string.
func ResponseBody(b []byte) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	if json.Valid(b) {
		return append(json.RawMessage(nil), b...)
	}
	s, _ := json.Marshal(string(b))
	return s
}

// Validate checks the change is complete enough to process.
func (c SourceChange) Validate() error {
	switch {
	case c.Source == "":
		return errors.New("source change: missing Source")
	case c.SourceEventID == "":
		return errors.New("source change: missing SourceEventID")
	case c.Subject.ExternalID == "":
		return errors.New("source change: missing Subject")
	case c.OccurredAt.IsZero():
		return errors.New("source change: missing OccurredAt")
	}
	switch c.Kind {
	case KindOrganizationObserved:
		if c.Organization == nil || c.Deal != nil {
			return errors.New("source change: ORGANIZATION_OBSERVED needs exactly an Organization patch")
		}
	case KindDealObserved:
		if c.Deal == nil || c.Organization != nil {
			return errors.New("source change: DEAL_OBSERVED needs exactly a Deal patch")
		}
	case KindUnsupported, KindUntranslatable:
		if c.Note == "" || c.Organization != nil || c.Deal != nil {
			return errors.New("source change: " + string(c.Kind) + " needs a Note and no patch")
		}
	default:
		return errors.New("source change: unknown Kind " + string(c.Kind))
	}
	return nil
}

// OutboundWrite asks a target system's adapter to set canonical fields on
// the record it holds for a canonical identity.
type OutboundWrite struct {
	OutboxID    int64            `json:"outboxId"`
	Target      SystemID         `json:"target"`
	Entity      EntityType       `json:"entity"`
	CanonicalID string           `json:"canonicalId"`
	ExternalID  string           `json:"externalId,omitempty"`
	Fields      map[Field]string `json:"fields"`
}

// WriteResult reports which record a write landed on. ObjectType is the
// target's own object label, stored opaquely in the cross-reference.
type WriteResult struct {
	ExternalID string
	ObjectType string
	Created    bool
	// Request is what the writer sent to the vendor, kept in outbox.raw.
	// A writer returns it with an error too, once it has made the request:
	// a failing write is when it is most needed. Nil when nothing was sent.
	Request *VendorRequest
}

// VendorRequest is one request a writer made to a vendor: its method, its
// path (without the host) and its body exactly as sent.
type VendorRequest struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body"`
}
