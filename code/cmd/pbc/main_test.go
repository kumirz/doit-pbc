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
	db := filepath.Join(t.TempDir(), "pbc.db")
	var out bytes.Buffer
	if code := run([]string{"demo", "--db", db}, nil, &out); code != 0 {
		t.Fatalf("demo exited %d", code)
	}
	out.Reset()
	if code := run([]string{"parked", "--db", db}, nil, &out); code != 0 || !strings.Contains(out.String(), "nothing parked") {
		t.Fatalf("after a clean demo, parked exited %d with:\n%s", code, out.String())
	}
	if err := parkUnknownDeal(db); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := run([]string{"parked", "--db", db}, nil, &out); code != 0 || !strings.Contains(out.String(), "PARKED_MISSING_PARENT") || !strings.Contains(out.String(), "not known yet") {
		t.Fatalf("parked exited %d, want the missing-parent deal with its reason:\n%s", code, out.String())
	}
}
