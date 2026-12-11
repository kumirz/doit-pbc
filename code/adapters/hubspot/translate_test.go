package hubspot_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"doit-pbc/adapters/hubspot"
	"doit-pbc/canonical"
	"doit-pbc/fixtures"
)

func load(t *testing.T, name string) hubspot.WebhookEvent {
	t.Helper()
	b, err := fixtures.Read("hubspot/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var ev hubspot.WebhookEvent
	if err := json.Unmarshal(b, &ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

func translator(t *testing.T) (hubspot.Translator, *hubspot.FakeAPI) {
	t.Helper()
	api := hubspot.NewFakeAPI()
	t.Cleanup(api.Close)
	return hubspot.Translator{API: hubspot.Client{BaseURL: api.URL()}}, api
}

func lifecycleChange(value string) hubspot.WebhookEvent {
	return hubspot.WebhookEvent{EventID: 77, SubscriptionType: "company.propertyChange", ObjectID: 9001,
		PropertyName: "lifecyclestage", PropertyValue: value, ChangeSource: "CRM_UI", SourceID: "userId:1", OccurredAt: 1796812200000}
}

func TestLifecycleValuesMap(t *testing.T) {
	tr, _ := translator(t)
	for raw, want := range map[string]canonical.LifecycleStage{
		"salesqualifiedlead": canonical.StageSalesQualified,
		"lead":               canonical.StageProspect,
		"customer":           canonical.StageCustomer, // the core, not the adapter, decides HubSpot may not set it
	} {
		c, err := tr.Translate(context.Background(), lifecycleChange(raw))
		if err != nil {
			t.Fatal(err)
		}
		if c.Organization.MarketingStage == nil || *c.Organization.MarketingStage != want {
			t.Errorf("%s → %v, want %s", raw, c.Organization.MarketingStage, want)
		}
	}
}

func TestUnknownLifecycleIsUnmapped(t *testing.T) {
	tr, _ := translator(t)
	c, err := tr.Translate(context.Background(), load(t, "webhook_custom_lifecycle.json"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Organization.MarketingStage != nil {
		t.Fatalf("an unknown stage must not be guessed, got %s", *c.Organization.MarketingStage)
	}
	if len(c.Unmapped) != 1 || c.Unmapped[0] != (canonical.UnmappedValue{Field: canonical.FieldMarketingStage, Raw: "1035873"}) {
		t.Fatalf("unmapped = %+v", c.Unmapped)
	}
}

func TestOtherLifecycleIsIgnoredNotUnmapped(t *testing.T) {
	tr, _ := translator(t)
	c, _ := tr.Translate(context.Background(), lifecycleChange("other"))
	if c.Organization.MarketingStage != nil || len(c.Unmapped) != 0 {
		t.Fatalf("'other' is ambiguous and ignored (A.4), got %+v / %+v", c.Organization.MarketingStage, c.Unmapped)
	}
}

func TestIndustryKeepsRaw(t *testing.T) {
	tr, _ := translator(t)
	c, _ := tr.Translate(context.Background(), load(t, "webhook_industry_change.json"))
	if c.Organization.IndustrySector == nil || *c.Organization.IndustrySector != canonical.SectorTechnology {
		t.Fatalf("COMPUTER_SOFTWARE → %v, want TECHNOLOGY", c.Organization.IndustrySector)
	}
	if c.Extensions["hubspot"]["industry"] != "COMPUTER_SOFTWARE" {
		t.Fatal("raw industry not kept in extensions")
	}
}

func TestOwnWriteIsMarkedPBC(t *testing.T) {
	tr, _ := translator(t)
	ev := lifecycleChange("customer")
	ev.SourceID = "integration:4242"
	c, _ := tr.Translate(context.Background(), ev)
	if c.Origin != canonical.OriginPBC {
		t.Fatalf("origin = %s, want PBC", c.Origin)
	}
	ev.SourceID = "userId:123"
	c, _ = tr.Translate(context.Background(), ev)
	if c.Origin != canonical.OriginOther {
		t.Fatalf("origin = %s, want OTHER", c.Origin)
	}
}

func TestCreationRereadsCompany(t *testing.T) {
	tr, api := translator(t)
	api.PutCompany("9001", map[string]string{"name": "Acme Inc", "domain": "acme.com", "lifecyclestage": "salesqualifiedlead"})
	c, err := tr.Translate(context.Background(), load(t, "webhook_company_creation.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	o := c.Organization
	if o.Name == nil || *o.Name != "Acme Inc" || o.PrimaryDomain == nil || *o.PrimaryDomain != "acme.com" {
		t.Fatalf("creation should carry the re-read company, got %+v", o)
	}
	if c.SourceEventID != "1001" || c.Subject != (canonical.ExternalRef{System: "hubspot", ObjectType: "company", ExternalID: "9001"}) {
		t.Fatalf("ids = %q %+v", c.SourceEventID, c.Subject)
	}
}

func TestWebhookSourceParksUntranslatableAndContinues(t *testing.T) {
	tr, _ := translator(t)
	unknown := hubspot.WebhookEvent{EventID: 88, SubscriptionType: "company.deletion", ObjectID: 9001, OccurredAt: 1796812200000}
	src := hubspot.WebhookSource{Events: []hubspot.WebhookEvent{unknown, load(t, "webhook_name_change.json")}, Translator: tr}
	var got []canonical.SourceChange
	if err := src.Run(context.Background(), func(c canonical.SourceChange) error { got = append(got, c); return nil }); err != nil {
		t.Fatalf("Run stopped: %v", err)
	}
	if len(got) != 2 || got[0].Kind != canonical.KindUntranslatable || got[0].Validate() != nil || got[0].Subject.ExternalID != "9001" {
		t.Fatalf("got %+v, want an UNTRANSLATABLE change for company 9001 first", got)
	}
	if got[1].Kind != canonical.KindOrganizationObserved {
		t.Fatalf("the name change after it was not processed: %+v", got[1])
	}
}

func TestTraceShowsRereadAndEachProperty(t *testing.T) {
	tr, api := translator(t)
	api.PutCompany("9001", map[string]string{"name": "Acme", "domain": "acme.com", "lifecyclestage": "salesqualifiedlead"})
	var steps []string
	tr.Trace = func(from, to, why string) { steps = append(steps, from+" → "+to) }
	if _, err := tr.Translate(context.Background(), load(t, "webhook_company_creation.json")); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(steps, "\n")
	for _, w := range []string{
		"subscriptionType company.creation → re-read company 9001",
		"eventId 1001 → sourceEventId 1001",
		"occurredAt 1796807700000 → occurredAt 2026-12-09T09:15:00Z",
		`domain "acme.com" → primaryDomain acme.com`,
		`lifecyclestage "salesqualifiedlead" → marketingStage SALES_QUALIFIED`,
		`name "Acme" → name "Acme"`,
	} {
		if !strings.Contains(all, w) {
			t.Errorf("no translation step %q in:\n%s", w, all)
		}
	}
	if strings.Contains(all, "origin") || strings.Contains(all, "sourceId") {
		t.Errorf("the trace should leave out origin:\n%s", all)
	}
	// Properties are mapped in name order, so the trace reads the same every run.
	if d, l, n := strings.Index(all, `domain "`), strings.Index(all, `lifecyclestage "`), strings.Index(all, `name "`); !(d < l && l < n) {
		t.Errorf("properties traced out of name order:\n%s", all)
	}
}
