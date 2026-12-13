// Command pbc runs the Customer Identity & Lifecycle slice.
//
//	pbc demo    [--db pbc.db] [--step] [--verbose] [--width N]
//	                                          replay the closed-won story against fake vendors;
//	                                          --step waits for Enter before each step;
//	                                          --verbose prints each vendor event, how the adapter
//	                                          translated it, and every table row it touched;
//	                                          --width wraps those tables to N columns (default:
//	                                          the terminal's width; 0 never wraps)
//	pbc history <org-id|domain> [--db pbc.db] why a record is the way it is
//	pbc events  [--db pbc.db]                 the published event feed, one JSON envelope per line
//	pbc parked  [--db pbc.db]                 everything waiting for a person: parked changes, parked and dead-lettered
//	                                          writes, and open identity conflicts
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
  pbc demo    [--db pbc.db] [--step] [--verbose] [--width N]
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
	verbose := fs.Bool("verbose", false, "demo: print each vendor event, how the adapter translated it, and every table row it created or updated")
	width := fs.Int("width", -1, "demo --verbose: wrap tables to this many columns (default: the terminal's width; 0 never wraps)")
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
		err = demo(ctx, *db, pause, *verbose, *width, out)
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
// from the slice, so this shows where each item stands and why. An open
// identity conflict follows the parked changes: it says what a person has
// to decide for the change parked as PARKED_AMBIGUOUS_MATCH.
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
	conflicts, err := st.OpenConflicts(ctx)
	if err != nil {
		return err
	}
	if len(items) == 0 && len(conflicts) == 0 {
		fmt.Fprintln(out, "nothing parked")
		return nil
	}
	for _, it := range items {
		fmt.Fprintf(out, "%s  %s #%d  %s  %s  %s: %s\n", it.At.UTC().Format(time.RFC3339), it.Kind, it.ID, it.Status, it.System, it.Subject, it.Reason)
	}
	for _, c := range conflicts {
		fmt.Fprintf(out, "%s  conflict %s  OPEN  %s: %s %s matches %s; decide which organization it is, or that it is a new one\n",
			c.OpenedAt.UTC().Format(time.RFC3339), c.ID, store.SubjectKey(c.Subject), c.KeyType, c.KeyValue, strings.Join(c.Candidates, ", "))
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
	// width is how many columns the --verbose tables may use: 0 means no
	// limit, -1 the terminal's width, read each time tables are printed (a
	// container's terminal is sized just after the program starts, and a
	// presenter may resize the window between steps).
	width int
	steps []traceStep // translation steps of the change being ingested
	// company is the HubSpot company the dispatcher line reports on: Acme's,
	// then Globex's once the demo turns to it.
	company string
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
		width := n.width
		if width < 0 {
			width = terminalWidth(n.out)
		}
		printDiff(n.out, p.title, p.none, lines, width)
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
func printDiff(out io.Writer, title, none string, g groupedLines, width int) {
	if g.len() == 0 {
		fmt.Fprintf(out, "   %s: %s\n", title, none)
		return
	}
	fmt.Fprintf(out, "   %s:\n", title)
	for _, name := range g.order {
		printGrid(out, name, g.groups[name], width)
	}
}

// printGrid prints one bordered table, like sqlite3 -box. Its columns are
// the union of its rows' columns, taken newest row first so an update's
// "now" row sets the order and a column it gained is not pushed to the
// end; a row without a column gets an empty cell.
func printGrid(out io.Writer, title string, lines []gridLine, width int) {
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
	for _, row := range cells[1:] {
		for i, c := range row {
			row[i] = trimCell(c)
		}
	}
	widths := make([]int, len(cells[0]))
	for _, row := range cells {
		for i, c := range row {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	for i, cols := range bands(widths, width) {
		name := title
		if i > 0 {
			name += " (continued)"
		}
		printBand(out, name, cells, widths, cols)
	}
}

// maxCell is the most characters a table cell shows. It fits a canonical
// id (org_ or deal_ and a 26-character ULID) whole, so ids can be matched
// across tables; longer values (vendor event ids, JSON) are cut.
const maxCell = 32

// trimCell cuts a value longer than maxCell, keeping its start and its end
// around "…": ids and keys differ at both ends, so both are worth keeping.
func trimCell(s string) string {
	r := []rune(s)
	if len(r) <= maxCell {
		return s
	}
	head := (maxCell - 1) / 2
	tail := maxCell - 1 - head
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}

// bands splits a table's columns into groups that each fit width when
// printed. Every group starts with columns 0 and 1 (op and the row's key),
// so a continuation can be read against the first table. width 0, or a
// table that already fits, gives one group with every column.
func bands(widths []int, width int) [][]int {
	printed := func(cols []int) int {
		n := len(indent) + 1
		for _, c := range cols {
			n += widths[c] + 3
		}
		return n
	}
	all := make([]int, len(widths))
	for i := range all {
		all[i] = i
	}
	if width <= 0 || len(widths) <= 2 || printed(all) <= width {
		return [][]int{all}
	}
	var groups [][]int
	cur := []int{0, 1}
	for c := 2; c < len(widths); c++ {
		if len(cur) > 2 && printed(append(cur[:len(cur):len(cur)], c)) > width {
			groups = append(groups, cur)
			cur = []int{0, 1}
		}
		cur = append(cur, c)
	}
	return append(groups, cur)
}

// indent is how far tables sit in from the left edge.
const indent = "      "

// printBand prints one bordered table: the given columns of cells, whose
// first row is the header.
func printBand(out io.Writer, title string, cells [][]string, widths, cols []int) {
	rule := func(left, mid, right string) string {
		parts := make([]string, len(cols))
		for i, c := range cols {
			parts[i] = strings.Repeat("─", widths[c]+2)
		}
		return indent + left + strings.Join(parts, mid) + right
	}
	line := func(row []string) string {
		parts := make([]string, len(cols))
		for i, c := range cols {
			parts[i] = row[c] + strings.Repeat(" ", widths[c]-utf8.RuneCountInString(row[c]))
		}
		return indent + "│ " + strings.Join(parts, " │ ") + " │"
	}
	fmt.Fprintf(out, "\n%s%s\n", indent, title)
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
	c := n.a.HS.Company(n.company)
	n.gap()
	fmt.Fprintf(n.out, "   dispatcher: %d write(s) pending; HubSpot company %s: name=%q lifecyclestage=%s\n",
		pending, n.company, c["name"], c["lifecyclestage"])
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

	globexAccount = "001Hs000034GlobAAA"
	globexCompany = "9002"
	// holdingsAccount is a second Account on acme.com (step 12).
	holdingsAccount = "001Hs000034HoldAAA"
)

// demo replays the closed-won story. A non-nil pause makes it wait for a
// line from pause before each step and before the history; verbose prints
// each vendor event, its SourceChange and the canonical rows it touched.
func demo(ctx context.Context, db string, pause io.Reader, verbose bool, width int, out io.Writer) error {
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
	n := &narrator{out: out, a: a, verbose: verbose, width: width, company: acmeCompany}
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

	if err := globexStory(ctx, n); err != nil {
		return err
	}

	n.company = acmeCompany
	n.say("Sales creates a second Account on acme.com, and the PBC parks it for a person instead of guessing",
		"Salesforce CDC: Sales creates \"Acme Holdings\" (acme.com). Acme's Organization already has a Salesforce Account, so the domain cannot say which Organization this is. Nothing is merged or created: the change is parked, an identity conflict is opened and announced, and `pbc parked` lists both for a person.")
	a.SF.Put("Account", holdingsAccount, map[string]any{"Name": "Acme Holdings", "Website": "https://acme.com"})
	if err := n.sf(ctx, "account_duplicate_create.json"); err != nil {
		return err
	}

	n.wait("the history: Everything the PBC recorded about acme.com and globex.com, and why")
	for _, domain := range []string{"acme.com", "globex.com"} {
		id, _, err := a.Store.Resolve(ctx, domain)
		if err != nil {
			return err
		}
		entries, err := a.Store.History(ctx, id)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "\nHistory of %s (%s), as `pbc history %s` prints it:\n%s", domain, id, domain, app.FormatHistory(entries))
	}
	return nil
}

// globexStory is steps 8 to 11: Marketing creates a company in HubSpot
// before Sales has an Account for it. While Salesforce has no record, the
// fields it owns take HubSpot's values, provisionally, and nothing is
// written to Salesforce. Once an Account links, Salesforce's values replace
// them and HubSpot's later edits are rejected (core/ownership.go).
func globexStory(ctx context.Context, n *narrator) error {
	a := n.a
	n.company = globexCompany
	n.say("Marketing creates a company in HubSpot that Sales has never seen, and HubSpot's values are accepted",
		"HubSpot webhook: Marketing creates \"Globex\" (globex.com). No Salesforce Account matches, so a new Organization is identified with HubSpot's values, accepted as provisional. Nothing is written to Salesforce.")
	a.HS.PutCompany(globexCompany, map[string]string{"name": "Globex", "domain": "globex.com", "lifecyclestage": "lead"})
	if err := n.hsFixture(ctx, "webhook_globex_company_creation.json"); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("A marketer renames it in HubSpot, and the rename is accepted while Salesforce has no record",
		"A marketer renames it \"Globex Industries\" in HubSpot. Salesforce still has no Account, so HubSpot may change the name: accepted, still provisional.")
	if err := n.renameInHubSpot(ctx, globexCompany, "Globex Industries", "webhook_globex_name_change.json"); err != nil {
		return err
	}

	n.say("Sales creates the Account in Salesforce, which takes the name over and writes it to HubSpot",
		"Salesforce CDC: Sales creates the Account \"Globex Corporation\" (globex.com). It links by domain, Salesforce's values replace the provisional ones, and the name is written back to HubSpot.")
	a.SF.Put("Account", globexAccount, map[string]any{"Name": "Globex Corporation", "Website": "https://globex.com"})
	if err := n.sf(ctx, "globex_account_create.json"); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("The marketer renames it again, and now Salesforce's name wins",
		"A marketer renames it \"Globex!!\" in HubSpot. Salesforce has the Account now and owns the name: the edit is rejected and Salesforce's value restored.")
	return n.renameInHubSpot(ctx, globexCompany, "Globex!!", "webhook_globex_name_change_after_salesforce.json")
}

// renameInHubSpot is a marketer editing a company's name in HubSpot, then
// HubSpot's webhook for that edit and the dispatcher's turn.
func (n *narrator) renameInHubSpot(ctx context.Context, company, name, fixture string) error {
	c := n.a.HS.Company(company)
	c["name"] = name
	n.a.HS.PutCompany(company, c)
	if err := n.hsFixture(ctx, fixture); err != nil {
		return err
	}
	return n.drain(ctx)
}
