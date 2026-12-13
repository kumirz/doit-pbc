package hubspot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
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

// CompanyReader reads a company's properties by record id. It returns
// the fetch it made whatever happens, so a failed one is on record too.
type CompanyReader interface {
	GetCompany(ctx context.Context, id string) (map[string]string, canonical.VendorRead, error)
}

// maxReadBody bounds how much of a response a fetch reads and keeps.
const maxReadBody = 1 << 20

// Client reads companies from the CRM v3 API.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

// GetCompany calls GET /crm/v3/objects/companies/{id}.
func (c Client) GetCompany(ctx context.Context, id string) (map[string]string, canonical.VendorRead, error) {
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	path := "/crm/v3/objects/companies/" + id + "?properties=name,domain,industry,numberofemployees,lifecyclestage"
	read := canonical.VendorRead{Method: http.MethodGet, Path: path}
	failed := func(err error) (map[string]string, canonical.VendorRead, error) {
		if read.Status == 0 {
			read.Error = err.Error()
		}
		return nil, read, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return failed(err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return failed(classifyTransport(err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxReadBody))
	if err != nil {
		return failed(classifyTransport(err))
	}
	read.Status, read.Body = resp.StatusCode, canonical.ResponseBody(b)
	if resp.StatusCode != http.StatusOK {
		resp.Body = io.NopCloser(bytes.NewReader(b)) // classifyStatus reads the body again
		return failed(classifyStatus(resp))
	}
	var body struct {
		Properties map[string]string `json:"properties"`
	}
	if err := json.Unmarshal(b, &body); err != nil {
		return failed(err)
	}
	return body.Properties, read, nil
}

// Translator maps webhook events to canonical changes.
type Translator struct {
	API CompanyReader
	// Trace, when set, is told each translation step as it is made: the
	// HubSpot value, the canonical value it became, and why. pbc demo
	// --verbose prints these; nil costs nothing.
	Trace func(from, to, why string)
}

func (t Translator) step(from, to, why string) {
	if t.Trace != nil {
		t.Trace(from, to, why)
	}
}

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
	t.step(fmt.Sprintf("eventId %d", ev.EventID), "sourceEventId "+c.SourceEventID, "the inbox's dedup key: a redelivery repeats it")
	t.step(fmt.Sprintf("occurredAt %d", ev.OccurredAt), "occurredAt "+c.OccurredAt.Format(time.RFC3339),
		"for staleness: an older change cannot overwrite a newer one")
	props := map[string]string{}
	switch ev.SubscriptionType {
	case "company.creation":
		t.step("subscriptionType company.creation", "re-read company "+id, "the event carries only ids, no properties")
		p, read, err := t.API.GetCompany(ctx, id)
		c.Reads = append(c.Reads, read)
		if err != nil {
			return c, fmt.Errorf("hubspot: re-read company %s: %w", id, err)
		}
		props = p
	case "company.propertyChange":
		t.step("subscriptionType company.propertyChange", "one property: "+ev.PropertyName, "the event carries the changed property only")
		props[ev.PropertyName] = ev.PropertyValue
	default:
		return c, fmt.Errorf("hubspot: unsupported subscription %q", ev.SubscriptionType)
	}
	t.mapCompany(props, &c)
	if len(c.Extensions) == 0 {
		c.Extensions = nil
	}
	return c, nil
}

func ptr[T any](v T) *T { return &v }

// mapCompany maps properties in name order: each maps on its own, so the
// order changes nothing but keeps the trace the same from run to run.
func (t Translator) mapCompany(props map[string]string, c *canonical.SourceChange) {
	o := c.Organization
	names := make([]string, 0, len(props))
	for k := range props {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		v := props[k]
		from := fmt.Sprintf("%s %q", k, v)
		switch k {
		case "name":
			o.Name = ptr(v)
			t.step(from, fmt.Sprintf("name %q", v), "copied as is; the core decides whether HubSpot may set it")
		case "domain":
			if d, ok := canonical.NormalizeDomain(v); ok {
				o.PrimaryDomain = ptr(d)
				t.step(from, "primaryDomain "+d, "normalised; this is the identity match key")
			} else if v == "" {
				o.PrimaryDomain = ptr("")
				t.step(from, "primaryDomain cleared", "the property was emptied")
			} else {
				t.step(from, "(dropped)", "free-mail or unparseable: never a match key")
			}
		case "industry":
			sector, ok := industryIn[v]
			why := "mapped to a sector (lossy); raw value kept in extensions.hubspot.industry"
			if !ok {
				sector = canonical.SectorOther
				why = "not in the map, so OTHER; raw value kept in extensions.hubspot.industry"
			}
			o.IndustrySector = ptr(sector)
			c.Extensions.Set(System, "industry", v)
			t.step(from, "industrySector "+string(sector), why)
		case "numberofemployees":
			if n, err := strconv.Atoi(v); err == nil {
				if band, ok := canonical.BandFor(n); ok {
					o.EmployeeBand = ptr(band)
					t.step(from, "employeeBand "+string(band), "a headcount becomes a band")
				}
			}
		case "lifecyclestage":
			if stage, ok := lifecycleIn[v]; ok {
				o.MarketingStage = ptr(stage)
				t.step(from, "marketingStage "+string(stage), "a marketing signal only: the PBC derives the lifecycle itself")
			} else if v == "other" || v == "" {
				c.Extensions.Set(System, "lifecyclestage", v) // ambiguous: ignored, never a decision
				t.step(from, "extensions.hubspot.lifecyclestage", "ambiguous: kept, never used for a decision")
			} else {
				// A custom stage (numeric id) has no canonical meaning: keep it
				// raw and let the core park the change. Never guess.
				c.Unmapped = append(c.Unmapped, canonical.UnmappedValue{Field: canonical.FieldMarketingStage, Raw: v})
				t.step(from, "unmapped", "a custom stage with no canonical meaning: the core will park the change")
			}
		default:
			t.step(from, "(ignored)", "not a property the PBC maps")
		}
	}
}
