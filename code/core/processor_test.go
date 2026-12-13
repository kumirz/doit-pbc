package core_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"doit-pbc/canonical"
	"doit-pbc/clock"
	"doit-pbc/core"
	"doit-pbc/store"
)

// The core is tested with canonical changes only: system ids are opaque
// labels here, and no adapter is involved.
const sf, hs canonical.SystemID = "sf", "hs"

var t0 = time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)

func testPolicy() core.Policy {
	owned := core.Rule{Kind: core.OwnedBy, Owner: sf, PropagateTo: []canonical.SystemID{hs}}
	return core.Policy{
		Fields: map[canonical.Field]core.Rule{
			canonical.FieldName:           owned,
			canonical.FieldPrimaryDomain:  owned,
			canonical.FieldIndustrySector: {Kind: core.OwnedBy, Owner: sf},
			canonical.FieldEmployeeBand:   {Kind: core.FillIfEmpty, Owner: sf, Secondary: hs, PropagateTo: []canonical.SystemID{sf}},
		},
		MarketingSource:  hs,
		MarketingCap:     canonical.StageSalesQualified,
		LifecycleTargets: []canonical.SystemID{hs},
	}
}

type env struct {
	t   *testing.T
	st  *store.Store
	clk *clock.Fake
	p   *core.Processor
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "pbc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	clk := clock.NewFake(t0)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return &env{t: t, st: st, clk: clk, p: core.NewProcessor(st, testPolicy(), clk, log)}
}

func (e *env) handle(c canonical.SourceChange) core.Outcome {
	e.t.Helper()
	out, err := e.p.Handle(context.Background(), c)
	if err != nil {
		e.t.Fatalf("Handle(%s): %v", c.SourceEventID, err)
	}
	return out
}

func ptr[T any](v T) *T { return &v }

func orgChange(src canonical.SystemID, evt, ext string, at time.Time, p canonical.OrganizationPatch) canonical.SourceChange {
	return canonical.SourceChange{Source: src, SourceEventID: evt, Kind: canonical.KindOrganizationObserved,
		Subject: canonical.ExternalRef{System: src, ObjectType: "org", ExternalID: ext}, OccurredAt: at,
		Origin: canonical.OriginOther, Organization: &p}
}

func dealChange(evt, dealExt, acct string, at time.Time, outcome canonical.DealOutcome) canonical.SourceChange {
	d := &canonical.DealPatch{Outcome: ptr(outcome), Name: ptr("Platform 2027")}
	if acct != "" {
		d.OrganizationRef = &canonical.ExternalRef{System: sf, ObjectType: "org", ExternalID: acct}
	}
	return canonical.SourceChange{Source: sf, SourceEventID: evt, Kind: canonical.KindDealObserved,
		Subject: canonical.ExternalRef{System: sf, ObjectType: "deal", ExternalID: dealExt}, OccurredAt: at,
		Origin: canonical.OriginOther, Deal: d}
}

// seedLinked creates "Acme" from sf (A1) and links the hs company (H1) by
// domain. It returns the org id.
func (e *env) seedLinked() string {
	e.t.Helper()
	a := e.handle(orgChange(sf, "sf-1", "A1", t0, canonical.OrganizationPatch{Name: ptr("Acme Inc"), PrimaryDomain: ptr("acme.com"), IndustrySector: ptr(canonical.SectorTechnology)}))
	h := e.handle(orgChange(hs, "hs-1", "H1", t0.Add(time.Minute), canonical.OrganizationPatch{Name: ptr("Acme"), PrimaryDomain: ptr("acme.com"), MarketingStage: ptr(canonical.StageSalesQualified)}))
	if a.CanonicalID == "" || a.CanonicalID != h.CanonicalID {
		e.t.Fatalf("hs company should link to the sf org: %q vs %q", a.CanonicalID, h.CanonicalID)
	}
	return a.CanonicalID
}

func (e *env) events() []store.EventRow {
	e.t.Helper()
	rows, err := e.st.Events(context.Background(), 0, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	return rows
}

func (e *env) lifecycleEvents() []canonical.CustomerLifecycleChangedData {
	var out []canonical.CustomerLifecycleChangedData
	for _, r := range e.events() {
		if r.EventType == canonical.EventCustomerLifecycleChanged {
			var d canonical.CustomerLifecycleChangedData
			_ = json.Unmarshal(r.Data, &d)
			out = append(out, d)
		}
	}
	return out
}

func (e *env) writes() []store.OutboxWrite {
	e.t.Helper()
	ws, err := e.st.Writes(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return ws
}

func (e *env) history(id string) string {
	e.t.Helper()
	h, err := e.st.History(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	var b strings.Builder
	for _, a := range h {
		b.WriteString(string(a.Field) + " " + a.Decision + " " + a.Reason + "\n")
	}
	return b.String()
}

func (e *env) record(id string) store.Record {
	e.t.Helper()
	var r store.Record
	_ = e.st.Tx(context.Background(), func(tx *store.Tx) error { r, _, _ = tx.GetRecord(id); return nil })
	return r
}

func (e *env) stage(id string) canonical.LifecycleStage {
	e.t.Helper()
	var ls store.LifecycleState
	_ = e.st.Tx(context.Background(), func(tx *store.Tx) error { ls, _, _ = tx.GetLifecycle(id); return nil })
	return ls.Stage
}

func TestClosedWonMakesCustomer(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	if got := e.stage(org); got != canonical.StageSalesQualified {
		t.Fatalf("after marketing signal stage = %s, want SALES_QUALIFIED", got)
	}
	e.handle(dealChange("sf-2", "D1", "A1", t0.Add(2*time.Minute), canonical.OutcomeOpen))
	if got := e.stage(org); got != canonical.StageActiveDeal {
		t.Fatalf("after open deal stage = %s, want ACTIVE_DEAL", got)
	}
	won := e.handle(dealChange("sf-3", "D1", "", t0.Add(3*time.Minute), canonical.OutcomeWon))
	if won.Status != core.Applied {
		t.Fatalf("won status = %s", won.Status)
	}
	if got := e.stage(org); got != canonical.StageCustomer {
		t.Fatalf("after won deal stage = %s, want CUSTOMER", got)
	}
	lc := e.lifecycleEvents()
	last := lc[len(lc)-1]
	if last.PreviousStage != canonical.StageActiveDeal || last.Stage != canonical.StageCustomer || last.Reason.Kind != "DEAL_WON" || last.Reason.DealID == nil {
		t.Fatalf("last lifecycle event = %+v", last)
	}
	ws := e.writes()
	lw := ws[len(ws)-1]
	if lw.Target != hs || lw.Fields[canonical.FieldLifecycleStage] != "CUSTOMER" || lw.ExternalID != "H1" || lw.CanonicalID != org {
		t.Fatalf("last write = %+v, want CUSTOMER to hs record H1", lw)
	}
}

func TestDuplicateDeliveryIsNoOp(t *testing.T) {
	e := newEnv(t)
	e.seedLinked()
	e.handle(dealChange("sf-2", "D1", "A1", t0.Add(2*time.Minute), canonical.OutcomeOpen))
	won := dealChange("sf-3", "D1", "", t0.Add(3*time.Minute), canonical.OutcomeWon)
	e.handle(won)
	nWrites, nEvents := len(e.writes()), len(e.events())
	again := e.handle(won)
	if again.Status != core.Duplicate {
		t.Fatalf("second delivery status = %s, want DUPLICATE", again.Status)
	}
	if len(e.writes()) != nWrites || len(e.events()) != nEvents {
		t.Fatal("a duplicate delivery must not queue writes or publish events")
	}
	if n := len(e.lifecycleEvents()); n != 3 { // SALES_QUALIFIED, ACTIVE_DEAL, CUSTOMER
		t.Fatalf("lifecycle events = %d, want 3", n)
	}
}

func TestSameMeaningDifferentMessageIsNoChange(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	n := len(e.writes())
	again := e.handle(orgChange(sf, "sf-reread", "A1", t0.Add(5*time.Minute), canonical.OrganizationPatch{Name: ptr("Acme Inc")}))
	if again.Status != core.SkippedNoChange || len(e.writes()) != n {
		t.Fatalf("status = %s, writes %d→%d; want SKIPPED_NO_CHANGE and no writes", again.Status, n, len(e.writes()))
	}
	if !strings.Contains(e.history(org), "name SKIPPED_NO_CHANGE") {
		t.Fatal("history should explain the no-op")
	}
}

func TestNonOwnerEditRejectedAndReasserted(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	out := e.handle(orgChange(hs, "hs-2", "H1", t0.Add(5*time.Minute), canonical.OrganizationPatch{Name: ptr("ACME!!")}))
	if out.Status != core.RejectedNotOwner {
		t.Fatalf("status = %s, want REJECTED_NOT_OWNER", out.Status)
	}
	if got := e.record(org).Fields[canonical.FieldName]; got != "Acme Inc" {
		t.Fatalf("name = %q, want Acme Inc kept", got)
	}
	ws := e.writes()
	w := ws[len(ws)-1]
	if w.Target != hs || w.Fields[canonical.FieldName] != "Acme Inc" {
		t.Fatalf("last write = %+v, want a reassert of the owner's name to hs", w)
	}
	h := e.history(org)
	if !strings.Contains(h, "name REJECTED_NOT_OWNER name is owned by sf") || !strings.Contains(h, core.Reasserted) {
		t.Fatalf("history does not explain the rejection:\n%s", h)
	}
}

func TestNonOwnerIndustryNeverPropagates(t *testing.T) {
	e := newEnv(t)
	e.seedLinked()
	n := len(e.writes())
	out := e.handle(orgChange(hs, "hs-3", "H1", t0.Add(5*time.Minute), canonical.OrganizationPatch{IndustrySector: ptr(canonical.SectorRetail)}))
	if out.Status != core.RejectedNotOwner {
		t.Fatalf("status = %s", out.Status)
	}
	for _, w := range e.writes()[n:] {
		if w.Target == sf {
			t.Fatalf("a HubSpot industry edit reached sf: %+v", w)
		}
	}
}

func TestFillIfEmpty(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	out := e.handle(orgChange(hs, "hs-4", "H1", t0.Add(5*time.Minute), canonical.OrganizationPatch{EmployeeBand: ptr(canonical.Band51To200)}))
	if out.Status != core.Applied || e.record(org).Fields[canonical.FieldEmployeeBand] != "B51_200" {
		t.Fatalf("fill while empty: status %s", out.Status)
	}
	ws := e.writes()
	if w := ws[len(ws)-1]; w.Target != sf || w.Fields[canonical.FieldEmployeeBand] != "B51_200" || w.ExternalID != "A1" {
		t.Fatalf("filled value should be written to the owner sf, got %+v", w)
	}
	out = e.handle(orgChange(hs, "hs-5", "H1", t0.Add(6*time.Minute), canonical.OrganizationPatch{EmployeeBand: ptr(canonical.Band201To1000)}))
	if out.Status != core.RejectedNotOwner {
		t.Fatalf("second fill status = %s, want REJECTED_NOT_OWNER", out.Status)
	}
}

func TestStaleChangeSkipped(t *testing.T) {
	e := newEnv(t)
	e.seedLinked()
	e.handle(orgChange(hs, "hs-6", "H1", t0.Add(10*time.Minute), canonical.OrganizationPatch{MarketingStage: ptr(canonical.StageMarketingQualified)}))
	out := e.handle(orgChange(hs, "hs-7", "H1", t0.Add(8*time.Minute), canonical.OrganizationPatch{MarketingStage: ptr(canonical.StageProspect)}))
	if out.Status != core.SkippedStale {
		t.Fatalf("older change status = %s, want SKIPPED_STALE", out.Status)
	}
}

func TestMarketingCannotSetCustomer(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	n := len(e.writes())
	out := e.handle(orgChange(hs, "hs-8", "H1", t0.Add(5*time.Minute), canonical.OrganizationPatch{MarketingStage: ptr(canonical.StageCustomer)}))
	if out.Status != core.RejectedNotOwner || e.stage(org) != canonical.StageSalesQualified {
		t.Fatalf("status %s, stage %s; marketing must not set CUSTOMER", out.Status, e.stage(org))
	}
	// hs now shows a stage ahead of the derived one. HubSpot will not move a
	// stage backwards without a clear, so no write is sent; a person is told.
	for _, w := range e.writes()[n:] {
		if _, ok := w.Fields[canonical.FieldLifecycleStage]; ok {
			t.Fatalf("queued a backward lifecycle write %+v", w)
		}
	}
	if !strings.Contains(e.history(org), core.TargetAhead) {
		t.Fatalf("history should say hs is ahead and needs a clear:\n%s", e.history(org))
	}
}

func TestUnknownEnumParks(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	c := orgChange(hs, "hs-9", "H1", t0.Add(5*time.Minute), canonical.OrganizationPatch{})
	c.Unmapped = []canonical.UnmappedValue{{Field: canonical.FieldMarketingStage, Raw: "1035873"}}
	out := e.handle(c)
	if out.Status != core.ParkedUnmapped || e.stage(org) != canonical.StageSalesQualified {
		t.Fatalf("status %s, stage %s", out.Status, e.stage(org))
	}
	if !strings.Contains(e.history(org), "1035873") {
		t.Fatal("history should show the raw unmapped value")
	}
}

func TestAmbiguousDomainParks(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	out := e.handle(orgChange(sf, "sf-9", "A2", t0.Add(5*time.Minute), canonical.OrganizationPatch{Name: ptr("Acme Holdings"), PrimaryDomain: ptr("acme.com")}))
	if out.Status != core.ParkedAmbiguous {
		t.Fatalf("status = %s, want PARKED_AMBIGUOUS_MATCH", out.Status)
	}
	var conflicts int
	for _, r := range e.events() {
		if r.EventType == canonical.EventIdentityConflictDetected {
			conflicts++
		}
		if r.EventType == canonical.EventOrganizationIdentified && r.Subject.ID != org {
			t.Fatal("no second organization may be created for an ambiguous match")
		}
	}
	if conflicts != 1 || !strings.Contains(e.history(org), core.ParkedAmbiguous) {
		t.Fatalf("conflict events = %d; history:\n%s", conflicts, e.history(org))
	}
}

func TestDealForUnknownOrganizationIsParked(t *testing.T) {
	e := newEnv(t)
	out := e.handle(dealChange("sf-x", "D9", "A-unknown", t0, canonical.OutcomeWon))
	if out.Status != core.ParkedMissingParent {
		t.Fatalf("status = %s, want PARKED_MISSING_PARENT", out.Status)
	}
	if len(e.events()) != 0 || len(e.writes()) != 0 {
		t.Fatal("a parked deal must not create organizations, events or writes")
	}
}

func TestEchoNeedsOriginAndHash(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	// The dispatcher records the hash of what it wrote; simulate a delivered
	// lifecycle write of CUSTOMER.
	_ = e.st.Tx(context.Background(), func(tx *store.Tx) error {
		return tx.PutFieldState(org, canonical.FieldLifecycleStage, store.FieldState{AppliedAt: t0, Source: "pbc", WrittenHashes: []string{core.ValueHash(canonical.FieldLifecycleStage, "CUSTOMER")}})
	})
	echo := orgChange(hs, "hs-10", "H1", t0.Add(5*time.Minute), canonical.OrganizationPatch{MarketingStage: ptr(canonical.StageCustomer)})
	echo.Origin = canonical.OriginPBC
	if out := e.handle(echo); out.Status != core.SkippedEcho {
		t.Fatalf("our own write coming back: status %s, want SKIPPED_ECHO", out.Status)
	}
	human := echo
	human.SourceEventID, human.Origin = "hs-11", canonical.OriginOther
	if out := e.handle(human); out.Status != core.RejectedNotOwner {
		t.Fatalf("a human edit with the same value: status %s, want REJECTED_NOT_OWNER (processed, not swallowed)", out.Status)
	}
	other := echo
	other.SourceEventID = "hs-12"
	other.Organization = &canonical.OrganizationPatch{MarketingStage: ptr(canonical.StageMarketingQualified)}
	if out := e.handle(other); out.Status == core.SkippedEcho {
		t.Fatal("origin PBC with a different value is not an echo")
	}
}

func TestLifecycleNeverRegresses(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	e.handle(dealChange("sf-2", "D1", "A1", t0.Add(2*time.Minute), canonical.OutcomeWon))
	n := len(e.lifecycleEvents())
	e.handle(dealChange("sf-3", "D2", "A1", t0.Add(3*time.Minute), canonical.OutcomeLost))
	if e.stage(org) != canonical.StageCustomer || len(e.lifecycleEvents()) != n {
		t.Fatalf("stage %s after a lost deal; lifecycle must move forward only", e.stage(org))
	}
	// The won deal itself is reverted to lost (a corrected close): no deal
	// now justifies CUSTOMER, and the stage must still not fall back.
	e.handle(dealChange("sf-4", "D1", "", t0.Add(4*time.Minute), canonical.OutcomeLost))
	if e.stage(org) != canonical.StageCustomer || len(e.lifecycleEvents()) != n {
		t.Fatalf("stage %s after the won deal was reverted; lifecycle must move forward only", e.stage(org))
	}
}

func TestProvisionalOwnershipBeforeOwnerHasRecord(t *testing.T) {
	e := newEnv(t)
	out := e.handle(orgChange(hs, "hs-1", "H1", t0, canonical.OrganizationPatch{Name: ptr("Initech"), PrimaryDomain: ptr("initech.com")}))
	if out.Status != core.Applied || e.record(out.CanonicalID).Fields[canonical.FieldName] != "Initech" {
		t.Fatalf("with no sf record yet, hs's name is accepted provisionally; status %s", out.Status)
	}
	if !strings.Contains(e.history(out.CanonicalID), "provisional") {
		t.Fatal("history should say the value is provisional")
	}
}

// Our own write to a record we have not linked yet (its delivery timed out
// and its echo beat the retry) must not create a second organization.
func TestOwnWriteForUnlinkedRecordCreatesNothing(t *testing.T) {
	e := newEnv(t)
	c := orgChange(hs, "hs-echo", "H9", t0, canonical.OrganizationPatch{Name: ptr("Initech")})
	c.Origin = canonical.OriginPBC
	if out := e.handle(c); out.Status != core.SkippedEcho || out.CanonicalID != "" {
		t.Fatalf("outcome = %+v, want SKIPPED_ECHO with no identity", out)
	}
	if len(e.events()) != 0 {
		t.Fatal("no organization may be identified from our own echo")
	}
}

// The owner's value replaces a provisional one even if the owner's change
// is older: provisional means "until the owner speaks".
func TestOwnerReplacesProvisionalValueEvenIfOlder(t *testing.T) {
	e := newEnv(t)
	out := e.handle(orgChange(hs, "hs-1", "H1", t0.Add(10*time.Minute), canonical.OrganizationPatch{Name: ptr("Initech"), PrimaryDomain: ptr("initech.com")}))
	sfOut := e.handle(orgChange(sf, "sf-1", "A1", t0, canonical.OrganizationPatch{Name: ptr("Initech Corp"), PrimaryDomain: ptr("initech.com")}))
	if sfOut.CanonicalID != out.CanonicalID {
		t.Fatal("sf account should link by domain")
	}
	if got := e.record(out.CanonicalID).Fields[canonical.FieldName]; got != "Initech Corp" {
		t.Fatalf("name = %q, want the owner's Initech Corp over the provisional value", got)
	}
}

// When the owner's first change confirms a provisional value unchanged, the
// field becomes the owner's from that moment: a later, out-of-order change
// from the owner that predates the confirmation is stale, not applied.
func TestOwnerConfirmingAProvisionalValueTakesItOver(t *testing.T) {
	e := newEnv(t)
	hsOut := e.handle(orgChange(hs, "hs-1", "H1", t0.Add(10*time.Minute), canonical.OrganizationPatch{Name: ptr("Globex"), PrimaryDomain: ptr("globex.com")}))
	sfOut := e.handle(orgChange(sf, "sf-1", "A1", t0.Add(20*time.Minute), canonical.OrganizationPatch{Name: ptr("Globex Corporation"), PrimaryDomain: ptr("globex.com")}))
	org := hsOut.CanonicalID
	if sfOut.CanonicalID != org {
		t.Fatal("sf account should link by domain")
	}

	var fs store.FieldState
	if err := e.st.Tx(context.Background(), func(tx *store.Tx) error {
		var err error
		fs, _, err = tx.GetFieldState(org, canonical.FieldPrimaryDomain)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if fs.Source != sf || !fs.AppliedAt.Equal(t0.Add(20*time.Minute)) {
		t.Fatalf("domain field state = %s at %s, want sf at the confirming change's time %s", fs.Source, fs.AppliedAt, t0.Add(20*time.Minute))
	}

	late := e.handle(orgChange(sf, "sf-late", "A1", t0.Add(15*time.Minute), canonical.OrganizationPatch{PrimaryDomain: ptr("globex.net")}))
	if late.Status != core.SkippedStale {
		t.Fatalf("an sf change older than sf's own confirmation = %s, want SKIPPED_STALE", late.Status)
	}
	if got := e.record(org).Fields[canonical.FieldPrimaryDomain]; got != "globex.com" {
		t.Fatalf("domain = %q, want globex.com kept", got)
	}
}

// The owner's confirmation may be older than the provisional value it
// confirms. The field still becomes the owner's, but its time stays at the
// newer provisional one: it never moves backwards.
func TestOlderOwnerConfirmationKeepsTheNewerTime(t *testing.T) {
	e := newEnv(t)
	org := e.handle(orgChange(hs, "hs-1", "H1", t0.Add(10*time.Minute), canonical.OrganizationPatch{PrimaryDomain: ptr("globex.com")})).CanonicalID
	e.handle(orgChange(sf, "sf-1", "A1", t0, canonical.OrganizationPatch{Name: ptr("Globex Corporation"), PrimaryDomain: ptr("globex.com")}))

	var fs store.FieldState
	if err := e.st.Tx(context.Background(), func(tx *store.Tx) error {
		var err error
		fs, _, err = tx.GetFieldState(org, canonical.FieldPrimaryDomain)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if fs.Source != sf || !fs.AppliedAt.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("domain field state = %s at %s, want sf at the provisional value's newer time", fs.Source, fs.AppliedAt)
	}
	if h := e.history(org); !strings.Contains(h, "now confirmed by owner sf (was provisional from hs)") {
		t.Fatalf("history should record the confirmation:\n%s", h)
	}
}

// Changes the adapters cannot handle park with their reason, visible to
// pbc parked and, for a known record, in its history.
func TestUnhandledChangesParkWithReason(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	del := canonical.SourceChange{Source: sf, SourceEventID: "sf-del", Kind: canonical.KindUnsupported, Origin: canonical.OriginOther,
		Subject: canonical.ExternalRef{System: sf, ObjectType: "org", ExternalID: "A1"}, OccurredAt: t0.Add(time.Hour), Note: "DELETE is not handled"}
	if out := e.handle(del); out.Status != core.ParkedUnsupported || out.CanonicalID != org {
		t.Fatalf("delete: %+v, want PARKED_UNSUPPORTED on %s", out, org)
	}
	bad := canonical.SourceChange{Source: hs, SourceEventID: "hs-bad", Kind: canonical.KindUntranslatable, Origin: canonical.OriginOther,
		Subject: canonical.ExternalRef{System: hs, ObjectType: "org", ExternalID: "H9"}, OccurredAt: t0.Add(time.Hour), Note: "unsupported subscription"}
	if out := e.handle(bad); out.Status != core.ParkedUntranslatable {
		t.Fatalf("untranslatable: %+v", out)
	}
	if !strings.Contains(e.history(org), "PARKED_UNSUPPORTED DELETE is not handled") {
		t.Fatalf("history should show the parked delete:\n%s", e.history(org))
	}
	items, err := e.st.Parked(context.Background())
	if err != nil || len(items) != 2 || items[1].Reason != "unsupported subscription" {
		t.Fatalf("parked = %+v, %v; want both, with reasons", items, err)
	}
}

// Domain keys follow the canonical domain: a changed domain stops matching
// its old value, and a rejected non-owner domain never becomes a key.
func TestDomainKeysFollowCanonicalDomain(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	e.handle(orgChange(sf, "sf-2", "A1", t0.Add(2*time.Minute), canonical.OrganizationPatch{PrimaryDomain: ptr("acme.io")}))
	if out := e.handle(orgChange(hs, "hs-2", "H1", t0.Add(3*time.Minute), canonical.OrganizationPatch{PrimaryDomain: ptr("other.com")})); out.Status != core.RejectedNotOwner {
		t.Fatalf("hs domain edit: %s, want REJECTED_NOT_OWNER", out.Status)
	}
	for _, d := range []string{"acme.com", "other.com"} {
		out := e.handle(orgChange(hs, "hs-new-"+d, "H-"+d, t0.Add(4*time.Minute), canonical.OrganizationPatch{Name: ptr("New Co"), PrimaryDomain: ptr(d)}))
		if out.Status == core.ParkedAmbiguous || out.CanonicalID == org {
			t.Fatalf("a new company on %s matched the old organization: %+v", d, out)
		}
	}
	if id, ok, _ := e.st.Resolve(context.Background(), "acme.io"); !ok || id != org {
		t.Fatalf("acme.io resolves to %q, want %s", id, org)
	}
}

func (e *env) eventsOf(eventType string) []store.EventRow {
	var out []store.EventRow
	for _, r := range e.events() {
		if r.EventType == eventType {
			out = append(out, r)
		}
	}
	return out
}

// Every event one change publishes carries the same trace_id, and the next
// change gets a new one.
func TestEventsFromOneChangeShareTraceID(t *testing.T) {
	e := newEnv(t)
	e.seedLinked()
	e.handle(dealChange("sf-2", "D1", "A1", t0.Add(2*time.Minute), canonical.OutcomeOpen))
	e.handle(dealChange("sf-3", "D1", "", t0.Add(3*time.Minute), canonical.OutcomeWon))
	won := e.eventsOf(canonical.EventDealWon)
	lc := e.eventsOf(canonical.EventCustomerLifecycleChanged)
	if len(won) != 1 || len(lc) == 0 {
		t.Fatalf("got %d DealWon and %d lifecycle events", len(won), len(lc))
	}
	last := lc[len(lc)-1]
	if won[0].TraceID == "" || won[0].TraceID != last.TraceID {
		t.Fatalf("DealWon trace %q and its lifecycle event trace %q should match", won[0].TraceID, last.TraceID)
	}
	if prev := lc[len(lc)-2]; prev.TraceID == last.TraceID {
		t.Fatalf("two changes share trace %q", last.TraceID)
	}
}

// pbc.DealWon and pbc.DealLost are published once per outcome change, about
// the Deal, with its organization, amount and close date.
func TestDealOutcomeEvents(t *testing.T) {
	e := newEnv(t)
	org := e.seedLinked()
	e.handle(dealChange("sf-2", "D1", "A1", t0.Add(2*time.Minute), canonical.OutcomeOpen))
	if n := len(e.eventsOf(canonical.EventDealWon)); n != 0 {
		t.Fatalf("an open deal published %d DealWon", n)
	}
	won := dealChange("sf-3", "D1", "", t0.Add(3*time.Minute), canonical.OutcomeWon)
	won.Deal.Amount = &canonical.Money{Currency: "GBP", MinorUnits: 4800000}
	won.Deal.ClosedOn = ptr(canonical.Date("2026-12-09"))
	out := e.handle(won)
	again := won
	again.SourceEventID = "sf-3-replayed"
	e.handle(again)
	ws := e.eventsOf(canonical.EventDealWon)
	if len(ws) != 1 {
		t.Fatalf("got %d DealWon, want exactly 1", len(ws))
	}
	var d canonical.DealOutcomeData
	_ = json.Unmarshal(ws[0].Data, &d)
	if ws[0].Subject.Type != canonical.EntityDeal || ws[0].Subject.ID != out.CanonicalID || string(d.DealID) != out.CanonicalID ||
		string(d.OrganizationID) != org || d.Amount == nil || d.Amount.MinorUnits != 4800000 || d.ClosedOn == nil || *d.ClosedOn != "2026-12-09" {
		t.Fatalf("DealWon = %+v, data %+v", ws[0].Subject, d)
	}
	e.handle(dealChange("sf-4", "D2", "A1", t0.Add(4*time.Minute), canonical.OutcomeLost))
	if ls := e.eventsOf(canonical.EventDealLost); len(ls) != 1 {
		t.Fatalf("got %d DealLost, want 1", len(ls))
	}
}

// TestCreatedAndUpdatedAtFollowTheClock checks every canonical table
// records when a row was created and last updated, by the processor's
// clock: created_at stays put, updated_at moves with each write.
func TestCreatedAndUpdatedAtFollowTheClock(t *testing.T) {
	e := newEnv(t)
	created := e.clk.Now()
	org := e.seedLinked()
	e.clk.Advance(time.Hour)
	opened := e.clk.Now()
	e.handle(dealChange("sf-2", "D1", "A1", t0.Add(2*time.Minute), canonical.OutcomeOpen))
	e.clk.Advance(time.Hour)
	won := e.clk.Now()
	e.handle(dealChange("sf-3", "D1", "", t0.Add(3*time.Minute), canonical.OutcomeWon))

	rows, err := e.st.CanonicalRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	at := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
	var dealID string
	for _, r := range rows {
		if r.Table == "canonical_record" && r.Cols["entity_type"] == "DEAL" {
			dealID = r.Key
		}
	}
	want := []struct{ table, key, created, updated string }{
		{"canonical_record", org, at(created), at(won)}, // the deal's win moves the org to CUSTOMER
		{"canonical_record", dealID, at(opened), at(won)},
		{"lifecycle_state", org, at(created), at(won)},
		{"identity_xref", "sf/org/A1", at(created), at(created)},
		{"identity_xref", "sf/deal/D1", at(opened), at(opened)},
		{"identity_keys", "domain=acme.com " + org, at(created), at(created)},
	}
	for _, w := range want {
		found := false
		for _, r := range rows {
			if r.Table != w.table || r.Key != w.key {
				continue
			}
			found = true
			if r.Cols["created_at"] != w.created || r.Cols["updated_at"] != w.updated {
				t.Errorf("%s %s: created_at=%q updated_at=%q, want %q and %q", w.table, w.key, r.Cols["created_at"], r.Cols["updated_at"], w.created, w.updated)
			}
		}
		if !found {
			t.Errorf("no %s row %s", w.table, w.key)
		}
	}
}
