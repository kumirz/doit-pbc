package main

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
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
	if len(kb.seen) != 13 {
		t.Fatalf("waited %d times, want 13: before each of the 12 steps and before the history", len(kb.seen))
	}
	for i, screen := range kb.seen[:12] {
		step := i + 1
		if strings.Contains(screen, fmt.Sprintf("\n%d. ", step)) {
			t.Errorf("step %d was printed before Enter was pressed", step)
		}
		if step > 1 && !strings.Contains(screen, fmt.Sprintf("\n%d. ", step-1)) {
			t.Errorf("waiting for step %d before step %d was shown", step, step-1)
		}
		prompt := strings.TrimSpace(screen[strings.LastIndex(screen, "\n"):])
		want := fmt.Sprintf("Press Enter for step %d: ", step)
		if !strings.HasPrefix(prompt, want) || len(strings.TrimSpace(strings.TrimPrefix(prompt, want))) < 15 {
			t.Errorf("the prompt before step %d should name it and say briefly what it does, got %q", step, prompt)
		}
	}
	if last := kb.seen[12]; !strings.Contains(last, "\n12. ") || strings.Contains(last, "History of") {
		t.Errorf("the last wait should come after step 12 and before the history")
	} else if prompt := strings.TrimSpace(last[strings.LastIndex(last, "\n"):]); !strings.HasPrefix(prompt, "Press Enter for the history: ") {
		t.Errorf("the prompt before the history should say what it shows, got %q", prompt)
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
	for _, want := range []string{"\n12. ", "History of acme.com"} {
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
	for i := 1; i <= 12; i++ {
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
	// The leading space lets step 1, which now opens the output, match " 1. ".
	s := steps(" " + strings.Join(strings.Fields(out.String()), " "))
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
		{6, []string{"REJECTED_NOT_OWNER", "no canonical change"}},
	}
	for _, c := range checks {
		for _, w := range c.want {
			if !strings.Contains(s[c.step], w) {
				t.Errorf("step %d lacks %q:\n%s", c.step, w, s[c.step])
			}
		}
	}
	// A rejected edit and the echoes change no canonical row: rewriting the
	// same content is not a change. (Their bookkeeping rows do change: the
	// inbox, the audit log, and the write that restores the owner's name.)
	canonicalChange := regexp.MustCompile(`canonical database: (canonical_record|lifecycle_state|identity_xref|identity_keys)`)
	for _, step := range []int{6, 7} {
		if m := canonicalChange.FindString(s[step]); m != "" {
			t.Errorf("step %d shows a canonical row changing (%q), though it changes nothing", step, m)
		}
	}
	// A new row shows when it was created; an updated row when it was
	// updated. Step 1 only inserts, so its 4 canonical tables and its
	// outbox (EVENT) table show created_at alone.
	if n := strings.Count(s[1], "│ created_at │"); n != 5 || strings.Contains(s[1], "updated_at") {
		t.Errorf("step 1 should show created_at in 5 tables (got %d) and no updated_at:\n%s", n, s[1])
	}
	// Step 3 updates the organization: its table shows updated_at alone.
	org := s[3][strings.Index(s[3], "canonical_record (ORGANIZATION)"):]
	org = org[:strings.Index(org, "└")]
	if !strings.Contains(org, "updated_at") || strings.Contains(org, "created_at") {
		t.Errorf("an updated record should show updated_at and not created_at:\n%s", org)
	}
	// The bookkeeping tables show beside the canonical ones.
	for _, w := range []string{"sync bookkeeping:", "inbox", "│ ORGANIZATION_OBSERVED │ APPLIED │", "outbox (EVENT)",
		"│ pbc.OrganizationIdentified │", "audit_log", "│ CREATED │", "field_state"} {
		if !strings.Contains(s[1], w) {
			t.Errorf("step 1 lacks %q in its bookkeeping tables", w)
		}
	}
	// The dispatcher's work shows too: step 4's write meets a 429, then lands.
	for _, w := range []string{"outbox (VENDOR_WRITE)", "hubspot 429", "│ now │", "│ DELIVERED │"} {
		if !strings.Contains(s[4], w) {
			t.Errorf("step 4 lacks %q: the dispatcher's outbox changes should show", w)
		}
	}
	if strings.Contains(out.String(), "→ origin") {
		t.Errorf("demo --verbose should not print an origin translation step")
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

func TestDemoVerboseSeparatesEachPart(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db"), "--verbose"}, nil, &out); code != 0 {
		t.Fatalf("demo --verbose exited %d", code)
	}
	outcome := regexp.MustCompile(`^   \S+ +\S+ +\S+ +→ [A-Z_]+$`)
	table := regexp.MustCompile(`^      (canonical_record|lifecycle_state|identity_xref|identity_keys)\b`)
	lines := strings.Split(out.String(), "\n")
	parts := 0
	for i, l := range lines {
		isPart := strings.HasPrefix(l, "   vendor event") || strings.HasPrefix(l, "   adapter translation") ||
			strings.HasPrefix(l, "   canonical database") || strings.HasPrefix(l, "   dispatcher:") ||
			strings.HasPrefix(l, "   waiting") || outcome.MatchString(l) || table.MatchString(l)
		if !isPart {
			continue
		}
		parts++
		if i == 0 || lines[i-1] != "" {
			t.Errorf("no blank line before %q (after %q)", l, lines[max(0, i-1)])
		}
	}
	if strings.Contains(out.String(), "\n\n\n") {
		t.Errorf("demo --verbose prints two blank lines in a row")
	}
	if parts < 50 {
		t.Errorf("found %d printed parts, want every vendor event, translation, outcome, table and dispatcher line", parts)
	}
}

func TestDemoStartsWithTheFirstStep(t *testing.T) {
	for _, args := range [][]string{{"demo"}, {"demo", "--verbose"}} {
		var out bytes.Buffer
		if code := run(append(args, "--db", filepath.Join(t.TempDir(), "pbc.db")), nil, &out); code != 0 {
			t.Fatalf("%v exited %d", args, code)
		}
		if first := out.String(); !strings.HasPrefix(first, "1. ") {
			t.Errorf("%v should open with step 1, got %q", args, first[:min(80, len(first))])
		}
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

// gridLines returns the lines of every bordered table in out, with the
// line before each table (its title).
func gridLines(out string) (lines, titles []string) {
	all := strings.Split(out, "\n")
	for i, line := range all {
		trimmed := strings.TrimLeft(line, " ")
		if trimmed == "" || !strings.ContainsRune("┌│├└", []rune(trimmed)[0]) {
			continue
		}
		lines = append(lines, line)
		if strings.HasPrefix(trimmed, "┌") && i > 0 {
			titles = append(titles, strings.TrimSpace(all[i-1]))
		}
	}
	return lines, titles
}

// A table wider than the terminal wraps: the columns that do not fit go to
// a continuation table that repeats op and the row's key column, so every
// table line fits the width and each row can still be followed.
func TestDemoVerboseWrapsTablesToTheWidth(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db"), "--verbose", "--width", "150"}, nil, &out); code != 0 {
		t.Fatalf("demo --verbose --width 150 exited %d:\n%s", code, out.String())
	}
	lines, titles := gridLines(out.String())
	for _, l := range lines {
		if w := utf8.RuneCountInString(l); w > 150 {
			t.Errorf("table line is %d runes wide, want at most 150: %q", w, l)
		}
	}
	continued := 0
	for _, title := range titles {
		if strings.HasSuffix(title, "(continued)") {
			continued++
		}
	}
	if continued == 0 {
		t.Fatalf("no table wrapped into a continuation at width 150; titles: %q", titles)
	}
	s := out.String()
	if !strings.Contains(s, "outbox (EVENT) (continued)") {
		t.Errorf("the 16-column event table should wrap at width 150")
	}
	// Every continuation table starts with op and the same key column as
	// the table it continues.
	all := strings.Split(s, "\n")
	firstCols := func(header string) string {
		cells := strings.Split(strings.Trim(strings.TrimSpace(header), "│"), "│")
		return strings.TrimSpace(cells[0]) + "," + strings.TrimSpace(cells[1])
	}
	lastKey := ""
	for i, l := range all {
		title := strings.TrimSpace(l)
		if i+2 >= len(all) || !strings.HasPrefix(strings.TrimSpace(all[i+1]), "┌") {
			continue
		}
		key := firstCols(all[i+2])
		if strings.HasSuffix(title, "(continued)") && key != lastKey {
			t.Errorf("continuation %q starts with %q, want %q as in the table it continues", title, key, lastKey)
		}
		lastKey = key
	}
}

// Long values are cut to 32 characters with … in the middle, so one long
// JSON value or event id cannot stretch a table. Canonical ids (30 or 31
// characters) stay whole, so they can be matched across tables.
func TestDemoVerboseTrimsLongValues(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db"), "--verbose", "--width", "0"}, nil, &out); code != 0 {
		t.Fatalf("demo --verbose --width 0 exited %d", code)
	}
	lines, _ := gridLines(out.String())
	trimmed := false
	for _, l := range lines {
		for _, cell := range strings.Split(strings.Trim(strings.TrimSpace(l), "│"), "│") {
			cell = strings.TrimSpace(cell)
			if n := utf8.RuneCountInString(cell); n > 32 && !strings.ContainsAny(cell, "─") {
				t.Errorf("cell is %d characters, want at most 32: %q", n, cell)
			}
			trimmed = trimmed || strings.Contains(cell, "…")
		}
	}
	if !trimmed {
		t.Errorf("no long value was trimmed with …")
	}
	if !regexp.MustCompile(`│ org_[0-9A-Z]{26} +│`).MatchString(out.String()) {
		t.Errorf("canonical org ids should print whole")
	}
}

// Steps 8 to 11: Marketing creates Globex in HubSpot before Sales has an
// Account. HubSpot's values hold, provisionally, until Salesforce links an
// Account; from then on Salesforce owns them and HubSpot's edits are undone.
func TestDemoShowsAHubSpotFirstOrganizationSalesforceLaterOwns(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db")}, nil, &out); code != 0 {
		t.Fatalf("demo exited %d:\n%s", code, out.String())
	}
	flat := " " + strings.Join(strings.Fields(out.String()), " ")
	s := steps(flat)
	checks := []struct {
		step int
		want []string
	}{
		{8, []string{"Globex", "hubspot company 9002 → APPLIED", `HubSpot company 9002: name="Globex"`}},
		{9, []string{"Globex Industries", "hubspot company 9002 → APPLIED", `HubSpot company 9002: name="Globex Industries"`}},
		{10, []string{"salesforce Account 001Hs000034GlobAAA → APPLIED", `HubSpot company 9002: name="Globex Corporation"`}},
		{11, []string{"Globex!!", "hubspot company 9002 → REJECTED_NOT_OWNER", `HubSpot company 9002: name="Globex Corporation"`}},
	}
	for _, c := range checks {
		for _, w := range c.want {
			if !strings.Contains(s[c.step], w) {
				t.Errorf("step %d lacks %q:\n%s", c.step, w, s[c.step])
			}
		}
	}
	i := strings.Index(flat, "History of globex.com")
	if i < 0 {
		t.Fatal("the demo should end with the history of globex.com too")
	}
	h := flat[i:]
	for _, w := range []string{"provisional: owner has no record (salesforce owns name)", "LINKED", "REJECTED_NOT_OWNER name is owned by salesforce"} {
		if !strings.Contains(h, w) {
			t.Errorf("globex.com's history lacks %q:\n%s", w, h)
		}
	}
}

// Step 12: Sales creates a second Account on acme.com. The PBC parks it
// for a person instead of guessing, and Acme's history says why.
func TestDemoShowsADuplicateAccountParkedForAPerson(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", filepath.Join(t.TempDir(), "pbc.db")}, nil, &out); code != 0 {
		t.Fatalf("demo exited %d:\n%s", code, out.String())
	}
	flat := " " + strings.Join(strings.Fields(out.String()), " ")
	step := steps(flat)[12]
	for _, w := range []string{"Acme Holdings", "salesforce Account 001Hs000034HoldAAA → PARKED_AMBIGUOUS_MATCH", "pbc parked"} {
		if !strings.Contains(step, w) {
			t.Errorf("step 12 lacks %q:\n%s", w, step)
		}
	}
	i, j := strings.Index(flat, "History of acme.com"), strings.Index(flat, "History of globex.com")
	if i < 0 || j < i {
		t.Fatal("the demo should end with the history of acme.com, then globex.com")
	}
	if h := flat[i:j]; !strings.Contains(h, "PARKED_AMBIGUOUS_MATCH domain acme.com matches") || !strings.Contains(h, "needs a human") {
		t.Errorf("acme.com's history should show the parked duplicate:\n%s", h)
	}
}
