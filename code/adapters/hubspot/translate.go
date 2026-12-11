package hubspot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"doit-pbc/canonical"
)

// lifecycleIn maps HubSpot lifecycle stages to canonical ones. "other" is
// ambiguous and deliberately absent from both maps: it is ignored.
var lifecycleIn = map[string]canonical.LifecycleStage{
	"subscriber": canonical.StageSubscriber, "lead": canonical.StageProspect,
	"marketingqualifiedlead": canonical.StageMarketingQualified, "salesqualifiedlead": canonical.StageSalesQualified,
	"opportunity": canonical.StageActiveDeal, "customer": canonical.StageCustomer, "evangelist": canonical.StageAdvocate,
}

// lifecycleOut maps canonical lifecycle stages to HubSpot's.
var lifecycleOut = map[canonical.LifecycleStage]string{
	canonical.StageSubscriber: "subscriber", canonical.StageProspect: "lead",
	canonical.StageMarketingQualified: "marketingqualifiedlead", canonical.StageSalesQualified: "salesqualifiedlead",
	canonical.StageActiveDeal: "opportunity", canonical.StageCustomer: "customer", canonical.StageAdvocate: "evangelist",
	canonical.StageFormerCustomer: "other",
}

// industryIn maps a few of HubSpot's ~150 industry values to sectors; the
// rest become OTHER. Lossy: the raw value is kept in extensions.
var industryIn = map[string]canonical.IndustrySector{
	"COMPUTER_SOFTWARE": canonical.SectorTechnology, "INFORMATION_TECHNOLOGY_AND_SERVICES": canonical.SectorTechnology,
	"INTERNET": canonical.SectorTechnology, "BANKING": canonical.SectorFinancialServices, "FINANCIAL_SERVICES": canonical.SectorFinancialServices,
	"INSURANCE": canonical.SectorFinancialServices, "HOSPITAL_HEALTH_CARE": canonical.SectorHealthcare, "RETAIL": canonical.SectorRetail,
	"MANAGEMENT_CONSULTING": canonical.SectorProfessionalServices, "HIGHER_EDUCATION": canonical.SectorEducation,
	"CONSTRUCTION": canonical.SectorConstruction, "GOVERNMENT_ADMINISTRATION": canonical.SectorPublicSector,
}

// CompanyReader reads a company's properties by record id.
type CompanyReader interface {
	GetCompany(ctx context.Context, id string) (map[string]string, error)
}

// Client reads companies from the CRM v3 API.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// GetCompany calls GET /crm/v3/objects/companies/{id}.
func (c Client) GetCompany(ctx context.Context, id string) (map[string]string, error) {
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/crm/v3/objects/companies/"+id+
		"?properties=name,domain,industry,numberofemployees,lifecyclestage", nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, classifyTransport(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, classifyStatus(resp)
	}
	var body struct {
		Properties map[string]string `json:"properties"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, err
	}
	return body.Properties, nil
}

// Translator maps webhook events to canonical changes.
type Translator struct{ API CompanyReader }

// Translate maps one webhook event. A creation event carries no
// properties, so the company is re-read; a property change carries one.
func (t Translator) Translate(ctx context.Context, ev WebhookEvent) (canonical.SourceChange, error) {
	id := strconv.FormatInt(ev.ObjectID, 10)
	c := canonical.SourceChange{
		Source:        System,
		SourceEventID: strconv.FormatInt(ev.EventID, 10),
		Kind:          canonical.KindOrganizationObserved,
		Subject:       canonical.ExternalRef{System: System, ObjectType: "company", ExternalID: id},
		OccurredAt:    time.UnixMilli(ev.OccurredAt).UTC(),
		Origin:        canonical.OriginOther,
		Organization:  &canonical.OrganizationPatch{},
		Extensions:    canonical.Extensions{},
	}
	if ev.SourceID == ownSourceID {
		c.Origin = canonical.OriginPBC
	}
	props := map[string]string{}
	switch ev.SubscriptionType {
	case "company.creation":
		p, err := t.API.GetCompany(ctx, id)
		if err != nil {
			return c, fmt.Errorf("hubspot: re-read company %s: %w", id, err)
		}
		props = p
	case "company.propertyChange":
		props[ev.PropertyName] = ev.PropertyValue
	default:
		return c, fmt.Errorf("hubspot: unsupported subscription %q", ev.SubscriptionType)
	}
	mapCompany(props, &c)
	if len(c.Extensions) == 0 {
		c.Extensions = nil
	}
	return c, nil
}

func ptr[T any](v T) *T { return &v }

func mapCompany(props map[string]string, c *canonical.SourceChange) {
	o := c.Organization
	for k, v := range props {
		switch k {
		case "name":
			o.Name = ptr(v)
		case "domain":
			if d, ok := canonical.NormalizeDomain(v); ok {
				o.PrimaryDomain = ptr(d)
			} else if v == "" {
				o.PrimaryDomain = ptr("")
			}
		case "industry":
			sector, ok := industryIn[v]
			if !ok {
				sector = canonical.SectorOther
			}
			o.IndustrySector = ptr(sector)
			c.Extensions.Set(System, "industry", v)
		case "numberofemployees":
			if n, err := strconv.Atoi(v); err == nil {
				if band, ok := canonical.BandFor(n); ok {
					o.EmployeeBand = ptr(band)
				}
			}
		case "lifecyclestage":
			if stage, ok := lifecycleIn[v]; ok {
				o.MarketingStage = ptr(stage)
			} else if v == "other" || v == "" {
				c.Extensions.Set(System, "lifecyclestage", v) // ambiguous: ignored, never a decision
			} else {
				// A custom stage (numeric id) has no canonical meaning: keep it
				// raw and let the core park the change. Never guess.
				c.Unmapped = append(c.Unmapped, canonical.UnmappedValue{Field: canonical.FieldMarketingStage, Raw: v})
			}
		}
	}
}
