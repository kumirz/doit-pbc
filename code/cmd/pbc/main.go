// Command pbc runs the Customer Identity & Lifecycle slice.
//
//	pbc demo    [--db pbc.db] [--step]        replay the closed-won story against fake vendors;
//	                                          --step waits for Enter before each step
//	pbc history <org-id|domain> [--db pbc.db] why a record is the way it is
//	pbc events  [--db pbc.db]                 the published event feed, one JSON envelope per line
//	pbc parked  [--db pbc.db]                 everything waiting for a person: parked changes, parked and dead-lettered writes
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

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
  pbc demo    [--db pbc.db] [--step]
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
		err = demo(ctx, *db, pause, out)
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
// pause set (demo --step) it waits for Enter before each step.
type narrator struct {
	out   io.Writer
	step  int
	a     *app.App
	pause *bufio.Reader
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

func (n *narrator) say(format string, args ...any) {
	n.wait(fmt.Sprintf("step %d", n.step+1))
	n.step++
	fmt.Fprintf(n.out, "\n%d. %s\n", n.step, fmt.Sprintf(format, args...))
}

func (n *narrator) ingest(ctx context.Context, src ports.Source) error {
	return src.Run(ctx, func(c canonical.SourceChange) error {
		o, err := n.a.Processor.Handle(ctx, c)
		if err != nil {
			return err
		}
		fmt.Fprintf(n.out, "   %-10s %-11s %-20s → %s\n", c.Source, c.Subject.ObjectType, c.Subject.ExternalID, o.Status)
		return nil
	})
}

func (n *narrator) sf(ctx context.Context, name string) error {
	var ev salesforce.ChangeEvent
	if err := readFixture("salesforce/"+name, &ev); err != nil {
		return err
	}
	return n.ingest(ctx, salesforce.Source{Events: []salesforce.ChangeEvent{ev}, Translator: n.a.SFTranslator})
}

func (n *narrator) hs(ctx context.Context, evs ...hubspot.WebhookEvent) error {
	return n.ingest(ctx, hubspot.WebhookSource{Events: evs, Translator: n.a.HSTranslator})
}

func (n *narrator) drain(ctx context.Context) error {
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
	fmt.Fprintf(n.out, "   dispatcher: %d write(s) pending; HubSpot company %s: name=%q lifecyclestage=%s\n",
		pending, acmeCompany, c["name"], c["lifecyclestage"])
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
// line from pause before each step and before the history.
func demo(ctx context.Context, db string, pause io.Reader, out io.Writer) error {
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
	n := &narrator{out: out, a: a}
	if pause != nil {
		n.pause = bufio.NewReader(pause)
	}

	a.SF.Put("Account", acmeAccount, map[string]any{"Name": "Acme Inc", "Website": "https://www.acme.com/en", "Industry": "Technology"})
	a.SF.Put("Opportunity", acmeOpp, map[string]any{"AccountId": acmeAccount, "Name": "Acme - Platform 2027", "StageName": "Prospecting",
		"IsClosed": false, "IsWon": false, "CloseDate": "2027-01-01"})
	a.HS.PutCompany(acmeCompany, map[string]string{"name": "Acme", "domain": "acme.com", "lifecyclestage": "salesqualifiedlead"})
	fmt.Fprintf(out, "Fake Salesforce org: Account %s \"Acme Inc\" (www.acme.com), Opportunity %s at Prospecting.\n", acmeAccount, acmeOpp)
	fmt.Fprintf(out, "Fake HubSpot portal: company %s \"Acme\" (acme.com), lifecyclestage salesqualifiedlead.\n", acmeCompany)

	n.say("Salesforce CDC: the Account is created. A new Organization is identified.")
	if err := n.sf(ctx, "account_create.json"); err != nil {
		return err
	}
	n.say("HubSpot webhook: Marketing's company appears. It links by domain; its name \"Acme\" loses to Salesforce's, and its stage counts as a marketing signal.")
	var created hubspot.WebhookEvent
	if err := readFixture("hubspot/webhook_company_creation.json", &created); err != nil {
		return err
	}
	if err := n.hs(ctx, created); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("Salesforce CDC: an Opportunity opens. The Organization becomes ACTIVE_DEAL.")
	if err := n.sf(ctx, "opportunity_create.json"); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("Salesforce CDC: the Opportunity is Closed Won (the event omits AccountId; the adapter re-reads it). HubSpot will answer the first write with 429, Retry-After: 1.")
	a.SF.Put("Opportunity", acmeOpp, map[string]any{"AccountId": acmeAccount, "Name": "Acme - Platform 2027", "StageName": "Closed Won",
		"IsClosed": true, "IsWon": true, "CloseDate": "2026-12-09"})
	a.HS.FailNext(hubspot.Failure{Status: 429, RetryAfter: "1"})
	if err := n.sf(ctx, "opportunity_closed_won.json"); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}
	fmt.Fprintln(out, "   waiting 1.1s for Retry-After...")
	time.Sleep(1100 * time.Millisecond)
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("Salesforce CDC redelivers the same Closed Won event (at-least-once). Nothing happens twice.")
	if err := n.sf(ctx, "opportunity_closed_won.json"); err != nil {
		return err
	}

	n.say("A marketer renames the company \"ACME!!\" in HubSpot. Salesforce owns the name: the edit is rejected and the owner's value restored.")
	c := a.HS.Company(acmeCompany)
	c["name"] = "ACME!!"
	a.HS.PutCompany(acmeCompany, c)
	var rename hubspot.WebhookEvent
	if err := readFixture("hubspot/webhook_name_change.json", &rename); err != nil {
		return err
	}
	if err := n.hs(ctx, rename); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.say("HubSpot's webhooks for the PBC's own writes come back. Each is recognised as an echo and dropped.")
	if err := n.hs(ctx, a.HS.Webhooks()...); err != nil {
		return err
	}
	if err := n.drain(ctx); err != nil {
		return err
	}

	n.wait("the history")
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
