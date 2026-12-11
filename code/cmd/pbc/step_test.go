package main

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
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
