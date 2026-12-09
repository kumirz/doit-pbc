package core

import (
	"fmt"

	"doit-pbc/canonical"
	"doit-pbc/store"
)

// marketing applies a marketing-stage signal. Only MarketingSource counts,
// and only up to MarketingCap: marketing can qualify, only a deal makes a
// customer (DESIGN §2).
func (r *run) marketing(id string, rec *store.Record, ls *store.LifecycleState, v string) (string, error) {
	f, pol := canonical.FieldMarketingStage, r.p.policy
	if r.c.Source != pol.MarketingSource {
		return RejectedNotOwner, r.audit(id, f, RejectedNotOwner, fmt.Sprintf("only %s sends marketing stages", pol.MarketingSource), nil)
	}
	_, staleWhy, err := r.stale(id, f)
	if err != nil {
		return "", err
	}
	if staleWhy != "" {
		return SkippedStale, r.audit(id, f, SkippedStale, staleWhy, nil)
	}
	stage := canonical.LifecycleStage(v)
	if stage == ls.MarketingStage {
		return SkippedNoChange, r.audit(id, f, SkippedNoChange, "already "+v, nil)
	}
	if stage != "" && (stage.Rank() < 0 || stage.Rank() > pol.MarketingCap.Rank()) {
		return RejectedNotOwner, r.audit(id, f, RejectedNotOwner,
			fmt.Sprintf("marketing may set at most %s; %s comes from deals", pol.MarketingCap, v), map[string]any{"rejected": v})
	}
	ls.MarketingStage = stage
	rec.Fields[f] = v
	if err := r.tx.PutFieldState(id, f, store.FieldState{AppliedAt: r.c.OccurredAt, Source: r.c.Source}); err != nil {
		return "", err
	}
	return Applied, r.audit(id, f, Applied, "marketing signal", nil)
}

// dealStage is what the deals alone justify.
func dealStage(deals map[canonical.DealID]canonical.DealOutcome) canonical.LifecycleStage {
	var s canonical.LifecycleStage
	for _, o := range deals {
		switch o {
		case canonical.OutcomeWon:
			return canonical.StageCustomer
		case canonical.OutcomeOpen:
			s = canonical.StageActiveDeal
		}
	}
	return s
}

// lifecycle derives the stage, forward only: max(previous, marketing
// stage, deal stage). A change publishes CustomerLifecycleChanged and
// queues the new stage to every lifecycle target.
func (r *run) lifecycle(id string, rec *store.Record, ls *store.LifecycleState, reason canonical.LifecycleReason) error {
	prev := ls.Stage
	next := canonical.MaxStage(prev, canonical.MaxStage(ls.MarketingStage, dealStage(ls.Deals)))
	ls.Stage = next
	if err := r.tx.PutLifecycle(id, *ls); err != nil || next == prev {
		return err
	}
	rec.Fields[canonical.FieldLifecycleStage] = string(next)
	if _, err := r.tx.EnqueueEvent(canonical.EventCustomerLifecycleChanged,
		canonical.Subject{Type: canonical.EntityOrganization, ID: id},
		canonical.CustomerLifecycleChangedData{PreviousStage: prev, Stage: next, Reason: reason}, r.now); err != nil {
		return err
	}
	why := reason.Kind
	if reason.DealID != nil {
		why += " " + string(*reason.DealID)
	}
	if err := r.audit(id, canonical.FieldLifecycleStage, LifecycleChanged, fmt.Sprintf("%s → %s (%s)", orNone(prev), next, why), nil); err != nil {
		return err
	}
	for _, t := range r.p.policy.LifecycleTargets {
		if err := r.queueLifecycleWrite(id, t, rec, next); err != nil {
			return err
		}
	}
	return nil
}

// queueLifecycleWrite queues the stage to a target. When the target has
// no record yet, the write carries name and domain so the upsert can
// create one.
func (r *run) queueLifecycleWrite(id string, t canonical.SystemID, rec *store.Record, stage canonical.LifecycleStage) error {
	ref, has, err := r.tx.XrefIn(id, t)
	if err != nil {
		return err
	}
	w := r.writeFor(id, t, ref.ExternalID)
	w.Fields[canonical.FieldLifecycleStage] = string(stage)
	if !has {
		for _, f := range []canonical.Field{canonical.FieldName, canonical.FieldPrimaryDomain} {
			if v := rec.Fields[f]; v != "" {
				w.Fields[f] = v
			}
		}
	}
	return nil
}

// reassertLifecycle corrects a lifecycle target that reported a stage
// other than the derived one (a marketing tool showing "customer" by hand,
// or lagging behind a deal).
func (r *run) reassertLifecycle(id string, rec *store.Record, fields map[canonical.Field]string) error {
	v, sent := fields[canonical.FieldMarketingStage]
	stage := rec.Fields[canonical.FieldLifecycleStage]
	if !sent || stage == "" || v == stage || !contains(r.p.policy.LifecycleTargets, r.c.Source) {
		return nil
	}
	if w := r.writes[r.c.Source]; w != nil && w.Fields[canonical.FieldLifecycleStage] != "" {
		return nil
	}
	if fs, ok, err := r.tx.GetFieldState(id, canonical.FieldMarketingStage); err != nil || (ok && r.c.OccurredAt.Before(fs.AppliedAt)) {
		return err // a stale signal says nothing about what the target shows now
	}
	if canonical.LifecycleStage(v).Rank() > canonical.LifecycleStage(stage).Rank() {
		return r.audit(id, canonical.FieldLifecycleStage, TargetAhead, fmt.Sprintf(
			"%s shows %s, ahead of the derived %s; it will not move a stage backwards without a clear, so a person must clear it there",
			r.c.Source, v, stage), nil)
	}
	if err := r.queueLifecycleWrite(id, r.c.Source, rec, canonical.LifecycleStage(stage)); err != nil {
		return err
	}
	return r.audit(id, canonical.FieldLifecycleStage, Reasserted,
		fmt.Sprintf("%s shows %s; the derived stage is %s", r.c.Source, v, stage), nil)
}

func orNone(s canonical.LifecycleStage) string {
	if s == "" {
		return "(none)"
	}
	return string(s)
}
