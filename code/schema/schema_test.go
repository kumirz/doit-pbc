package schema_test

import (
	"encoding/json"
	"io/fs"
	"sort"
	"testing"
	"time"

	"doit-pbc/canonical"
	"doit-pbc/schema"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func compile(t *testing.T, name string) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	err := fs.WalkDir(schema.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(schema.FS(), p)
		if err != nil {
			return err
		}
		doc, err := jsonschema.UnmarshalJSON(bytesReader(b))
		if err != nil {
			return err
		}
		return c.AddResource(schema.BaseURL+p[len("canonical/v1/"):], doc)
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile(schema.BaseURL + name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func validate(t *testing.T, s *jsonschema.Schema, v any) error {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytesReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return s.Validate(inst)
}

func schemaEnum(t *testing.T, def string) []string {
	t.Helper()
	b, err := fs.ReadFile(schema.FS(), "canonical/v1/enums.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Defs map[string]struct {
			Enum []string `json:"enum"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	e, ok := doc.Defs[def]
	if !ok {
		t.Fatalf("enums.schema.json has no $defs/%s", def)
	}
	return e.Enum
}

func sameSet[T ~string](t *testing.T, name string, goVals []T, schemaVals []string) {
	t.Helper()
	g := make([]string, len(goVals))
	for i, v := range goVals {
		g[i] = string(v)
	}
	sort.Strings(g)
	s := append([]string(nil), schemaVals...)
	sort.Strings(s)
	if len(g) != len(s) {
		t.Fatalf("%s: Go has %v, schema has %v", name, g, s)
	}
	for i := range g {
		if g[i] != s[i] {
			t.Fatalf("%s: Go has %v, schema has %v", name, g, s)
		}
	}
}

func TestGoEnumsMatchSchema(t *testing.T) {
	sameSet(t, "LifecycleStage", canonical.AllLifecycleStages(), schemaEnum(t, "LifecycleStage"))
	sameSet(t, "DealStage", canonical.AllDealStages(), schemaEnum(t, "DealStage"))
	sameSet(t, "DealOutcome", canonical.AllDealOutcomes(), schemaEnum(t, "DealOutcome"))
	sameSet(t, "IndustrySector", canonical.AllIndustrySectors(), schemaEnum(t, "IndustrySector"))
	sameSet(t, "EmployeeBand", canonical.AllEmployeeBands(), schemaEnum(t, "EmployeeBand"))
}

func ptr[T any](v T) *T { return &v }

func TestCanonicalValuesValidate(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 15, 2, 0, time.UTC)
	org := canonical.Organization{
		ID: canonical.NewOrganizationID(now), Name: "Acme Inc", PrimaryDomain: ptr("acme.com"),
		IndustrySector: ptr(canonical.SectorTechnology), EmployeeBand: ptr(canonical.Band51To200),
		CountryCode: ptr("GB"), LifecycleStage: canonical.StageCustomer,
		Extensions: canonical.Extensions{"crm": {"stageLabel": "Closed Won"}},
	}
	if err := validate(t, compile(t, "organization.schema.json"), org); err != nil {
		t.Fatalf("organization should validate: %v", err)
	}

	dealID := canonical.NewDealID(now)
	data, _ := json.Marshal(canonical.CustomerLifecycleChangedData{
		PreviousStage: canonical.StageActiveDeal, Stage: canonical.StageCustomer,
		Reason: canonical.LifecycleReason{Kind: "DEAL_WON", DealID: &dealID},
	})
	env := canonical.EventEnvelope{
		EventID: "01JF8Z3W9Q4K7N2M5P6R8T0V1X", TraceID: canonical.NewTraceID(), EventType: canonical.EventCustomerLifecycleChanged, SchemaVersion: "1.0",
		OccurredAt: now, Subject: canonical.Subject{Type: canonical.EntityOrganization, ID: string(org.ID)},
		Sequence: 7, Data: data,
	}
	if err := validate(t, compile(t, "event-envelope.schema.json"), env); err != nil {
		t.Fatalf("envelope should validate: %v", err)
	}
	var payload any
	_ = json.Unmarshal(data, &payload)
	if err := validate(t, compile(t, "customer-lifecycle-changed.schema.json"), payload); err != nil {
		t.Fatalf("CustomerLifecycleChanged data should validate: %v", err)
	}
}

func TestSchemaRejectsUnknownEnum(t *testing.T) {
	bad := map[string]any{
		"id": string(canonical.NewOrganizationID(time.Now())), "name": "Acme", "lifecycleStage": "customer",
	}
	if validate(t, compile(t, "organization.schema.json"), bad) == nil {
		t.Fatal(`lifecycleStage "customer" (a vendor value) must not validate`)
	}
}

// The envelope is the one DESIGN §4.2 publishes: pbc.-prefixed event types,
// snake_case event_id and trace_id, and a subject type of "Organization".
func TestEnvelopeFollowsDesignContract(t *testing.T) {
	for _, et := range []string{canonical.EventCustomerLifecycleChanged, canonical.EventOrganizationIdentified,
		canonical.EventIdentityConflictDetected, canonical.EventDealWon, canonical.EventDealLost} {
		if len(et) < 5 || et[:4] != "pbc." {
			t.Fatalf("event type %q has no pbc. prefix", et)
		}
	}
	now := time.Date(2026, 12, 9, 10, 15, 2, 0, time.UTC)
	org := canonical.NewOrganizationID(now)
	env := canonical.EventEnvelope{
		EventID: "01JF8Z3W9Q4K7N2M5P6R8T0V1X", TraceID: canonical.NewTraceID(), EventType: canonical.EventOrganizationIdentified,
		SchemaVersion: "1.0", OccurredAt: now, Subject: canonical.Subject{Type: canonical.EntityOrganization, ID: string(org)},
		Sequence: 1, Data: json.RawMessage(`{"how":"CREATED"}`),
	}
	b, _ := json.Marshal(env)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if _, ok := m["event_id"]; !ok {
		t.Fatalf("no event_id in %s", b)
	}
	if _, ok := m["eventId"]; ok {
		t.Fatalf("eventId should be event_id: %s", b)
	}
	if tr, _ := m["trace_id"].(string); len(tr) != 22 {
		t.Fatalf("trace_id = %q, want 22 base64url characters", m["trace_id"])
	}
	if typ := m["subject"].(map[string]any)["type"]; typ != "Organization" {
		t.Fatalf("subject.type = %v, want Organization", typ)
	}
	if err := validate(t, compile(t, "event-envelope.schema.json"), env); err != nil {
		t.Fatalf("envelope should validate: %v", err)
	}
	var back canonical.EventEnvelope
	if err := json.Unmarshal(b, &back); err != nil || back.Subject.Type != canonical.EntityOrganization || back.TraceID != env.TraceID {
		t.Fatalf("round trip = %+v, %v", back, err)
	}
}

func TestDealOutcomeDataValidates(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 15, 2, 0, time.UTC)
	closed := canonical.Date("2026-12-09")
	data := canonical.DealOutcomeData{DealID: canonical.NewDealID(now), OrganizationID: canonical.NewOrganizationID(now),
		Amount: &canonical.Money{Currency: "GBP", MinorUnits: 4800000}, ClosedOn: &closed}
	if err := validate(t, compile(t, "deal-outcome.schema.json"), data); err != nil {
		t.Fatalf("deal outcome data should validate: %v", err)
	}
}
