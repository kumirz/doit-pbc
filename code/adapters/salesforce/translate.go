package salesforce

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"doit-pbc/canonical"
)

// stageMap maps StageName to DealStage (DESIGN §3.3): Salesforce's ten default stages collapse
// into six canonical ones. The original label is always kept in extensions.
var stageMap = map[string]canonical.DealStage{
	"Prospecting":          canonical.DealDiscovery,
	"Qualification":        canonical.DealQualification,
	"Needs Analysis":       canonical.DealQualification,
	"Value Proposition":    canonical.DealSolution,
	"Id. Decision Makers":  canonical.DealSolution,
	"Perception Analysis":  canonical.DealSolution,
	"Proposal/Price Quote": canonical.DealProposal,
	"Negotiation/Review":   canonical.DealNegotiation,
	"Closed Won":           canonical.DealClosed,
	"Closed Lost":          canonical.DealClosed,
}

// industryMap maps Salesforce's Industry picklist (~32 values) to sectors.
// Lossy: the raw value is kept in extensions.
var industryMap = map[string]canonical.IndustrySector{
	"Agriculture": canonical.SectorAgriculture, "Apparel": canonical.SectorRetail, "Banking": canonical.SectorFinancialServices,
	"Biotechnology": canonical.SectorHealthcare, "Chemicals": canonical.SectorManufacturing, "Communications": canonical.SectorMedia,
	"Construction": canonical.SectorConstruction, "Consulting": canonical.SectorProfessionalServices, "Education": canonical.SectorEducation,
	"Electronics": canonical.SectorManufacturing, "Energy": canonical.SectorUtilities, "Engineering": canonical.SectorProfessionalServices,
	"Entertainment": canonical.SectorMedia, "Environmental": canonical.SectorProfessionalServices, "Finance": canonical.SectorFinancialServices,
	"Food & Beverage": canonical.SectorManufacturing, "Government": canonical.SectorPublicSector, "Healthcare": canonical.SectorHealthcare,
	"Hospitality": canonical.SectorHospitality, "Insurance": canonical.SectorFinancialServices, "Machinery": canonical.SectorManufacturing,
	"Manufacturing": canonical.SectorManufacturing, "Media": canonical.SectorMedia, "Not For Profit": canonical.SectorOther,
	"Recreation": canonical.SectorHospitality, "Retail": canonical.SectorRetail, "Shipping": canonical.SectorTransportation,
	"Technology": canonical.SectorTechnology, "Telecommunications": canonical.SectorTechnology, "Transportation": canonical.SectorTransportation,
	"Utilities": canonical.SectorUtilities, "Other": canonical.SectorOther,
}

// Translator maps CDC events to canonical changes.
type Translator struct {
	// Reader re-reads records when an event does not carry enough to map it:
	// GAP events (no field values) and Opportunity updates without AccountId.
	Reader RecordReader
	// DefaultCurrency is assumed when multi-currency is off and events carry
	// no CurrencyIsoCode, an ambiguous mapping.
	DefaultCurrency string
}

// Translate maps one CDC event to one canonical change per record id.
func (t Translator) Translate(ctx context.Context, ev ChangeEvent) ([]canonical.SourceChange, error) {
	h := ev.Header
	switch h.ChangeType {
	case "DELETE", "UNDELETE", "GAP_DELETE", "GAP_UNDELETE":
		// Deletes and merges are designed (DESIGN §4.2, IdentitiesMerged and
		// IdentityRetired) but not in this slice.
		// Report them so the core parks them visibly instead of losing them.
		return Unhandled(ev, canonical.KindUnsupported,
			fmt.Sprintf("Salesforce %s of %s is not handled in this slice; resolve it by hand", h.ChangeType, h.EntityName)), nil
	case "GAP_OVERFLOW":
		return nil, fmt.Errorf("salesforce: GAP_OVERFLOW on %s needs a targeted reconciliation (not in this slice)", h.EntityName)
	}
	var out []canonical.SourceChange
	for _, id := range h.RecordIDs {
		c, err := t.translateRecord(ctx, ev, id)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// Unhandled turns an event into one change per record that the core will
// park with note as its reason. An event with no record ids (an overflow)
// becomes one change keyed on its object type.
func Unhandled(ev ChangeEvent, kind canonical.ChangeKind, note string) []canonical.SourceChange {
	h := ev.Header
	ids := h.RecordIDs
	if len(ids) == 0 {
		ids = []string{"*"}
	}
	at := time.UnixMilli(h.CommitTimestamp).UTC()
	if h.CommitTimestamp == 0 {
		at = time.Unix(0, 0).UTC()
	}
	out := make([]canonical.SourceChange, 0, len(ids))
	for _, id := range ids {
		out = append(out, canonical.SourceChange{
			Source: System, SourceEventID: fmt.Sprintf("%s:%d:%s", h.TransactionKey, h.SequenceNumber, id),
			Kind: kind, Subject: canonical.ExternalRef{System: System, ObjectType: h.EntityName, ExternalID: id},
			OccurredAt: at, Origin: canonical.OriginOther, Note: note,
		})
	}
	return out
}

func (t Translator) translateRecord(ctx context.Context, ev ChangeEvent, id string) (canonical.SourceChange, error) {
	h := ev.Header
	c := canonical.SourceChange{
		Source:        System,
		SourceEventID: fmt.Sprintf("%s:%d:%s", h.TransactionKey, h.SequenceNumber, id),
		Subject:       canonical.ExternalRef{System: System, ObjectType: h.EntityName, ExternalID: id},
		OccurredAt:    time.UnixMilli(h.CommitTimestamp).UTC(),
		Origin:        canonical.OriginOther,
		Extensions:    canonical.Extensions{},
	}
	if strings.Contains(h.ChangeOrigin, "client="+ClientName) {
		c.Origin = canonical.OriginPBC
	}

	fields, present := ev.Fields, sentFields(ev)
	if ev.isGap() {
		// A GAP event says "this record changed, go look": it carries no
		// values. Never translate its (absent) fields; re-read instead.
		rec, err := t.Reader.Get(ctx, h.EntityName, id)
		if err != nil {
			return c, fmt.Errorf("salesforce: re-read %s %s after %s: %w", h.EntityName, id, h.ChangeType, err)
		}
		fields, present = rec, allPresent(rec)
		c.Note = "REFETCHED_GAP"
		if ts, ok := parseModstamp(rec["SystemModstamp"]); ok {
			c.OccurredAt = ts
		}
	}

	switch h.EntityName {
	case "Account":
		c.Kind = canonical.KindOrganizationObserved
		c.Organization = mapAccount(fields, present, c.Extensions)
	case "Opportunity":
		c.Kind = canonical.KindDealObserved
		d, err := t.mapOpportunity(ctx, id, fields, present, c.Extensions)
		if err != nil {
			return c, err
		}
		c.Deal = d
	default:
		return c, fmt.Errorf("salesforce: unsupported entity %q", h.EntityName)
	}
	if len(c.Extensions) == 0 {
		c.Extensions = nil
	}
	return c, nil
}

// sentFields says which fields an event carries: everything for CREATE,
// only changedFields and nulledFields for UPDATE.
func sentFields(ev ChangeEvent) map[string]bool {
	if ev.Header.ChangeType != "UPDATE" {
		return allPresent(ev.Fields)
	}
	p := map[string]bool{}
	for _, f := range ev.Header.ChangedFields {
		p[f] = true
	}
	for _, f := range ev.Header.NulledFields {
		p[f] = true
	}
	return p
}

func allPresent(m map[string]any) map[string]bool {
	p := map[string]bool{}
	for k := range m {
		p[k] = true
	}
	return p
}

func str(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func ptr[T any](v T) *T { return &v }

func mapAccount(f map[string]any, sent map[string]bool, ext canonical.Extensions) *canonical.OrganizationPatch {
	p := &canonical.OrganizationPatch{}
	if sent["Name"] {
		s, _ := str(f["Name"])
		p.Name = ptr(s)
	}
	if sent["Website"] {
		raw, _ := str(f["Website"])
		if d, ok := canonical.NormalizeDomain(raw); ok {
			p.PrimaryDomain = ptr(d)
		} else if raw == "" {
			p.PrimaryDomain = ptr("") // nulled: cleared
		} else {
			ext.Set(System, "website", raw) // free-mail or unparseable: never a key
		}
	}
	if sent["Industry"] {
		raw, _ := str(f["Industry"])
		if raw == "" {
			p.IndustrySector = ptr(canonical.IndustrySector(""))
		} else {
			sector, ok := industryMap[raw]
			if !ok {
				sector = canonical.SectorOther
			}
			p.IndustrySector = ptr(sector)
			ext.Set(System, "industry", raw)
		}
	}
	if sent["NumberOfEmployees"] {
		if n, ok := f["NumberOfEmployees"].(float64); ok {
			if band, ok := canonical.BandFor(int(n)); ok {
				p.EmployeeBand = ptr(band)
			}
		} else if f["NumberOfEmployees"] == nil {
			p.EmployeeBand = ptr(canonical.EmployeeBand(""))
		}
	}
	if sent["BillingCountryCode"] {
		s, _ := str(f["BillingCountryCode"])
		p.CountryCode = ptr(strings.ToUpper(s))
	}
	return p
}

func (t Translator) mapOpportunity(ctx context.Context, id string, f map[string]any, sent map[string]bool, ext canonical.Extensions) (*canonical.DealPatch, error) {
	d := &canonical.DealPatch{}
	// An UPDATE carries only changed fields, so AccountId (and the flags that
	// say how to read CloseDate) are usually absent. Re-read for context.
	ctxFields := f
	if _, ok := str(f["AccountId"]); !ok {
		rec, err := t.Reader.Get(ctx, "Opportunity", id)
		if err != nil {
			return nil, fmt.Errorf("salesforce: re-read Opportunity %s for AccountId: %w", id, err)
		}
		ctxFields = rec
	}
	if acct, ok := str(ctxFields["AccountId"]); ok && acct != "" {
		d.OrganizationRef = &canonical.ExternalRef{System: System, ObjectType: "Account", ExternalID: acct}
	}
	if sent["Name"] {
		s, _ := str(f["Name"])
		d.Name = ptr(s)
	}
	if sent["StageName"] {
		label, _ := str(f["StageName"])
		stage, ok := stageMap[label]
		if !ok {
			stage = canonical.DealUnclassified
		}
		d.Stage = ptr(stage)
		ext.Set(System, "stageLabel", label)
	}
	// Outcome comes from the flags, never the label, so renamed or custom
	// stages still give the right outcome.
	// The record as it now stands: the re-read (or the event itself) with
	// the event's sent fields on top. Closed Lost → Closed Won leaves
	// IsClosed unchanged, so CDC omits it; reading only the event would see
	// an open deal.
	whole := map[string]any{}
	for k, v := range ctxFields {
		whole[k] = v
	}
	for k := range sent {
		whole[k] = f[k]
	}
	if sent["IsClosed"] || sent["IsWon"] {
		d.Outcome = ptr(outcome(whole))
	}
	if sent["Amount"] {
		if amt, ok := f["Amount"].(float64); ok {
			cur, _ := str(f["CurrencyIsoCode"])
			if cur == "" {
				cur = t.DefaultCurrency
			}
			scale := math.Pow10(canonical.MinorUnitExponent(cur))
			d.Amount = &canonical.Money{Currency: cur, MinorUnits: int64(math.Round(amt * scale))}
		}
	}
	if sent["CloseDate"] {
		// One Salesforce field means "expected" while open and "actual" once
		// closed: split it by the record's state.
		if date, ok := closeDate(f["CloseDate"]); ok {
			if closed, _ := whole["IsClosed"].(bool); closed {
				d.ClosedOn = ptr(date)
			} else {
				d.ExpectedCloseDate = ptr(date)
			}
		}
	}
	return d, nil
}

func outcome(f map[string]any) canonical.DealOutcome {
	closed, _ := f["IsClosed"].(bool)
	won, _ := f["IsWon"].(bool)
	switch {
	case closed && won:
		return canonical.OutcomeWon
	case closed:
		return canonical.OutcomeLost
	default:
		return canonical.OutcomeOpen
	}
}

// closeDate reads CDC's Avro date (days since 1970-01-01) or REST's string.
func closeDate(v any) (canonical.Date, bool) {
	switch x := v.(type) {
	case float64:
		return canonical.DateOf(time.Unix(0, 0).UTC().AddDate(0, 0, int(x))), true
	case string:
		if _, err := time.Parse("2006-01-02", x); err == nil {
			return canonical.Date(x), true
		}
	}
	return "", false
}

func parseModstamp(v any) (time.Time, bool) {
	s, ok := v.(string)
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02T15:04:05.000-0700", s)
	return t.UTC(), err == nil
}
