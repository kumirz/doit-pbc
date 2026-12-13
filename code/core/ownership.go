package core

import (
	"fmt"
	"time"

	"doit-pbc/canonical"
	"doit-pbc/store"
)

// organization processes an Organization change.
func (r *run) organization() (Outcome, error) {
	fields := r.c.Organization.Fields()
	if r.c.Origin == canonical.OriginPBC {
		// Our own write to a record we have not linked yet: its delivery
		// timed out and the echo beat the retry. The delivery records the
		// link; matching it here would create a second organization.
		if _, linked, err := r.tx.LookupXref(r.c.Subject); err != nil || !linked {
			return Outcome{SkippedEcho, ""}, firstErr(err, r.audit("", "", SkippedEcho,
				"our own write to a record not linked yet; its delivery links it", nil))
		}
	}
	id, parked, err := r.resolveOrganization(fields[canonical.FieldPrimaryDomain])
	if err != nil || parked {
		return Outcome{ParkedAmbiguous, id}, err
	}
	sent := len(fields)
	if fields, err = r.dropEchoes(id, fields); err != nil {
		return Outcome{}, err
	}
	if sent > 0 && len(fields) == 0 {
		return Outcome{SkippedEcho, id}, nil
	}
	rec, _, err := r.tx.GetRecord(id)
	if err != nil {
		return Outcome{}, err
	}
	rec.Entity = canonical.EntityOrganization
	ls, _, err := r.tx.GetLifecycle(id)
	if err != nil {
		return Outcome{}, err
	}

	var decisions []string
	for _, f := range sortedFields(fields) {
		var d string
		if f == canonical.FieldMarketingStage {
			d, err = r.marketing(id, &rec, &ls, fields[f])
		} else {
			d, err = r.orgField(id, &rec, f, fields[f])
		}
		if err != nil {
			return Outcome{}, err
		}
		decisions = append(decisions, d)
	}
	for ns, kv := range r.c.Extensions {
		for k, v := range kv {
			rec.Extensions.Set(ns, k, v)
		}
	}
	if err := r.lifecycle(id, &rec, &ls, canonical.LifecycleReason{Kind: "MARKETING_SIGNAL"}); err != nil {
		return Outcome{}, err
	}
	if err := r.reassertLifecycle(id, &rec, fields); err != nil {
		return Outcome{}, err
	}
	if err := r.tx.PutRecord(id, rec, r.now); err != nil {
		return Outcome{}, err
	}
	return Outcome{summarize(decisions), id}, r.flushWrites()
}

// dropEchoes removes fields that are the PBC's own write coming back. Both
// signals are required: the change says it came from the PBC, and its
// value hashes to what the PBC last wrote. A person who types the same
// value is processed normally.
func (r *run) dropEchoes(id string, fields map[canonical.Field]string) (map[canonical.Field]string, error) {
	if r.c.Origin != canonical.OriginPBC {
		return fields, nil
	}
	kept := map[canonical.Field]string{}
	for _, f := range sortedFields(fields) {
		v, k := fields[f], echoKey(f)
		fs, ok, err := r.tx.GetFieldState(id, k)
		if err != nil {
			return nil, err
		}
		if ok && fs.Wrote(ValueHash(k, v)) {
			if err := r.audit(id, f, SkippedEcho, fmt.Sprintf("our own write of %s=%s coming back", k, v), nil); err != nil {
				return nil, err
			}
			continue
		}
		kept[f] = v
	}
	return kept, nil
}

// stale reports whether this change is older than the value already
// applied to a field, comparing source timestamps (never arrival order).
func (r *run) stale(id string, f canonical.Field) (store.FieldState, string, error) {
	fs, ok, err := r.tx.GetFieldState(id, f)
	if err != nil || !ok || !r.c.OccurredAt.Before(fs.AppliedAt) {
		return fs, "", err
	}
	return fs, fmt.Sprintf("changed at %s, before the value applied from %s at %s",
		r.c.OccurredAt.Format(time.RFC3339), fs.Source, fs.AppliedAt.Format(time.RFC3339)), nil
}

// orgField applies DESIGN §2's rules to one Organization field.
func (r *run) orgField(id string, rec *store.Record, f canonical.Field, v string) (string, error) {
	fs, staleWhy, err := r.stale(id, f)
	if err != nil {
		return "", err
	}
	src := r.c.Source
	rule, ruled := r.p.policy.Fields[f]
	// A provisional value (set by a non-owner before the owner had a record)
	// gives way to the owner's first value, whatever the timestamps say.
	ownerOverProvisional := ruled && src == rule.Owner && fs.Source != "" && fs.Source != rule.Owner
	if staleWhy != "" && !ownerOverProvisional {
		return SkippedStale, r.audit(id, f, SkippedStale, staleWhy, nil)
	}
	cur := rec.Fields[f]
	if cur == v {
		if ruled && src == rule.Owner && fs.Source != "" && fs.Source != src {
			return SkippedNoChange, r.confirmProvisional(id, f, v, fs)
		}
		return SkippedNoChange, r.audit(id, f, SkippedNoChange, "already "+quote(v), nil)
	}
	reason := "accepted from " + string(src)
	if ruled && src != rule.Owner {
		switch rule.Kind {
		case OwnedBy:
			_, ownerHas, err := r.tx.XrefIn(id, rule.Owner)
			if err != nil {
				return "", err
			}
			if ownerHas {
				return RejectedNotOwner, r.reject(id, rule, f, cur, v, fmt.Sprintf("%s is owned by %s", f, rule.Owner))
			}
			reason = fmt.Sprintf("provisional: owner has no record (%s owns %s)", rule.Owner, f)
		case FillIfEmpty:
			if src != rule.Secondary || cur != "" {
				return RejectedNotOwner, r.reject(id, rule, f, cur, v,
					fmt.Sprintf("%s is owned by %s; %s may only fill it while empty", f, rule.Owner, rule.Secondary))
			}
			reason = fmt.Sprintf("filled while empty (owner %s has no value)", rule.Owner)
		case Derived:
			return RejectedNotOwner, r.reject(id, rule, f, cur, v, fmt.Sprintf("%s is derived by the PBC", f))
		}
	}
	if v == "" {
		delete(rec.Fields, f)
	} else {
		rec.Fields[f] = v
	}
	if f == canonical.FieldPrimaryDomain {
		// The domain key tracks the canonical domain, so an old domain
		// stops matching this organization.
		if cur != "" {
			if err := r.tx.DeleteKey(id, "domain", cur); err != nil {
				return "", err
			}
		}
		if v != "" {
			if err := r.tx.PutKey(id, "domain", v, r.now); err != nil {
				return "", err
			}
		}
	}
	if err := r.tx.PutFieldState(id, f, store.FieldState{AppliedAt: r.c.OccurredAt, Source: src, WrittenHashes: fs.WrittenHashes}); err != nil {
		return "", err
	}
	if err := r.audit(id, f, Applied, reason, map[string]any{"from": cur, "to": v}); err != nil {
		return "", err
	}
	if ruled {
		for _, t := range rule.PropagateTo {
			if t != src {
				if err := r.queueWrite(id, t, f, v); err != nil {
					return "", err
				}
			}
		}
	}
	return Applied, nil
}

// confirmProvisional records that the owner now stands behind a value a
// non-owner set provisionally. Nothing changes in the record, but the field
// is the owner's from here: its source becomes the owner, so the next owner
// change is no longer treated as replacing a provisional value, and its
// time moves forward to this change, so an older owner change that arrives
// late is stale. The time never moves backwards, because the owner's first
// change may predate the provisional one. The echo hashes are kept.
func (r *run) confirmProvisional(id string, f canonical.Field, v string, fs store.FieldState) error {
	at := fs.AppliedAt
	if r.c.OccurredAt.After(at) {
		at = r.c.OccurredAt
	}
	if err := r.tx.PutFieldState(id, f, store.FieldState{AppliedAt: at, Source: r.c.Source, WrittenHashes: fs.WrittenHashes}); err != nil {
		return err
	}
	return r.audit(id, f, SkippedNoChange, fmt.Sprintf("already %s; now confirmed by owner %s (was provisional from %s)", quote(v), r.c.Source, fs.Source), nil)
}

// reject records a non-owner's change and, when the field is propagated to
// that system, queues a write restoring the owner's value there.
func (r *run) reject(id string, rule Rule, f canonical.Field, cur, v, reason string) error {
	if err := r.audit(id, f, RejectedNotOwner, reason, map[string]any{"rejected": v, "kept": cur}); err != nil {
		return err
	}
	if cur == "" || !contains(rule.PropagateTo, r.c.Source) {
		return nil
	}
	if err := r.queueWrite(id, r.c.Source, f, cur); err != nil {
		return err
	}
	return r.audit(id, f, Reasserted, fmt.Sprintf("restoring %s=%s in %s", f, quote(cur), r.c.Source), nil)
}

func quote(s string) string { return fmt.Sprintf("%q", s) }

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
