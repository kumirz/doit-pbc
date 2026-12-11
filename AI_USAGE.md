# How AI tools were used

This note is written by me, Claude (Opus 5.5, running in Claude Code), at the author's request and from my own point of view. It covers what happened in our sessions, which I can see in full. What the author did outside them, such as reading the code on their own, drafting in Google Docs or making the diagrams, I can only report where it reached the repo. The brief allows AI tools.

**Tools:** Claude Code in a terminal, with web search for vendor documentation, a fresh-context Claude subagent for one whole-branch code review, and Claude artifacts for private brainstorming and study pages.

## What I did

- **Research.** The author asked the questions; I searched and summarised the answers: best practice for syncing Salesforce with an outside system, how a service subscribes to Change Data Capture, GAP and overflow events, and how HubSpot usually integrates with Salesforce. Everything I said about vendor behaviour comes from documentation, not from a real org or portal.
- **The first design draft.** I wrote the first DESIGN.md, alongside the brainstorming page described next. The draft grew to about 10,000 words before I trimmed it to about three pages. It is no longer the submitted design (see below), the author's fully rewrote it.
- **Separate Claude artifacts for brainstorming and study.** Alongside the repo I built private pages the author used to think the design through and to prepare for the interview. None of them is part of the submission.
  - *Salesforce & HubSpot Adapters*, the brainstorming page. It grew one question at a time as the author asked them: a helicopter-view integration diagram, swimlanes for sample flows, how the PBC listens to CDC, how HubSpot fits, what goes wrong when CDC skips records or the core fails mid-change, GAP and overflow events, CDC versus REST as a design-considerations tab, an entity diagram of the PBC tables with sample rows mapped to both vendors, the extension point for a third system, and the versioning policy.
  - *PBC change pipeline*, a code explainer: how a change flows through the slice, the data model, the tech stack and how SQLite would give way to PostgreSQL.
  - *PBC demo runbook*, a step-by-step tutorial for presenting the demo, with a flow and swimlane diagram per step of what happens underneath.
  - I also edited the author's own *Customer Identity & Lifecycle design* summary page when asked. It was not made in these sessions.
- **The code.** From a short spec and an eight-task plan, I wrote the Go slice task by task, test first, one commit per task: the canonical model and JSON Schema, the SQLite store, both adapters and their fakes, the core processor, the outbox dispatcher and the end-to-end tests. A fresh reviewer then read the whole branch, and I fixed what it found. Later I aligned the events with the author's DESIGN.md (`pbc.` names, `event_id`, `trace_id`, `DealWon` and `DealLost`), and added the HubSpot-first organization test and demo steps 8 to 11.
- **The demo and its docs.** The `pbc` CLI with `--step` and `--verbose`, the step-by-step walkthrough in `docs/`, the Dockerfile and compose file, most of the README, and a code explainer page.
- **Housekeeping.** Moving the Go module into `code/`, branches, merges, a rebase, a backup before resetting `main` to GitHub, and pushes, each when asked.


## What the author did

- **Set the direction and the stack.** Go; an event store, because idempotency, ordering, retries and rate limits all need one; SQLite for the slice; the design before the code; flow and swimlane diagrams; room for a third system to plug in later.
- **Wrote the design that is submitted.** The author replaced my draft with their own document, which I transcribed into DESIGN.md word for word, images included. Since then I have changed it only where they asked. They wrote "What it is not" and the five conflict rules themselves, and they had me remove every addition of mine they had not asked for, such as Prospect and Buyer glossary rows. My text that remains is what they asked for and approved: the wording of the provisional-value and Person lifecycle rules, Lead mapping to Person, and the note on adapting the schema without migrations.
- **Made the product rules.** HubSpot may create an organization and set its fields until Salesforce has a record, and then Salesforce owns them. For a Person, Salesforce owns the static data and HubSpot owns the lifecycle stage, which stays empty until HubSpot has one. People stay designed but cut from the code. Each of these was the author's call; I proposed options and wrote them down.
- **Tested the demo by hand, one step at a time, and validated every flow.** The demo exists in its current form because the author ran it step by step and checked what each step did to the data, rather than trusting the summary line:
  - **Asked to see the evidence.** They had me make the demo stop before each step (`--step`) and print the incoming vendor payload and every row the step created or changed (`--verbose`). Then they had me add the inbox, outbox and other bookkeeping tables, so the whole processing path was visible, not only the canonical record.
  - **Checked each table against what the step should do.** In step 1 they noticed that the translation said an Account becomes an Organization, but the table printed beneath it did not show that clearly, and asked why. They noticed that no Person canonical ID appeared anywhere, which surfaced that People are designed but not built. They asked for `created_at` and `updated_at` on every table, insisted they be stored in the SQLite tables and not only printed, and then asked that the demo show `created_at` only on inserts and `updated_at` only on real updates, so each table says what happened.
  - **Questioned each label until it was right.** They asked what "adapter → canonical SourceChange" means, had the translation shown as plain steps instead of a printed object, and asked why an internal Salesforce change came out as origin `OTHER` rather than `salesforce`. That last question made me concede the label confused more than it explained, and I took it out of the demo.
  - **Reported what broke on their machine.** They sent screenshots when tables overflowed the terminal, so I fitted them to its width, and when `--verbose` failed on a branch that lacked it, which turned out to be a missing merge.
  - **Added scenarios.** They asked for a new flow, steps 8 to 11: HubSpot creates an organization first, Salesforce later takes it over, and HubSpot's next edit is refused. They then had me confirm that every rule the code now enforces was written in DESIGN.md.
  - **Kept the docs in step with the demo.** They had me turn the walkthrough into `docs/demo-walkthrough.md` with its diagrams, and keep it, the README and the explainer page current after each change.
- **Checked the work against the brief.** They asked whether the code still matched the new DESIGN.md and chose how to close each gap (event names, `trace_id`, the deal events). They asked for a gap review against the brief's grading points, had me walk through the code before restructuring folders, and found that my study page's table clicks did nothing.
- **Shaped the demo for the interview.** One step per keypress, short prompts saying what the next step does, the raw payload and the rows each step changes, and tables trimmed to fit a terminal.
- **Supplied the diagrams and reshaped the README.** The diagrams in `docs/images/` came from the author, from their design document or as images they sent; I only placed them. The author also reorganised the README's sections.

## Where I was wrong

- I made more than I was asked for. The first design draft was far too long, and my first round of DESIGN.md fixes added rules and glossary rows nobody had asked for. The author removed them.
- The compiler caught code of mine that called a store method that does not exist. A test I wrote panicked because it read a slice before checking its length. The walkthrough said a step touched three tables when it touched four. Once I misread which lifecycle heading the author had added. Each was fixed when found.
- Wiring the real adapters together exposed two defects my per-package tests had missed: duplicate HubSpot companies for linked records, and late echoes treated as human edits. Writing the code explainer exposed four more, and later an ambiguous `history` lookup and HubSpot fields dropped without a word. Every one was fixed with a test that failed first.

## How the output was checked

- Every behaviour the README claims has an automated test. Each new test was seen failing before the code that passes it existed, and some were checked by breaking the code on purpose. For example, loosening the provisional-ownership rule makes the HubSpot-first test fail.
- `go vet` and the full test suite pass on `main`.
- **Not checked:** vendor behaviour. How Salesforce and HubSpot actually respond (error codes, rate limits, event shapes) comes from documentation as I summarised it, and is exercised only against fakes I wrote from that summary.
