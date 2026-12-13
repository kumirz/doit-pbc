package canonical_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"doit-pbc/canonical"
)

func TestLifecycleRankOrder(t *testing.T) {
	ladder := []canonical.LifecycleStage{
		canonical.StageSubscriber, canonical.StageProspect, canonical.StageMarketingQualified,
		canonical.StageSalesQualified, canonical.StageActiveDeal, canonical.StageCustomer, canonical.StageAdvocate,
	}
	for i := 1; i < len(ladder); i++ {
		if ladder[i].Rank() <= ladder[i-1].Rank() {
			t.Fatalf("%s should rank above %s", ladder[i], ladder[i-1])
		}
	}
	if got := canonical.StageFormerCustomer.Rank(); got != -1 {
		t.Fatalf("FORMER_CUSTOMER rank = %d, want -1", got)
	}
	if got := canonical.MaxStage(canonical.StageActiveDeal, canonical.StageSalesQualified); got != canonical.StageActiveDeal {
		t.Fatalf("MaxStage = %s, want ACTIVE_DEAL", got)
	}
}

func TestNormalizeDomain(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"https://www.Acme.com/about", "acme.com", true},
		{"acme.com:8080", "acme.com", true},
		{"gmail.com", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		got, ok := canonical.NormalizeDomain(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("NormalizeDomain(%q) = (%q, %v), want (%q, %v)", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestIDsArePrefixed(t *testing.T) {
	id := string(canonical.NewOrganizationID(time.Now()))
	if !strings.HasPrefix(id, "org_") || len(id) != 30 {
		t.Fatalf("organization id %q: want org_ prefix and length 30", id)
	}
	if !strings.HasPrefix(string(canonical.NewDealID(time.Now())), "deal_") {
		t.Fatal("deal id should start with deal_")
	}
}

func TestSourceChangeValidate(t *testing.T) {
	valid := canonical.SourceChange{
		Source: "sys", SourceEventID: "e1", Kind: canonical.KindOrganizationObserved,
		Subject:      canonical.ExternalRef{System: "sys", ObjectType: "obj", ExternalID: "1"},
		OccurredAt:   time.Now(),
		Organization: &canonical.OrganizationPatch{},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid change rejected: %v", err)
	}
	noID := valid
	noID.SourceEventID = ""
	if noID.Validate() == nil {
		t.Fatal("missing SourceEventID should be an error")
	}
	noPatch := valid
	noPatch.Organization = nil
	if noPatch.Validate() == nil {
		t.Fatal("ORGANIZATION_OBSERVED without an Organization patch should be an error")
	}
}

// A response body is kept as JSON whatever the vendor sent: JSON as is,
// anything else as a JSON string holding the text, nothing as nothing.
func TestResponseBody(t *testing.T) {
	if got := canonical.ResponseBody([]byte(`{"id":"9001"}`)); string(got) != `{"id":"9001"}` {
		t.Errorf("JSON body = %s, want it as is", got)
	}
	page := "<html>Bad Gateway</html>"
	var text string
	if err := json.Unmarshal(canonical.ResponseBody([]byte(page)), &text); err != nil || text != page {
		t.Errorf("HTML body decodes to %q (%v), want the page text", text, err)
	}
	if got := canonical.ResponseBody(nil); got != nil {
		t.Errorf("empty body = %s, want nil", got)
	}
}
