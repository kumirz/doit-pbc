package hubspot_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"doit-pbc/adapters/hubspot"
	"doit-pbc/canonical"
)

func load(t *testing.T, name string) hubspot.WebhookEvent {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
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
