# Customer Identity & Lifecycle PBC

## Layout

| Path | What |
|---|---|
| [`DESIGN.md`](DESIGN.md) | Part A, the design |
| [`code/`](code) | Part B, Source code and tests, see [demo walkthrough](docs/demo-walkthrough.md) for guideline |
| [`code/schema/canonical/v1/`](code/schema/canonical/v1) | Part B, The canonical schema in machine-readable form (JSON Schema) |
| [`README.md`](README.md)  | Part C, How to run it and run the test, what I built, what I stubbed, and what I cut for time |
| [`AI_USAGE.md`](AI_USAGE.md) | Part C, An honest note on how I used AI tools.|
| [`Dockerfile`](Dockerfile), [`compose.yml`](compose.yml) | Build and run the slice without Go installed |

## Reference Architecture 
![The PBC between Salesforce and HubSpot: each vendor talks only to its adapter, the core matches identity, applies ownership and derives the lifecycle in one transaction, and consuming teams read an API and event feed. There is no direct vendor-to-vendor sync.](docs/images/pbc-architecture.png)
## Tech stack

| Layer | What the demo uses |
| --- | --- |
| Language | Go 1.24, standard library first (`net/http`, `log/slog`) |
| Storage | SQLite through `modernc.org/sqlite`, one file, `pbc.db` |
| Canonical IDs | ULIDs (`oklog/ulid`): `org_…`, `per_…`, `deal_…` |
| Contracts | JSON Schema 2020-12 in [`code/schema/canonical/v1/`](code/schema/canonical/v1) |
| Vendors | In-process fakes: an in-memory Salesforce org, and HubSpot's CRM v3 API served over real HTTP (`httptest`), so status codes, `Retry-After` and timeouts behave as they would in production. Events are recorded payloads in `code/fixtures/` |
| Demo | The `pbc` CLI: `demo` (`--step`, `--verbose`, `--width`), `history`, `events`, `parked` |
| Tests | `go test`: unit tests, end-to-end tests in `code/e2e/`, and the race detector |
| Packaging | Docker multi-stage build: `golang:1.24` to build and test, `gcr.io/distroless/static-debian12:nonroot` to run (21 MB); `compose.yml` adds a `pbc-data` volume and a `test` profile |

The production design (DESIGN.md) swaps SQLite for PostgreSQL; the code reaches the database only through `code/store/`.

## Run it

The same commands work two ways. Pick one.

**With Go 1.24**, from `code/`:

```sh
cd code
go test ./...                       # every package, about 3 seconds
go test -v ./e2e                    # the end-to-end suite, test by test
go run ./cmd/pbc demo               # replays the closed-won story and a HubSpot-first one, then prints both histories
go run ./cmd/pbc demo --step --verbose             # both: one step at a time, with its data (the way to present it)
go run ./cmd/pbc demo --verbose --width 0 | less -S # tables unwrapped, to scroll sideways
```

**With Docker only**, from the repo root, line for line the same:

```sh
docker compose run --rm test                         # go test ./...
docker compose run --rm test go test -v ./e2e        # go test -v ./e2e
docker compose run --rm pbc demo                     # go run ./cmd/pbc demo  (docker compose up does the same)
docker compose run --rm pbc demo --step --verbose    # go run ./cmd/pbc demo --step --verbose
docker compose run --rm -T pbc demo --verbose --width 0 | less -S   # go run ./cmd/pbc demo --verbose --width 0 | less -S
```

## Demo walkthrough

[`docs/demo-walkthrough.md`](docs/demo-walkthrough.md) follows each of the demo's eleven steps underneath. It opens with one diagram of the pipeline every step goes through and a grid of how far each step got. For every step it has:

- a swimlane (sequence) diagram of Salesforce, adapters, core, SQLite, dispatcher and HubSpot, with the core's one transaction shaded;
- a stage-by-stage table linking to the exact lines of code;
- the rows the step leaves in SQLite, and which of them to point at in `demo --verbose`.

Read it alongside `pbc demo` to see why each outcome (`APPLIED`, `DUPLICATE`, `REJECTED_NOT_OWNER`, `SKIPPED_ECHO`) comes out as it does.

## What is built (the brief's Part B)

| # | Requirement | Where |
|---|---|---|
| 1 | Salesforce and HubSpot adapters with realistic test fakes and failure scenarios | `code/ports/`, `code/adapters/` |
| 2 | Canonical schema with vendor-independent types and validation tests | `code/schema/canonical/`, `code/canonical/`, `code/vocab_test.go`, `code/core/imports_test.go` |
| 3 | End-to-end Closed-Won flow from Salesforce to HubSpot | `code/e2e/closed_won_test.go`, `pbc demo` |
| 4 | Safe identity matching with ambiguous cases flagged for manual review | `code/core/identity.go` |
| 5 | Idempotent event processing and vendor updates | Inbox uniqueness, effect checks, canonical ID-based writes |
| 6 | End-to-end, failure, retry, and core unit tests | `code/e2e/`, `code/core/` |
| 7 | Auditable decisions, structured logs, and visibility into items requiring manual review | `audit_log`, `pbc history`, `pbc parked`, structured `slog` logs |

## Stubbed

Salesforce and HubSpot are in-process fakes. Their events are replayed from recorded payloads in `code/fixtures/`.

## Cut for time

Designed, not built:

- People: Contacts, Leads and Lead conversion (the slice covers Organizations and Deals)
- Deletes and merges (parked for a person; the stream carries on)
- Nightly reconciliation and drift checks
- A real Pub/Sub subscriber and its replay checkpoint
- Webhook signature checks
- Per-vendor rate budgets
- Replay of parked and dead-lettered items (`pbc parked` lists them)

## The three riskiest assumptions

### 1. Identity matching accuracy
#### Assumption
Organization domains and Person email addresses are reliable enough to identify the same entity across Salesforce and HubSpot.

In practice, organizations may share domains, operate through subsidiaries, use multiple domains, or have incomplete information. Similarly, people may change email addresses, share generic email accounts, or have duplicate records across systems.

### Why it is risky
Incorrect identity matching can associate records with the wrong organization or person, causing customer data to become inconsistent across all connected systems. Although the design parks ambiguous matches for manual review, a high volume of conflicts could create an operational bottleneck.

### What to validate
- Test matching rules against actual Salesforce and HubSpot data.
- Measure how many records can be matched confidently versus those requiring manual review.
- Validate handling of subsidiaries, shared domains, generic emails, and duplicate records.
- Confirm who owns the resolution of identity conflicts.

#### 2. Lifecycle model fits actual Salesforce and HubSpot workflows**
##### Assumption
A single canonical lifecycle model can accurately represent how Sales and Marketing manage Organizations and Persons across both platforms.

The proposed lifecycle stages assume a relatively consistent progression from Subscriber to Customer and beyond. However, HubSpot may use lifecycle stages for marketing qualification and nurturing, while Salesforce manages Leads, Contacts, Accounts, and Opportunities through separate sales processes. Real workflows may also involve multiple deals, lost opportunities, re-engagement, returning customers, and custom stages.

##### Why it is risky
The PBC could enforce a lifecycle model that looks consistent technically but does not reflect actual business processes. This could lead to incorrect lifecycle transitions, rejected CRM updates, inaccurate reporting, or teams maintaining workarounds outside the service.

##### What to validate
- Collect actual lifecycle stages and custom stages from both platforms.
- Map existing Sales and Marketing workflows into the proposed canonical stages.
- Validate Organization and Person lifecycle progression independently.
- Test multiple deals, lost deals, re-engagement, and returning customer scenarios.
- Get agreement from RevOps, Sales Ops, and Marketing Ops before enforcing the model.

#### 3. Operational teams can handle conflicts and failures at scale**
#### Assumption 
The proposed monitoring, retry, reconciliation, and manual review mechanisms are sufficient to keep the service reliable in production.

The design provides audit history, dead-letter handling, identity conflict management, retry mechanisms, and reconciliation jobs. However, these mechanisms still require operational ownership and timely human intervention.

#### Why it is risky
A technically reliable service can become operationally unsustainable if identity conflicts, unmapped values, failed updates, and data drift accumulate faster than teams can resolve them. Without clear ownership and response targets, unresolved issues could affect downstream systems and customer-facing processes.

#### What to validate
- Monitoring tools, alerts, pager system is in place.
- Estimate expected volumes of identity conflicts and failed updates.
- Define operational ownership for each exception category.
- Establish response and resolution targets.
- Test recovery from prolonged vendor outages and large backlogs.
- Define dashboards and alerts for synchronization health and data consistency.
- 
### AI tools were used
See [AI_USAGE.md](AI_USAGE.md).
