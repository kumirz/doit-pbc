package main

import (
	"context"
	"time"

	"doit-pbc/canonical"
	"doit-pbc/clock"
	"doit-pbc/core"
	"doit-pbc/store"
)

// parkUnknownDeal records a won deal for an Account the PBC has never seen.
func parkUnknownDeal(db string) error {
	st, err := store.Open(db)
	if err != nil {
		return err
	}
	defer st.Close()
	won := canonical.OutcomeWon
	p := core.NewProcessor(st, core.Policy{}, clock.Real{}, nil)
	_, err = p.Handle(context.Background(), canonical.SourceChange{Source: "salesforce", SourceEventID: "t:1:006X", Kind: canonical.KindDealObserved,
		Subject: canonical.ExternalRef{System: "salesforce", ObjectType: "Opportunity", ExternalID: "006X"}, OccurredAt: time.Now(),
		Origin: canonical.OriginOther, Deal: &canonical.DealPatch{Outcome: &won,
			OrganizationRef: &canonical.ExternalRef{System: "salesforce", ObjectType: "Account", ExternalID: "001UNSEEN"}}})
	return err
}

// openConflictAlone records an open identity conflict with no parked change
// beside it, as when the change has since been handled some other way.
func openConflictAlone(db string) error {
	st, err := store.Open(db)
	if err != nil {
		return err
	}
	defer st.Close()
	return st.Tx(context.Background(), func(tx *store.Tx) error {
		_, err := tx.OpenConflict("domain", "initech.com",
			canonical.ExternalRef{System: "hubspot", ObjectType: "company", ExternalID: "77"}, []string{"org_A", "org_B"}, time.Now())
		return err
	})
}
