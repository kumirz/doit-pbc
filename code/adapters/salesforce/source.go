package salesforce

import (
	"context"

	"doit-pbc/canonical"
)

// Source replays recorded CDC events, as a Pub/Sub subscriber would deliver
// them, translating each into canonical changes.
type Source struct {
	Events     []ChangeEvent
	Translator Translator
}

// Run emits every event's canonical changes in order.
func (s Source) Run(ctx context.Context, emit func(canonical.SourceChange) error) error {
	for _, ev := range s.Events {
		changes, reads, err := s.Translator.translate(ctx, ev)
		if err != nil {
			// Park this event and carry on: one bad event must not hold up
			// the rest of the stream or disappear without a trace. Each
			// parked change keeps the fetches made for its record.
			changes = Unhandled(ev, canonical.KindUntranslatable, err.Error())
			for i := range changes {
				changes[i].Reads = reads[changes[i].Subject.ExternalID]
			}
		}
		raw := ev.Body() // one event can name several records: each change keeps all of it
		for _, c := range changes {
			c.Raw = raw
			if err := emit(c); err != nil {
				return err
			}
		}
	}
	return nil
}
