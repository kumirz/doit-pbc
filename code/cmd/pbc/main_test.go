package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestDemoRunsAndExplains(t *testing.T) {
	db := filepath.Join(t.TempDir(), "pbc.db")
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", db}, nil, &out); code != 0 {
		t.Fatalf("demo exited %d:\n%s", code, out.String())
	}
	for _, want := range []string{"customer", "RETRY_SCHEDULED", "DUPLICATE", "REJECTED_NOT_OWNER", "SKIPPED_ECHO", "LIFECYCLE_CHANGED"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("demo output lacks %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if code := run([]string{"history", "acme.com", "--db", db}, nil, &out); code != 0 || !strings.Contains(out.String(), "DEAL_WON") {
		t.Fatalf("history exited %d, want DEAL_WON in:\n%s", code, out.String())
	}

	out.Reset()
	if code := run([]string{"events", "--db", db}, nil, &out); code != 0 {
		t.Fatalf("events exited %d:\n%s", code, out.String())
	}
	var last map[string]any
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &last); err != nil || last["eventType"] == nil {
		t.Fatalf("events should print one JSON envelope per line, got %q (%v)", lines[len(lines)-1], err)
	}
}

func TestUnknownCommandIsUsageError(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"frobnicate"}, nil, &out); code != 2 || !strings.Contains(out.String(), "usage") {
		t.Fatalf("exit %d, output %q; want 2 and usage", code, out.String())
	}
	if code := run([]string{"history", "nobody.example", "--db", filepath.Join(t.TempDir(), "x.db")}, nil, &out); code != 1 {
		t.Fatalf("history of an unknown domain exited %d, want 1", code)
	}
}

func TestParkedListsWhatNeedsAPerson(t *testing.T) {
	var out bytes.Buffer
	if code := run([]string{"parked", "--db", filepath.Join(t.TempDir(), "empty.db")}, nil, &out); code != 0 || strings.TrimSpace(out.String()) != "nothing parked" {
		t.Fatalf("on an empty database, parked exited %d with:\n%s", code, out.String())
	}

	db := filepath.Join(t.TempDir(), "pbc.db")
	out.Reset()
	if code := run([]string{"demo", "--db", db}, nil, &out); code != 0 {
		t.Fatalf("demo exited %d", code)
	}
	// Step 12 leaves one thing for a person: the duplicate Account, parked,
	// and the open conflict that says what to decide.
	out.Reset()
	if code := run([]string{"parked", "--db", db}, nil, &out); code != 0 {
		t.Fatalf("parked exited %d:\n%s", code, out.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("after the demo, parked should list the duplicate and its conflict, got:\n%s", out.String())
	}
	if !strings.Contains(lines[0], "inbox") || !strings.Contains(lines[0], "PARKED_AMBIGUOUS_MATCH") || !strings.Contains(lines[0], "salesforce|Account|001Hs000034HoldAAA") {
		t.Errorf("first line should be the parked duplicate: %s", lines[0])
	}
	if !strings.Contains(lines[1], "conflict cfl_") || !strings.Contains(lines[1], "OPEN") ||
		!strings.Contains(lines[1], "salesforce|Account|001Hs000034HoldAAA") || !strings.Contains(lines[1], "domain acme.com matches org_") {
		t.Errorf("second line should be the open conflict: %s", lines[1])
	}

	if err := parkUnknownDeal(db); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := run([]string{"parked", "--db", db}, nil, &out); code != 0 || !strings.Contains(out.String(), "PARKED_MISSING_PARENT") || !strings.Contains(out.String(), "not known yet") {
		t.Fatalf("parked exited %d, want the missing-parent deal with its reason:\n%s", code, out.String())
	}
}

// A conflict is listed even when nothing else is parked: "nothing parked"
// would hide a decision still waiting for a person.
func TestParkedListsAConflictOnItsOwn(t *testing.T) {
	db := filepath.Join(t.TempDir(), "pbc.db")
	if err := openConflictAlone(db); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := run([]string{"parked", "--db", db}, nil, &out); code != 0 {
		t.Fatalf("parked exited %d:\n%s", code, out.String())
	}
	got := out.String()
	if strings.Contains(got, "nothing parked") || !strings.Contains(got, "hubspot|company|77: domain initech.com matches org_A, org_B") {
		t.Fatalf("parked should list the lone conflict, got:\n%s", got)
	}
}
