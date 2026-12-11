package core

import (
	"fmt"

	"doit-pbc/canonical"
	"doit-pbc/store"
)

// deal processes a Deal change: resolve the deal and its organization,
// apply the fields, then re-derive the organization's lifecycle.
func (r *run) deal() (Outcome, error) {
	d := r.c.Deal
	dealID, known, err := r.tx.LookupXref(r.c.Subject)
	if err != nil {
		return Outcome{}, err
	}
	var orgID string
	if d.OrganizationRef != nil {
		if orgID, _, err = r.tx.LookupXref(*d.OrganizationRef); err != nil {
			return Outcome{}, err
		}
	}
	if orgID == "" && known {
		rec, _, err := r.tx.GetRecord(dealID)
		if err != nil {
			return Outcome{}, err
		}
		orgID = rec.Fields[canonical.FieldOrganizationID]
	}
	if orgID == "" {
		parent := "none"
		if d.OrganizationRef != nil {
			parent = string(d.OrganizationRef.System) + " " + d.OrganizationRef.ExternalID
		}
		return Outcome{ParkedMissingParent, dealID}, r.audit(dealID, "", ParkedMissingParent,
			fmt.Sprintf("its organization (%s) is not known yet; replay once it arrives", parent), nil)
	}
	if !known {
		dealID = string(canonical.NewDealID(r.now))
		if err := r.tx.PutXref(dealID, canonical.EntityDeal, r.c.Subject); err != nil {
			return Outcome{}, err
		}
		if err := r.audit(dealID, "", Created, "new deal for "+orgID, nil); err != nil {
			return Outcome{}, err
		}
	}

	rec, _, err := r.tx.GetRecord(dealID)
	if err != nil {
		return Outcome{}, err
	}
	rec.Entity = canonical.EntityDeal
	rec.Fields[canonical.FieldOrganizationID] = orgID
	prevOutcome := rec.Fields[canonical.FieldDealOutcome]
	var decisions []string
	fields := d.Fields()
	for _, f := range sortedFields(fields) {
		dec, err := r.dealField(dealID, &rec, f, fields[f])
		if err != nil {
			return Outcome{}, err
		}
		decisions = append(decisions, dec)
	}
	for ns, kv := range r.c.Extensions {
		for k, v := range kv {
			rec.Extensions.Set(ns, k, v)
		}
	}
	rec.UpdatedAt = r.now
	if err := r.tx.PutRecord(dealID, rec); err != nil {
		return Outcome{}, err
	}
	if err := r.publishOutcome(dealID, orgID, prevOutcome, rec); err != nil {
		return Outcome{}, err
	}

	if outcome := canonical.DealOutcome(rec.Fields[canonical.FieldDealOutcome]); outcome != "" {
		org, _, err := r.tx.GetRecord(orgID)
		if err != nil {
			return Outcome{}, err
		}
		ls, _, err := r.tx.GetLifecycle(orgID)
		if err != nil {
			return Outcome{}, err
		}
		ls.Deals[canonical.DealID(dealID)] = outcome
		kind := "DEAL_OPENED"
		if outcome == canonical.OutcomeWon {
			kind = "DEAL_WON"
		}
		did := canonical.DealID(dealID)
		if err := r.lifecycle(orgID, &org, &ls, canonical.LifecycleReason{Kind: kind, DealID: &did}); err != nil {
			return Outcome{}, err
		}
		if err := r.tx.PutRecord(orgID, org); err != nil {
			return Outcome{}, err
		}
	}
	return Outcome{summarize(decisions), dealID}, r.flushWrites()
}

// dealField applies one Deal field. Deals have a single source in this
// slice, so only staleness and no-change apply.
func (r *run) dealField(id string, rec *store.Record, f canonical.Field, v string) (string, error) {
	_, staleWhy, err := r.stale(id, f)
	if err != nil {
		return "", err
	}
	if staleWhy != "" {
		return SkippedStale, r.audit(id, f, SkippedStale, staleWhy, nil)
	}
	if cur := rec.Fields[f]; cur == v {
		return SkippedNoChange, r.audit(id, f, SkippedNoChange, "already "+quote(v), nil)
	}
	rec.Fields[f] = v
	if err := r.tx.PutFieldState(id, f, store.FieldState{AppliedAt: r.c.OccurredAt, Source: r.c.Source}); err != nil {
		return "", err
	}
	return Applied, r.audit(id, f, Applied, "accepted from "+string(r.c.Source), nil)
}

// publishOutcome publishes pbc.DealWon or pbc.DealLost when this change
// moved the deal's outcome to WON or LOST, once per change of outcome: a
// redelivery or a later edit of a won deal publishes nothing.
func (r *run) publishOutcome(dealID, orgID, prev string, rec store.Record) error {
	now := rec.Fields[canonical.FieldDealOutcome]
	if now == prev {
		return nil
	}
	var eventType string
	switch canonical.DealOutcome(now) {
	case canonical.OutcomeWon:
		eventType = canonical.EventDealWon
	case canonical.OutcomeLost:
		eventType = canonical.EventDealLost
	default:
		return nil
	}
	data := canonical.DealOutcomeData{DealID: canonical.DealID(dealID), OrganizationID: canonical.OrganizationID(orgID)}
	var m canonical.Money
	if _, err := fmt.Sscanf(rec.Fields[canonical.FieldAmount], "%s %d", &m.Currency, &m.MinorUnits); err == nil {
		data.Amount = &m
	}
	if d := rec.Fields[canonical.FieldClosedOn]; d != "" {
		closed := canonical.Date(d)
		data.ClosedOn = &closed
	}
	return r.publish(eventType, canonical.Subject{Type: canonical.EntityDeal, ID: dealID}, data)
}
