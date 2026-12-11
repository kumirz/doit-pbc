// Command pbc runs the Customer Identity & Lifecycle slice.
//
//	pbc demo    [--db pbc.db] [--step]        replay the closed-won story against fake vendors;
//	                                          --step waits for Enter before each step;
//	                                          --verbose prints each vendor event, the canonical
//	                                          change the adapter made of it, and the canonical rows it touched
//	pbc history <org-id|domain> [--db pbc.db] why a record is the way it is
//	pbc events  [--db pbc.db]                 the published event feed, one JSON envelope per line
//	pbc parked  [--db pbc.db]                 everything waiting for a person: parked changes, parked and dead-lettered writes
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"doit-pbc/adapters/hubspot"
	"doit-pbc/adapters/salesforce"
	"doit-pbc/app"
	"doit-pbc/canonical"
	"doit-pbc/core"
	"doit-pbc/fixtures"
	"doit-pbc/ports"
	"doit-pbc/store"
)

const usage = `usage:
  pbc demo    [--db pbc.db] [--step] [--verbose]
  pbc history <org-id|domain> [--db pbc.db]
  pbc events  [--db pbc.db]
  pbc parked  [--db pbc.db]
`

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout)) }

// run executes one command. in is read only by demo --step; nil means no input.
func run(args []string, in io.Reader, out io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(out, usage)
		return 2
	}
	cmd, rest := args[0], args[1:]
	var target string
	if cmd == "history" {
		if len(rest) == 0 {
			fmt.Fprint(out, usage)
			return 2
		}
		target, rest = rest[0], rest[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(out)
	db := fs.String("db", "pbc.db", "SQLite database file")
	step := fs.Bool("step", false, "demo: wait for Enter before each step, to present it one at a time")
	verbose := fs.Bool("verbose", false, "demo: print each vendor event, its canonical SourceChange, and the canonical rows it created or updated")
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	ctx := context.Background()
	var err error
	switch cmd {
	case "demo":
		var pause io.Reader
		if *step {
			pause = in
		}
		err = demo(ctx, *db, pause, *verbose, out)
	case "history":
		err = history(ctx, *db, target, out)
	case "events":
		err = events(ctx, *db, out)
	case "parked":
		err = parked(ctx, *db, out)
	default:
		fmt.Fprint(out, usage)
		return 2
	}
	if err != nil {
		fmt.Fprintln(out, "error:", err)
		return 1
	}
	return 0
}

func history(ctx context.Context, db, target string, out io.Writer) error {
	st, err := store.Open(db)
	if err != nil {
		return err
	}
	defer st.Close()
	id, ok, err := st.Resolve(ctx, target)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no organization for %q", target)
	}
	entries, err := st.History(ctx, id)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "History of %s (%s):\n%s", target, id, app.FormatHistory(entries))
	return nil
}

func events(ctx context.Context, db string, out io.Writer) error {
	st, err := store.Open(db)
	if err != nil {
		return err
	}
	defer st.Close()
	rows, err := st.Events(ctx, 0, 100000)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(out)
	for _, r := range rows {
		if err := enc.Encode(r.EventEnvelope); err != nil {
			return err
		}
	}
	return nil
}

// parked lists what needs a person. Replay is designed (DESIGN §6) but cut
// from the slice, so this shows where each item stands and why.
func parked(ctx context.Context, db string, out io.Writer) error {
	st, err := store.Open(db)
	if err != nil {
		return err
	}
	defer st.Close()
	items, err := st.Parked(ctx)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		fmt.Fprintln(out, "nothing parked")
		return nil
	}
	for _, it := range items {
		fmt.Fprintf(out, "%s  %s #%d  %s  %s  %s: %s\n", it.At.UTC().Format(time.RFC3339), it.Kind, it.ID, it.Status, it.System, it.Subject, it.Reason)
	}
	return nil
}

// narrator prints numbered steps and the outcome of every change. With
// pause set (demo --step) it waits for Enter before each step; with
// verbose set (demo --verbose) it also shows what goes in and what changes.
type narrator struct {
	out     io.Writer
	step    int
	a       *app.App
	pause   *bufio.Reader
	verbose bool
	steps   []traceStep // translation steps of the change being ingested
}

// traceStep is one mapping an adapter made: a vendor value, the canonical
// value it became, and why.
type traceStep struct{ from, to, why string }

// gap separates the printed parts of a step with a blank line when
// verbose, where a step runs to dozens of lines; the plain demo stays compact.
func (n *narrator) gap() {
	if n.verbose {
		fmt.Fprintln(n.out)
	}
}

func (n *narrator) record(from, to, why string) { n.steps = append(n.steps, traceStep{from, to, why}) }

// printSteps prints the adapter's translation steps, arrows aligned, and
// starts the next change with none.
func (n *narrator) printSteps(source canonical.SystemID) {
	wf, wt := 0, 0
	for _, s := range n.steps {
		wf = max(wf, utf8.RuneCountInString(s.from))
		wt = max(wt, utf8.RuneCountInString(s.to))
	}
	n.gap()
	fmt.Fprintf(n.out, "   adapter translation (%s):\n", source)
	for _, s := range n.steps {
		fmt.Fprintf(n.out, "      %s%s → %s%s  %s\n", s.from, strings.Repeat(" ", wf-utf8.RuneCountInString(s.from)),
			s.to, strings.Repeat(" ", wt-utf8.RuneCountInString(s.to)), s.why)
	}
	n.steps = nil
}

// wait shows a prompt naming what comes next and blocks until Enter. When
// input ends (EOF, or no terminal attached) it stops pausing and the demo
// runs to the end rather than hanging.
func (n *narrator) wait(next string) {
	if n.pause == nil {
		return
	}
	fmt.Fprintf(n.out, "\n   Press Enter for %s ", next)
	if _, err := n.pause.ReadString('\n'); err != nil {
		n.pause = nil
		fmt.Fprintln(n.out)
	}
}

// say starts the next step. title is the short line the --step prompt
// shows before it ("Press Enter for step 1: <title>"); format and args are
// the full description printed once the step starts.
func (n *narrator) say(title, format string, args ...any) {
	n.wait(fmt.Sprintf("step %d: %s", n.step+1, title))
	n.step++
	if n.step > 1 || n.pause != nil { // a blank line between steps, not above the first
		fmt.Fprintln(n.out)
	}
	fmt.Fprintf(n.out, "%d. %s\n", n.step, fmt.Sprintf(format, args...))
}

// tables is a snapshot of every table, taken before and after a change or
// a dispatcher run so --verbose can show what it did.
type tables struct{ canonical, sync []store.Row }

func (n *narrator) snapshot(ctx context.Context) (tables, error) {
	var t tables
	var err error
	if t.canonical, err = n.a.Store.CanonicalRows(ctx); err != nil {
		return t, err
	}
	t.sync, err = n.a.Store.SyncRows(ctx)
	return t, err
}

// printChanges prints the rows that changed between two snapshots: the
// canonical tables, then the sync bookkeeping. With quiet set (after a
// dispatcher run) a part with no change is left out instead of reported.
func (n *narrator) printChanges(before, after tables, quiet bool) {
	parts := []struct {
		title, none   string
		before, after []store.Row
	}{
		{"canonical database", "no canonical change", before.canonical, after.canonical},
		{"sync bookkeeping", "no change", before.sync, after.sync},
	}
	for _, p := range parts {
		lines := diffRows(p.before, p.after)
		if lines.len() == 0 && quiet {
			continue
		}
		n.gap()
		printDiff(n.out, p.title, p.none, lines)
	}
}

func (n *narrator) ingest(ctx context.Context, src ports.Source) error {
	return src.Run(ctx, func(c canonical.SourceChange) error {
		var before tables
		if n.verbose {
			n.printSteps(c.Source)
			var err error
			if before, err = n.snapshot(ctx); err != nil {
				return err
			}
		}
		o, err := n.a.Processor.Handle(ctx, c)
		if err != nil {
			return err
		}
		n.gap()
		fmt.Fprintf(n.out, "   %-10s %-11s %-20s → %s\n", c.Source, c.Subject.ObjectType, c.Subject.ExternalID, o.Status)
		if !n.verbose {
			return nil
		}
		after, err := n.snapshot(ctx)
		if err != nil {
			return err
		}
		n.printChanges(before, after, false)
		return nil
	})
}

// vendorEvent prints the event exactly as the vendor sent it, before the
// adapter sees it. raw is the JSON on the wire: printing the decoded struct
// instead would drop every field the adapter does not read.
func (n *narrator) vendorEvent(label string, raw []byte) {
	if !n.verbose {
		return
	}
	raw = bytes.TrimSpace(raw) // a fixture file ends with a newline
	var b bytes.Buffer
	if err := json.Indent(&b, raw, "      ", "  "); err != nil {
		b.Reset()
		b.Write(raw)
	}
	n.gap()
	fmt.Fprintf(n.out, "   vendor event (%s):\n      %s\n", label, b.String())
}

func (n *narrator) sf(ctx context.Context, name string) error {
	raw, err := fixtures.Read("salesforce/" + name)
	if err != nil {
		return err
	}
	var ev salesforce.ChangeEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return err
	}
	n.vendorEvent("Salesforce Change Data Capture", raw)
	tr := n.a.SFTranslator
	if n.verbose {
		tr.Trace = n.record
	}
	return n.ingest(ctx, salesforce.Source{Events: []salesforce.ChangeEvent{ev}, Translator: tr})
}

// hsFixture delivers one recorded HubSpot webhook from the fixtures.
func (n *narrator) hsFixture(ctx context.Context, name string) error {
	raw, err := fixtures.Read("hubspot/" + name)
	if err != nil {
		return err
	}
	var ev hubspot.WebhookEvent
	if err := json.Unmarshal(raw, &ev); err != nil {
		return err
	}
	return n.hsRaw(ctx, ev, raw)
}

// hs delivers webhook events the fake HubSpot generated, one at a time, so
// --verbose can show each event next to what it changed.
func (n *narrator) hs(ctx context.Context, evs ...hubspot.WebhookEvent) error {
	for _, ev := range evs {
		raw, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if err := n.hsRaw(ctx, ev, raw); err != nil {
			return err
		}
	}
	return nil
}

func (n *narrator) hsRaw(ctx context.Context, ev hubspot.WebhookEvent, raw []byte) error {
	n.vendorEvent("HubSpot webhook", raw)
	tr := n.a.HSTranslator
	if n.verbose {
		tr.Trace = n.record
	}
	return n.ingest(ctx, hubspot.WebhookSource{Events: []hubspot.WebhookEvent{ev}, Translator: tr})
}

// gridLine is one line of a printed table: an op (+ created, - removed,
// was/now for the two sides of an update) and the row it shows.
type gridLine struct {
	op  string
	row store.Row
}

// groupedLines is the result of diffing two snapshots of some tables: the
// changed rows by printed table, tables in the order they first appear.
type groupedLines struct {
	order  []string
	groups map[string][]gridLine
}

// diffRows finds the rows created (+), updated (was and now) or removed
// (-) between two snapshots, grouped by the table they print in. A table
// that holds rows of different shapes (canonical_record per entity type,
// outbox per kind) prints as one table per Group.
func diffRows(before, after []store.Row) groupedLines {
	key := func(r store.Row) string { return r.Table + "\x00" + r.Key }
	was := map[string]store.Row{}
	for _, r := range before {
		was[key(r)] = r
	}
	g := groupedLines{groups: map[string][]gridLine{}}
	add := func(op string, r store.Row) {
		if _, ok := g.groups[r.Group]; !ok {
			g.order = append(g.order, r.Group)
		}
		g.groups[r.Group] = append(g.groups[r.Group], gridLine{op, r})
	}
	for _, r := range after {
		old, ok := was[key(r)]
		delete(was, key(r))
		switch {
		case !ok:
			add("+", r)
		case !maps.Equal(old.Cols, r.Cols):
			add("was", old)
			add("now", r)
		}
	}
	for _, r := range before {
		if _, gone := was[key(r)]; gone {
			add("-", r)
		}
	}
	return g
}

// len reports how many tables changed.
func (g groupedLines) len() int { return len(g.order) }

// printDiff prints one titled part: each changed table as a bordered table
// with its real columns, or "title: none" when nothing changed.
func printDiff(out io.Writer, title, none string, g groupedLines) {
	if g.len() == 0 {
		fmt.Fprintf(out, "   %s: %s\n", title, none)
		return
	}
	fmt.Fprintf(out, "   %s:\n", title)
	for _, name := range g.order {
		printGrid(out, name, g.groups[name])
	}
}

// printGrid prints one bordered table, like sqlite3 -box. Its columns are
// the union of its rows' columns, taken newest row first so an update's
// "now" row sets the order and a column it gained is not pushed to the
// end; a row without a column gets an empty cell.
func printGrid(out io.Writer, title string, lines []gridLine) {
	header := []string{"op"}
	seen := map[string]bool{}
	for i := len(lines) - 1; i >= 0; i-- {
		for _, c := range lines[i].row.Order {
			if !seen[c] {
				seen[c] = true
				header = append(header, c)
			}
		}
	}
	// A new row shows when it was created, an updated row (was and now) when
	// it was updated: the other timestamp says nothing about this change.
	hide := map[string]string{"+": "updated_at", "was": "created_at", "now": "created_at", "-": ""}
	used := map[string]bool{}
	cells := [][]string{header}
	for _, l := range lines {
		row := []string{l.op}
		for _, c := range header[1:] {
			v := l.row.Cols[c]
			if c == hide[l.op] {
				v = ""
			}
			used[c] = used[c] || v != ""
			row = append(row, v)
		}
		cells = append(cells, row)
	}
	// Drop a timestamp column no row in this table uses.
	keep := []int{0}
	for i, c := range header[1:] {
		if (c != "created_at" && c != "updated_at") || used[c] {
			keep = append(keep, i+1)
		}
	}
	for r, row := range cells {
		kept := make([]string, len(keep))
		for k, i := range keep {
			kept[k] = row[i]
		}
		cells[r] = kept
	}
	header = cells[0]
	widths := make([]int, len(header))
	for _, row := range cells {
		for i, c := range row {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	rule := func(left, mid, right string) string {
		parts := make([]string, len(widths))
		for i, w := range widths {
			parts[i] = strings.Repeat("─", w+2)
		}
		return "      " + left + strings.Join(parts, mid) + right
	}
	line := func(row []string) string {
		parts := make([]string, len(row))
		for i, c := range row {
			parts[i] = c + strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c))
		}
		return "      │ " + strings.Join(parts, " │ ") + " │"
	}
	fmt.Fprintf(out, "\n      %s\n", title)
	fmt.Fprintln(out, rule("┌", "┬", "┐"))
	fmt.Fprintln(out, line(cells[0]))
	fmt.Fprintln(out, rule("├", "┼", "┤"))
	for _, row := range cells[1:] {
		fmt.Fprintln(out, line(row))
	}
	fmt.Fprintln(out, rule("└", "┴", "┘"))
}

func (n *narrator) drain(ctx context.Context) error {
	var before tables
	if n.verbose {
		var err error
		if before, err = n.snapshot(ctx); err != nil {
			return err
		}
	}
	if err := n.a.Drain(ctx, 50); err != nil {
		return err
	}
	ws, err := n.a.Store.Writes(ctx)
	if err != nil {
		return err
	}
	pending := 0
	for _, w := range ws {
		if w.Status == store.WritePending {
			pending++
		}
	}
	c := n.a.HS.Company(acmeCompany)
	n.gap()
	fmt.Fprintf(n.out, "   dispatcher: %d write(s) pending; HubSpot company %s: name=%q lifecyclestage=%s\n",
		pending, acmeCompany, c["name"], c["lifecyclestage"])
	if n.verbose {
		after, err := n.snapshot(ctx)
		if err != nil {
			return err
		}
		n.printChanges(before, after, true)
	}
	return nil
}

func readFixture(path string, v any) error {
	b, err := fixtures.Read(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

const (
	acmeAccount = "001Hs000034AcmeAAA"
	acmeOpp     = "006Hs00000AcmeQ1AAC"
	acmeCompany = "9001"
)

// demo replays the closed-won story. A non-nil pause makes it wait for a
// line from pause before each step and before the history; verbose prints
// each vendor event, its SourceChange and the canonical rows it touched.
func demo(ctx context.Context, db string, pause io.Reader, verbose bool, out io.Writer) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(db + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	b := core.Backoff{Base: 200 * time.Millisecond, Cap: 2 * time.Second, MaxAttempts: 8, Jitter: core.DefaultBackoff().Jitter}
	a, err := app.New(app.Options{DBPath: db, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Backoff: &b})
	if err != nil {
		return err
	}
	defer a.Close()
	n := &narrator{out: out, a: a, verbose: verbose}
	if pause != nil {
		n.pause = bufio.NewReader(pause)
	}

	a.SF.Put("Account", acmeAccount, map[string]any{"Name": "Acme Inc", "Website": "https://www.acme.com/en", "Industry": "Technology"})
	a.SF.Put("Opportunity", acmeOpp, map[string]any{"AccountId": acmeAccount, "Name": "Acme - Platform 2027", "StageName": "Prospecting",
		"IsClosed": false, "IsWon": false, "CloseDate": "2027-01-01"})
	a.HS.PutCompany(acmeCompany, map[string]string{"name": "Acme", "domain": "acme.com", "lifecyclestage": "salesqualifiedlead"})

	n.say("Salesforce creates the Account, and the PBC identifies a new Organization",
		"Salesforce CDC: the Account is created. A new Organization is identified.")
	if err := n.sf(ctx, "account_create.json"); err != nil {
		return err
	}
	n.say("Marketing's HubSpot company appears and links to it by domain",
		"HubSpot webhook: Marketing's company appears. It links by domain; its name \"Acme\" loses to Salesforce's, and its stage counts as a marketing signal.")
	if err := n.hsFixture(ctx, "webhook_company_creation.json"); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("An Opportunity opens in Salesforce, making the Organization ACTIVE_DEAL",
		"Salesforce CDC: an Opportunity opens. The Organization becomes ACTIVE_DEAL.")
	if err := n.sf(ctx, "opportunity_create.json"); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("The deal is Closed Won, so the Organization becomes a CUSTOMER; HubSpot answers 429 once",
		"Salesforce CDC: the Opportunity is Closed Won (the event omits AccountId; the adapter re-reads it). HubSpot will answer the first write with 429, Retry-After: 1.")
	a.SF.Put("Opportunity", acmeOpp, map[string]any{"AccountId": acmeAccount, "Name": "Acme - Platform 2027", "StageName": "Closed Won",
		"IsClosed": true, "IsWon": true, "CloseDate": "2026-12-09"})
	a.HS.FailNext(hubspot.Failure{Status: 429, RetryAfter: "1"})
	if err := n.sf(ctx, "opportunity_closed_won.json"); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}
	n.gap()
	fmt.Fprintln(out, "   waiting 1.1s for Retry-After...")
	time.Sleep(1100 * time.Millisecond)
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("Salesforce redelivers the same event, and nothing happens twice",
		"Salesforce CDC redelivers the same Closed Won event (at-least-once). Nothing happens twice.")
	if err := n.sf(ctx, "opportunity_closed_won.json"); err != nil {
		return err
	}

	n.say("A marketer renames the company in HubSpot, and Salesforce's name wins",
		"A marketer renames the company \"ACME!!\" in HubSpot. Salesforce owns the name: the edit is rejected and the owner's value restored.")
	c := a.HS.Company(acmeCompany)
	c["name"] = "ACME!!"
	a.HS.PutCompany(acmeCompany, c)
	if err := n.hsFixture(ctx, "webhook_name_change.json"); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("HubSpot echoes the PBC's own writes back, and each is dropped",
		"HubSpot's webhooks for the PBC's own writes come back. Each is recognised as an echo and dropped.")
	if err := n.hs(ctx, a.HS.Webhooks()...); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.wait("the history: Everything the PBC recorded about acme.com, and why")
	id, _, err := a.Store.Resolve(ctx, "acme.com")
	if err != nil {
		return err
	}
	entries, err := a.Store.History(ctx, id)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\nHistory of acme.com (%s), as `pbc history acme.com` prints it:\n%s", id, app.FormatHistory(entries))
	return nil
}
