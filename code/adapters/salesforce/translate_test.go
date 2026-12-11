package salesforce_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"doit-pbc/adapters/salesforce"
	"doit-pbc/canonical"
	"doit-pbc/fixtures"
)

const acmeAccount = "001Hs000034AcmeAAA"
const acmeOpp = "006Hs00000AcmeQ1AAC"

func load(t *testing.T, name string) salesforce.ChangeEvent {
	t.Helper()
	b, err := fixtures.Read("salesforce/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var ev salesforce.ChangeEvent
	if err := json.Unmarshal(b, &ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

func orgWithOpportunity() *salesforce.FakeOrg {
	org := salesforce.NewFakeOrg()
	org.Put("Opportunity", acmeOpp, map[string]any{
		"AccountId": acmeAccount, "Name": "Acme - Platform 2027", "StageName": "Closed Won",
		"IsClosed": true, "IsWon": true, "CloseDate": "2026-12-09", "Amount": 48000.0, "CurrencyIsoCode": "GBP",
		"SystemModstamp": "2026-12-09T10:20:00.000+0000",
	})
	return org
}

func translateOne(t *testing.T, tr salesforce.Translator, name string) canonical.SourceChange {
	t.Helper()
	cs, err := tr.Translate(context.Background(), load(t, name))
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 {
		t.Fatalf("%s: got %d changes, want 1", name, len(cs))
	}
	if err := cs[0].Validate(); err != nil {
		t.Fatalf("%s: invalid change: %v", name, err)
	}
	return cs[0]
}

func newTranslator(org *salesforce.FakeOrg) salesforce.Translator {
	return salesforce.Translator{Reader: org, DefaultCurrency: "USD"}
}

func TestAccountCreateMapsToOrganization(t *testing.T) {
	c := translateOne(t, newTranslator(salesforce.NewFakeOrg()), "account_create.json")
	o := c.Organization
	if c.Kind != canonical.KindOrganizationObserved || c.Subject.ExternalID != acmeAccount {
		t.Fatalf("change = %+v", c)
	}
	if o.PrimaryDomain == nil || *o.PrimaryDomain != "acme.com" {
		t.Errorf("domain = %v, want acme.com", o.PrimaryDomain)
	}
	if o.IndustrySector == nil || *o.IndustrySector != canonical.SectorTechnology {
		t.Errorf("sector = %v, want TECHNOLOGY", o.IndustrySector)
	}
	if o.EmployeeBand == nil || *o.EmployeeBand != canonical.Band51To200 {
		t.Errorf("band = %v, want B51_200", o.EmployeeBand)
	}
	if c.SourceEventID != "0004c3e1-7a2b-41f8-a1a7-3b4c5d6e7f80:1:"+acmeAccount {
		t.Errorf("source event id = %q", c.SourceEventID)
	}
	if c.Origin != canonical.OriginOther {
		t.Errorf("origin = %s, want OTHER", c.Origin)
	}
}

func TestIndustryIsLossyAndKeepsRaw(t *testing.T) {
	ev := load(t, "account_create.json")
	ev.Fields["Industry"] = "Banking"
	cs, err := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	if got := *cs[0].Organization.IndustrySector; got != canonical.SectorFinancialServices {
		t.Fatalf("Banking → %s, want FINANCIAL_SERVICES", got)
	}
	if raw := cs[0].Extensions["salesforce"]["industry"]; raw != "Banking" {
		t.Fatalf("raw industry kept = %v, want Banking", raw)
	}
}

func TestFreeMailWebsiteHasNoDomain(t *testing.T) {
	ev := load(t, "account_create.json")
	ev.Fields["Website"] = "gmail.com"
	cs, _ := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), ev)
	if cs[0].Organization.PrimaryDomain != nil {
		t.Fatalf("free-mail website became domain %q", *cs[0].Organization.PrimaryDomain)
	}
}

func TestStageCollapseIsLossy(t *testing.T) {
	for _, label := range []string{"Qualification", "Needs Analysis"} {
		ev := load(t, "opportunity_create.json")
		ev.Fields["StageName"] = label
		cs, err := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), ev)
		if err != nil {
			t.Fatal(err)
		}
		if got := *cs[0].Deal.Stage; got != canonical.DealQualification {
			t.Errorf("%s → %s, want QUALIFICATION", label, got)
		}
		if cs[0].Extensions["salesforce"]["stageLabel"] != label {
			t.Errorf("%s: original label not kept", label)
		}
	}
}

func TestUnknownStageWonStillWon(t *testing.T) {
	c := translateOne(t, newTranslator(orgWithOpportunity()), "opportunity_unknown_stage.json")
	if *c.Deal.Stage != canonical.DealUnclassified || *c.Deal.Outcome != canonical.OutcomeWon {
		t.Fatalf("stage/outcome = %s/%s, want UNCLASSIFIED/WON", *c.Deal.Stage, *c.Deal.Outcome)
	}
	if c.Extensions["salesforce"]["stageLabel"] != "Signed - Awaiting PO" {
		t.Fatal("unknown stage label not kept in extensions")
	}
}

func TestCloseDateSplitsByOutcome(t *testing.T) {
	open := translateOne(t, newTranslator(salesforce.NewFakeOrg()), "opportunity_create.json")
	if open.Deal.ExpectedCloseDate == nil || *open.Deal.ExpectedCloseDate != "2027-01-01" || open.Deal.ClosedOn != nil {
		t.Fatalf("open deal dates = %v / %v", open.Deal.ExpectedCloseDate, open.Deal.ClosedOn)
	}
	won := translateOne(t, newTranslator(orgWithOpportunity()), "opportunity_closed_won.json")
	if won.Deal.ClosedOn == nil || *won.Deal.ClosedOn != "2026-12-09" || won.Deal.ExpectedCloseDate != nil {
		t.Fatalf("won deal dates = %v / %v", won.Deal.ExpectedCloseDate, won.Deal.ClosedOn)
	}
	if won.Deal.Amount != nil {
		t.Fatal("amount was not in changedFields, so it must not be sent")
	}
	if m := open.Deal.Amount; m == nil || m.Currency != "GBP" || m.MinorUnits != 4800000 {
		t.Fatalf("amount = %+v, want GBP 4800000", m)
	}
}

func TestOpportunityUpdateRereadsMissingAccount(t *testing.T) {
	c := translateOne(t, newTranslator(orgWithOpportunity()), "opportunity_closed_won.json")
	if c.Deal.OrganizationRef == nil || c.Deal.OrganizationRef.ExternalID != acmeAccount || c.Deal.OrganizationRef.ObjectType != "Account" {
		t.Fatalf("organization ref = %+v, want the Account from a re-read", c.Deal.OrganizationRef)
	}
	if *c.Deal.Outcome != canonical.OutcomeWon {
		t.Fatalf("outcome = %s, want WON", *c.Deal.Outcome)
	}
}

func TestGapEventRefetches(t *testing.T) {
	c := translateOne(t, newTranslator(orgWithOpportunity()), "opportunity_gap_update.json")
	if c.Note != "REFETCHED_GAP" {
		t.Fatalf("note = %q, want REFETCHED_GAP", c.Note)
	}
	if c.Deal.Outcome == nil || *c.Deal.Outcome != canonical.OutcomeWon || c.Deal.Name == nil || *c.Deal.Name != "Acme - Platform 2027" {
		t.Fatalf("gap change should carry the re-read state, got %+v", c.Deal)
	}
	if got := c.OccurredAt.Format("15:04"); got != "10:20" {
		t.Fatalf("occurredAt = %s, want the re-read SystemModstamp 10:20", got)
	}
	if _, err := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), load(t, "opportunity_gap_update.json")); err == nil {
		t.Fatal("a GAP event whose record cannot be re-read must be an error, not an empty change")
	}
}

func TestMultiRecordEventFansOut(t *testing.T) {
	cs, err := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), load(t, "account_multi_update.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].SourceEventID == cs[1].SourceEventID || cs[1].Subject.ExternalID != "001Hs000034GlbxAAA" {
		t.Fatalf("fan-out = %+v", cs)
	}
}

func TestUpdateOnlySetsChangedFields(t *testing.T) {
	cs, _ := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), load(t, "account_multi_update.json"))
	o := cs[0].Organization
	if o.Name == nil || *o.Name != "Renamed in bulk" {
		t.Fatalf("name = %v", o.Name)
	}
	if o.PrimaryDomain != nil || o.IndustrySector != nil {
		t.Fatal("fields absent from changedFields must stay unset (not cleared)")
	}
}

func TestNulledFieldIsCleared(t *testing.T) {
	ev := load(t, "account_multi_update.json")
	ev.Header.NulledFields = []string{"Website"}
	cs, _ := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), ev)
	if d := cs[0].Organization.PrimaryDomain; d == nil || *d != "" {
		t.Fatalf("a nulled Website should clear the domain, got %v", d)
	}
}

func TestOwnWriteIsMarkedPBC(t *testing.T) {
	ev := load(t, "account_multi_update.json")
	ev.Header.ChangeOrigin = "com/salesforce/api/rest/62.0;client=customer-lifecycle-pbc"
	cs, _ := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), ev)
	if cs[0].Origin != canonical.OriginPBC {
		t.Fatalf("origin = %s, want PBC", cs[0].Origin)
	}
}

// Closed Lost → Closed Won changes StageName and IsWon but not IsClosed, so
// CDC omits IsClosed: the outcome must come from the whole record, not
// only the fields the event happens to carry.
func TestReopenedDealOutcomeUsesWholeRecord(t *testing.T) {
	for _, c := range []struct {
		stage string
		won   bool
		want  canonical.DealOutcome
	}{{"Closed Won", true, canonical.OutcomeWon}, {"Closed Lost", false, canonical.OutcomeLost}} {
		org := salesforce.NewFakeOrg()
		org.Put("Opportunity", acmeOpp, map[string]any{"AccountId": acmeAccount, "StageName": c.stage, "IsClosed": true, "IsWon": c.won})
		ev := load(t, "opportunity_closed_won.json")
		ev.Header.ChangedFields = []string{"StageName", "IsWon", "LastModifiedDate"}
		ev.Fields = map[string]any{"StageName": c.stage, "IsWon": c.won, "LastModifiedDate": 1796811300000.0}
		cs, err := newTranslator(org).Translate(context.Background(), ev)
		if err != nil {
			t.Fatal(err)
		}
		if o := cs[0].Deal.Outcome; o == nil || *o != c.want {
			t.Errorf("%s with IsClosed unchanged: outcome %v, want %s", c.stage, o, c.want)
		}
	}
}

// A delete is not handled in this slice, but it must not vanish: it becomes
// a change the core parks where an operator can see it.
func TestDeleteIsReportedNotDropped(t *testing.T) {
	ev := load(t, "account_create.json")
	ev.Header.ChangeType = "DELETE"
	cs, err := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].Kind != canonical.KindUnsupported || cs[0].Validate() != nil {
		t.Fatalf("delete translated to %+v, want one valid UNSUPPORTED change", cs)
	}
	if cs[0].Subject.ExternalID != acmeAccount || !strings.Contains(cs[0].Note, "DELETE") {
		t.Fatalf("change = %+v, want the Account and a note naming the DELETE", cs[0])
	}
}

// Minor units follow the currency's ISO 4217 exponent, not a fixed 100.
func TestAmountUsesCurrencyExponent(t *testing.T) {
	for _, tc := range []struct {
		amount float64
		cur    string
		want   int64
	}{{1500000, "JPY", 1500000}, {12.345, "KWD", 12345}, {480.5, "USD", 48050}} {
		ev := load(t, "opportunity_create.json")
		ev.Fields["Amount"], ev.Fields["CurrencyIsoCode"] = tc.amount, tc.cur
		cs, err := newTranslator(salesforce.NewFakeOrg()).Translate(context.Background(), ev)
		if err != nil {
			t.Fatal(err)
		}
		if a := cs[0].Deal.Amount; a == nil || a.Currency != tc.cur || a.MinorUnits != tc.want {
			t.Errorf("%v %s: amount = %+v, want %d minor units", tc.amount, tc.cur, a, tc.want)
		}
	}
}

// One event the adapter cannot translate must not stop the events after it,
// and must leave a change behind for the core to park.
func TestSourceParksUntranslatableEventAndContinues(t *testing.T) {
	overflow := load(t, "account_create.json")
	overflow.Header.ChangeType = "GAP_OVERFLOW"
	src := salesforce.Source{Events: []salesforce.ChangeEvent{overflow, load(t, "account_create.json")}, Translator: newTranslator(salesforce.NewFakeOrg())}
	var got []canonical.SourceChange
	if err := src.Run(context.Background(), func(c canonical.SourceChange) error { got = append(got, c); return nil }); err != nil {
		t.Fatalf("Run stopped: %v", err)
	}
	if len(got) != 2 || got[0].Kind != canonical.KindUntranslatable || got[0].Validate() != nil || got[1].Kind != canonical.KindOrganizationObserved {
		t.Fatalf("got %+v, want an UNTRANSLATABLE change then the Account", got)
	}
	if !strings.Contains(got[0].Note, "GAP_OVERFLOW") {
		t.Fatalf("note = %q, want the translator's reason", got[0].Note)
	}
}

// traced returns a translator that records each translation step as
// "from → to".
func traced(org *salesforce.FakeOrg) (salesforce.Translator, *[]string) {
	var steps []string
	tr := newTranslator(org)
	tr.Trace = func(from, to, why string) { steps = append(steps, from+" → "+to) }
	return tr, &steps
}

func hasSteps(t *testing.T, steps []string, want ...string) {
	t.Helper()
	all := strings.Join(steps, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("no translation step %q in:\n%s", w, all)
		}
	}
}

func TestTraceShowsEachAccountMapping(t *testing.T) {
	tr, steps := traced(salesforce.NewFakeOrg())
	translateOne(t, tr, "account_create.json")
	hasSteps(t, *steps,
		"changeType CREATE on Account → kind ORGANIZATION_OBSERVED",
		"transactionKey:sequenceNumber:recordId → sourceEventId 0004c3e1-7a2b-41f8-a1a7-3b4c5d6e7f80:1:"+acmeAccount,
		"commitTimestamp 1796806800000 → occurredAt 2026-12-09T09:00:00Z",
		`Name "Acme Inc" → name "Acme Inc"`,
		`Website "https://www.acme.com/en" → primaryDomain acme.com`,
		`Industry "Technology" → industrySector TECHNOLOGY`,
		"NumberOfEmployees 120 → employeeBand B51_200",
		`BillingCountryCode "GB" → countryCode GB`,
	)
}

// Origin (did the PBC make this change?) feeds echo detection only; the
// trace leaves it out, since "origin OTHER" reads like a source system.
func TestTraceLeavesOutOrigin(t *testing.T) {
	tr, steps := traced(salesforce.NewFakeOrg())
	translateOne(t, tr, "account_create.json")
	for _, s := range *steps {
		if strings.Contains(s, "origin") || strings.Contains(s, "changeOrigin") {
			t.Errorf("trace step %q is about origin", s)
		}
	}
}

func TestTraceShowsOpportunityRereadAndOutcome(t *testing.T) {
	tr, steps := traced(orgWithOpportunity())
	translateOne(t, tr, "opportunity_closed_won.json")
	hasSteps(t, *steps,
		"changeType UPDATE on Opportunity → kind DEAL_OBSERVED",
		"event has no AccountId → re-read Opportunity "+acmeOpp,
		`AccountId "`+acmeAccount+`" → organizationRef salesforce/Account/`+acmeAccount,
		`StageName "Closed Won" → stage CLOSED`,
		"IsClosed true, IsWon true → outcome WON",
		"CloseDate 20796 → closedOn 2026-12-09",
	)
}
