package core

import (
	"fmt"
	"strings"

	"doit-pbc/canonical"
)

// resolveOrganization finds or creates the Organization a change is about:
// by cross-reference first, then by domain. It never merges on a guess:
// two candidates, or a candidate that already has a different record in
// the same system, park the change for a human (DESIGN §6, ambiguous
// matching).
func (r *run) resolveOrganization(domain string) (id string, parked bool, err error) {
	// A linked record adds no key here: its domain may yet be rejected.
	// Keys follow the canonical domain as orgField applies it.
	if id, ok, err := r.tx.LookupXref(r.c.Subject); err != nil || ok {
		return id, false, err
	}
	var candidates []string
	if domain != "" {
		if candidates, err = r.tx.FindByKey("domain", domain); err != nil {
			return "", false, err
		}
	}
	conflict := false
	for _, cand := range candidates {
		if _, has, err := r.tx.XrefIn(cand, r.c.Source); err != nil {
			return "", false, err
		} else if has {
			conflict = true // the same system already has a different record for it
		}
	}
	switch {
	case len(candidates) == 0:
		id = string(canonical.NewOrganizationID(r.now))
		return id, false, r.identify(id, domain, Created, "no existing organization matched")
	case len(candidates) == 1 && !conflict:
		id = candidates[0]
		return id, false, r.identify(id, domain, Linked, "matched on domain "+domain)
	}
	cfl, err := r.tx.OpenConflict("domain", domain, r.c.Subject, candidates, r.now)
	if err != nil {
		return "", false, err
	}
	if _, err := r.tx.EnqueueEvent(canonical.EventIdentityConflictDetected,
		canonical.Subject{Type: canonical.EntityOrganization, ID: candidates[0]},
		canonical.IdentityConflictDetectedData{ConflictID: cfl, KeyType: "domain", CandidateIDs: candidates}, r.now); err != nil {
		return "", false, err
	}
	reason := fmt.Sprintf("domain %s matches %s, which already has a %s record; conflict %s needs a human",
		domain, strings.Join(candidates, ", "), r.c.Source, cfl)
	if len(candidates) > 1 {
		reason = fmt.Sprintf("domain %s matches %d organizations; conflict %s needs a human", domain, len(candidates), cfl)
	}
	for _, cand := range candidates {
		if err := r.audit(cand, "", ParkedAmbiguous, reason, map[string]any{"conflictId": cfl}); err != nil {
			return "", false, err
		}
	}
	return "", true, nil
}

func (r *run) identify(id, domain, how, reason string) error {
	if err := r.tx.PutXref(id, canonical.EntityOrganization, r.c.Subject); err != nil {
		return err
	}
	if domain != "" {
		if err := r.tx.PutKey(id, "domain", domain); err != nil {
			return err
		}
	}
	if _, err := r.tx.EnqueueEvent(canonical.EventOrganizationIdentified,
		canonical.Subject{Type: canonical.EntityOrganization, ID: id}, canonical.OrganizationIdentifiedData{How: how}, r.now); err != nil {
		return err
	}
	return r.audit(id, "", how, reason, nil)
}
