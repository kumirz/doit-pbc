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
			return err
		}
		for _, c := range changes {
			if err := emit(c); err != nil {
				return err
			}
		}
	}
	return nil
}
