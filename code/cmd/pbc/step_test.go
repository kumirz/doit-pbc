package main

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// keyboard presses Enter on every read and records what was on screen at
// that moment, so a test can see what the presenter saw while it waited.
type keyboard struct {
	screen *bytes.Buffer
	seen   []string
}

func (k *keyboard) Read(p []byte) (int, error) {
	k.seen = append(k.seen, k.screen.String())
	p[0] = '\n'
	return 1, nil
}

func TestDemoStepWaitsForEnterBeforeEachStep(t *testing.T) {
	var out bytes.Buffer
	kb := &keyboard{screen: &out}
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db"), "--step"}, kb, &out); code != 0 {
		t.Fatalf("demo --step exited %d:\n%s", code, out.String())
	}
	if len(kb.seen) != 8 {
		t.Fatalf("waited %d times, want 8: before each of the 7 steps and before the history", len(kb.seen))
	}
	for i, screen := range kb.seen[:7] {
		step := i + 1
		if strings.Contains(screen, fmt.Sprintf("\n%d. ", step)) {
			t.Errorf("step %d was printed before Enter was pressed", step)
		}
		if step > 1 && !strings.Contains(screen, fmt.Sprintf("\n%d. ", step-1)) {
			t.Errorf("waiting for step %d before step %d was shown", step, step-1)
		}
		if !strings.Contains(screen[strings.LastIndex(screen, "\n"):], fmt.Sprintf("Press Enter for step %d", step)) {
			t.Errorf("the prompt before step %d does not name it; screen ends %q", step, screen[max(0, len(screen)-80):])
		}
	}
	if last := kb.seen[7]; !strings.Contains(last, "\n7. ") || strings.Contains(last, "History of") {
		t.Errorf("the last wait should come after step 7 and before the history")
	}
	if !strings.Contains(out.String(), "History of acme.com") {
		t.Errorf("demo --step did not finish with the history")
	}
}

func TestDemoStepCarriesOnWhenInputEnds(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db"), "--step"}, strings.NewReader("\n"), &out); code != 0 {
		t.Fatalf("demo --step with one Enter then EOF exited %d:\n%s", code, out.String())
	}
	for _, want := range []string{"\n7. ", "History of acme.com"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("after input ended the demo stopped early: no %q", want)
		}
	}
}

type noInput struct{ t *testing.T }

func (n noInput) Read([]byte) (int, error) {
	n.t.Error("demo without --step read its input")
	return 0, fmt.Errorf("unexpected read")
}

func TestDemoWithoutStepNeverWaits(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db")}, noInput{t}, &out); code != 0 {
		t.Fatalf("demo exited %d", code)
	}
	if strings.Contains(out.String(), "Press Enter") {
		t.Errorf("demo without --step prompted for Enter")
	}
}

// steps splits demo output into the text of each numbered step.
func steps(out string) map[int]string {
	m := map[int]string{}
	for i := 1; i <= 7; i++ {
		start := strings.Index(out, fmt.Sprintf(" %d. ", i))
		if start < 0 {
			continue
		}
		end := strings.Index(out[start+1:], fmt.Sprintf(" %d. ", i+1))
		if end < 0 {
			end = len(out) - start - 1
		}
		m[i] = out[start : start+1+end]
	}
	return m
}

func TestDemoVerboseShowsPayloadAndCanonicalChanges(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db"), "--verbose"}, nil, &out); code != 0 {
		t.Fatalf("demo --verbose exited %d:\n%s", code, out.String())
	}
	s := steps(strings.Join(strings.Fields(out.String()), " "))
	checks := []struct {
		step int
		want []string
	}{
		{1, []string{"vendor event", "ChangeEventHeader", "001Hs000034AcmeAAA", `"Website": "https://www.acme.com/en"`, `"commitNumber"`, "adapter translation (salesforce)",
			`Website "https://www.acme.com/en" → primaryDomain acme.com`, "NumberOfEmployees 120 → employeeBand B51_200", "Acme Inc",
			"canonical_record (ORGANIZATION)", "│ op │ canonical_id │ entity_type │", "│ + │ org_", "│ Acme Inc │",
			"identity_xref", "│ op │ system │ object_type │ external_id │ canonical_id │ entity_type │",
			"│ + │ salesforce │ Account │ 001Hs000034AcmeAAA │ org_",
			"identity_keys", "│ op │ key_type │ key_value │ canonical_id │", "│ + │ domain │ acme.com │ org_"}},
		{2, []string{"company.creation", `"changeFlag": "CREATED"`, "adapter translation (hubspot)",
			"subscriptionType company.creation → re-read company 9001", `lifecyclestage "salesqualifiedlead" → marketingStage SALES_QUALIFIED`, "│ + │ hubspot │ company │ 9001 │ org_",
			"lifecycle_state", "│ op │ canonical_id │ stage │ marketing_stage │ deals │", "│ was │ org_", "│ now │ org_", "│ lifecycleStage │ marketingStage │ name │", "│ SALES_QUALIFIED │ SALES_QUALIFIED │"}},
		{3, []string{"canonical_record (DEAL)", "│ + │ deal_", "│ Acme - Platform 2027 │", "ACTIVE_DEAL"}},
		{4, []string{"event has no AccountId → re-read Opportunity 006Hs00000AcmeQ1AAC", "IsClosed true, IsWon true → outcome WON"}},
		{5, []string{"vendor event", "no canonical change"}},
	}
	for _, c := range checks {
		for _, w := range c.want {
			if !strings.Contains(s[c.step], w) {
				t.Errorf("step %d lacks %q:\n%s", c.step, w, s[c.step])
			}
		}
	}
	// A new row shows when it was created; an updated row when it was
	// updated. Step 1 only inserts, so its 4 tables show created_at alone.
	if n := strings.Count(s[1], "│ created_at │"); n != 4 || strings.Contains(s[1], "updated_at") {
		t.Errorf("step 1 should show created_at in all 4 tables (got %d) and no updated_at:\n%s", n, s[1])
	}
	// Step 3 updates the organization: its table shows updated_at alone.
	org := s[3][strings.Index(s[3], "canonical_record (ORGANIZATION)"):]
	org = org[:strings.Index(org, "└")]
	if !strings.Contains(org, "updated_at") || strings.Contains(org, "created_at") {
		t.Errorf("an updated record should show updated_at and not created_at:\n%s", org)
	}
	if strings.Contains(out.String(), `"sourceEventId":`) {
		t.Errorf("demo --verbose still prints the SourceChange object; it should show the translation steps instead")
	}
}

func TestDemoVerboseTablesAreAligned(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db"), "--verbose"}, nil, &out); code != 0 {
		t.Fatalf("demo --verbose exited %d", code)
	}
	tables, width := 0, -1
	for _, line := range strings.Split(out.String(), "\n") {
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || !strings.ContainsRune("┌│├└", []rune(trimmed)[0]) {
			width = -1
			continue
		}
		w := utf8.RuneCountInString(line)
		switch {
		case strings.HasPrefix(trimmed, "┌"):
			tables++
			width = w
		case w != width:
			t.Errorf("table line is %d runes wide, its table is %d: %q", w, width, line)
		}
	}
	if tables < 10 {
		t.Errorf("found %d tables in demo --verbose, want one per changed SQLite table (at least 10)", tables)
	}
}

func TestDemoWithoutVerbosePrintsNoPayloads(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db")}, nil, &out); code != 0 {
		t.Fatalf("demo exited %d", code)
	}
	for _, w := range []string{"vendor event", "ChangeEventHeader", "canonical_record"} {
		if strings.Contains(out.String(), w) {
			t.Errorf("plain demo printed %q", w)
		}
	}
}
