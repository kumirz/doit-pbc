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
		changes, err := s.Translator.Translate(ctx, ev)
		if err != nil {
			// Park this event and carry on: one bad event must not hold up
			// the rest of the stream or disappear without a trace.
			changes = Unhandled(ev, canonical.KindUntranslatable, err.Error())
		}
		for _, c := range changes {
			if err := emit(c); err != nil {
				return err
			}
		}
	}
	return nil
}
