// Package hubspot adapts HubSpot to the PBC: webhook events become
// canonical SourceChanges, and canonical writes become CRM v3 batch upserts
// keyed on the PBC's own id (the unique property canonical_id). HubSpot
// property names exist only in this package.
package hubspot

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"doit-pbc/canonical"
)

// System is this adapter's system id.
const System = "hubspot"

// AppID is the PBC's HubSpot app. HubSpot reports writes made through it
// with sourceId "integration:<AppID>", which is how echoes are recognised.
const AppID = 4242

var ownSourceID = fmt.Sprintf("integration:%d", AppID)

// WebhookEvent is one event from a HubSpot webhook batch.
type WebhookEvent struct {
	EventID          int64  `json:"eventId"`
	SubscriptionID   int64  `json:"subscriptionId"`
	PortalID         int64  `json:"portalId"`
	AppID            int64  `json:"appId"`
	OccurredAt       int64  `json:"occurredAt"`
	SubscriptionType string `json:"subscriptionType"`
	AttemptNumber    int    `json:"attemptNumber"`
	ObjectID         int64  `json:"objectId"`
	PropertyName     string `json:"propertyName,omitempty"`
	PropertyValue    string `json:"propertyValue,omitempty"`
	ChangeSource     string `json:"changeSource,omitempty"`
	SourceID         string `json:"sourceId,omitempty"`
	// Raw is the event exactly as HubSpot sent it, when it was decoded
	// from JSON: properties this adapter does not read included.
	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes an event and keeps its bytes as received.
func (e *WebhookEvent) UnmarshalJSON(b []byte) error {
	type plain WebhookEvent // the same fields without this method
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*e = WebhookEvent(p)
	e.Raw = append(json.RawMessage(nil), b...)
	return nil
}

// Body is the event as HubSpot sent it, or, for an event built in code
// (the fake API's echo webhooks), as it would have been sent.
func (e WebhookEvent) Body() json.RawMessage {
	if len(e.Raw) > 0 {
		return e.Raw
	}
	b, _ := json.Marshal(e) // a struct of strings and numbers always encodes
	return b
}

// WebhookSource replays received webhook events through the translator.
type WebhookSource struct {
	Events     []WebhookEvent
	Translator Translator
}

// Run emits each event as a canonical change, in order.
func (s WebhookSource) Run(ctx context.Context, emit func(canonical.SourceChange) error) error {
	for _, ev := range s.Events {
		c, err := s.Translator.Translate(ctx, ev)
		if err != nil {
			// Park this event and carry on, keeping the adapter's reason
			// and the fetch that failed, if one did.
			reads := c.Reads
			c = canonical.SourceChange{Source: System, SourceEventID: strconv.FormatInt(ev.EventID, 10),
				Kind: canonical.KindUntranslatable, Subject: canonical.ExternalRef{System: System, ObjectType: "company", ExternalID: strconv.FormatInt(ev.ObjectID, 10)},
				OccurredAt: time.UnixMilli(ev.OccurredAt).UTC(), Origin: canonical.OriginOther, Note: err.Error(), Reads: reads}
		}
		c.Raw = ev.Body()
		if err := emit(c); err != nil {
			return err
		}
	}
	return nil
}
