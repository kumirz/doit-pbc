# Customer Identity & Lifecycle PBC: working slice

The design is in [DESIGN.md](DESIGN.md); this is Part B, a runnable slice of it, in Go 1.24 with no C compiler needed (pure-Go SQLite). It builds the Organization and Deal part of the design; what it leaves out is listed under *Cut for time* below.

## Layout

| Path | What |
|---|---|
| [`DESIGN.md`](DESIGN.md) | Part A, the design |
| [`docs/`](docs) | The [demo walkthrough](docs/demo-walkthrough.md) and DESIGN's diagrams |
| [`code/`](code) | The Go module (`go.mod`): every package, test, schema and fixture |
| `Dockerfile`, `compose.yml` | Build and run the slice without Go installed |

## Run it

The same commands work two ways. Pick one.

**With Go 1.24**, from `code/`:

```sh
cd code
go test ./...                       # every package, about 3 seconds
go test -v ./e2e                    # the end-to-end suite, test by test
go run ./cmd/pbc demo               # replays the closed-won story and a HubSpot-first one, then prints both histories
go run ./cmd/pbc demo --step        # the same, waiting for Enter before each step: for presenting it live
go run ./cmd/pbc demo --verbose     # also prints each vendor event, how the adapter translated it, and every table row it changed
go run ./cmd/pbc demo --step --verbose             # both: one step at a time, with its data (the way to present it)
go run ./cmd/pbc demo --verbose --width 0 | less -S # tables unwrapped, to scroll sideways
go run ./cmd/pbc history acme.com   # "why is this record the way it is?" (a domain or an org_ id)
go run ./cmd/pbc events             # the published event feed, one JSON envelope per line
go run ./cmd/pbc parked             # everything waiting for a person: parked changes, parked or dead-lettered writes
```

`demo` writes `pbc.db` in the current folder (replaced on each run); `--db` picks another file. With `--step` it stops before each of the eleven steps and before the closing history; if input ends, it runs on to the end. With `--verbose`, each change shows:

- the vendor event exactly as sent;
- how the adapter translated it, one line per mapping: the vendor value, the canonical value it became, and why (e.g. `Website "https://www.acme.com/en" → primaryDomain acme.com`), including the re-reads it made;
- the canonical rows it touched, as one table per SQLite table with its real columns: `+` for a new row, `was`/`now` for an update, or `no canonical change`;
- the sync bookkeeping rows it touched, the same way: `inbox`, `outbox` (vendor writes and published events as separate tables), `field_state`, `audit_log` and `identity_conflicts`, with JSON payloads spread into columns;
- after each dispatcher run, the outbox rows it delivered or retried (step 4 shows HubSpot's 429 and the retry that lands).

Tables fit the terminal: values longer than 32 characters are cut with `…` in the middle (canonical ids stay whole), and a table still wider than the window continues in a second table, titled `(continued)`, that repeats `op` and the row's key column. `--width N` wraps to N columns instead of the window's width, and `--width 0` never wraps (useful with `less -S`).

The demo tells two stories. Steps 1 to 7 take Acme from a new Salesforce Account to a customer: HubSpot links by domain, a deal is won, HubSpot answers 429 once, an event is redelivered, a HubSpot rename is rejected, and the PBC's own writes come back as echoes. Steps 8 to 11 start on the other side: Marketing creates Globex in HubSpot before Sales has an Account. While Salesforce has no record, HubSpot's values are accepted as provisional (a rename too), and nothing is written to Salesforce. When Sales creates the Account, it links by domain, Salesforce's name replaces HubSpot's and is written back to HubSpot, and from then on a HubSpot rename is rejected.

The two flags combine: `demo --step --verbose`. With `--step`, each prompt names the next step and says in one line what it does, e.g. `Press Enter for step 4: The deal is Closed Won, so the Organization becomes a CUSTOMER; HubSpot answers 429 once`.

[docs/demo-walkthrough.md](docs/demo-walkthrough.md) explains how to read the verbose output (the `op` column, which timestamps show, how JSON columns are spread) and, for each step, which rows to point at.

**With Docker only**, from the repo root, line for line the same:

```sh
docker compose run --rm test                         # go test ./...
docker compose run --rm test go test -v ./e2e        # go test -v ./e2e
docker compose run --rm pbc demo                     # go run ./cmd/pbc demo  (docker compose up does the same)
docker compose run --rm pbc demo --step              # go run ./cmd/pbc demo --step
docker compose run --rm pbc demo --verbose           # go run ./cmd/pbc demo --verbose
docker compose run --rm pbc demo --step --verbose    # go run ./cmd/pbc demo --step --verbose
docker compose run --rm -T pbc demo --verbose --width 0 | less -S   # go run ./cmd/pbc demo --verbose --width 0 | less -S
docker compose run --rm pbc history acme.com         # go run ./cmd/pbc history acme.com
docker compose run --rm pbc events                   # go run ./cmd/pbc events
docker compose run --rm pbc parked                   # go run ./cmd/pbc parked
```

- **`pbc`** is a 21 MB distroless image of the binary. Its database lives on the `pbc-data` volume, so `history`, `events` and `parked` read what the last `demo` wrote. `docker compose down -v` deletes the volume.
- **`test`** is the build stage, with Go and the source. Any `go test` command from `code/` runs there as `docker compose run --rm test go test …`, including the targeted runs in the walkthrough.
- **`--step` and table wrapping work in Docker** because `docker compose run` gives the container a terminal: Enter reaches the demo, and the tables wrap to the window. Piping the output needs `-T` (no terminal), and then the tables do not wrap unless you pass `--width N`.
- **No `sqlite3` in Docker:** the runtime image has no shell or `sqlite3`, so the walkthrough's table queries need the Go route and a local `sqlite3`.

## Demo walkthrough

[`docs/demo-walkthrough.md`](docs/demo-walkthrough.md) follows each of the demo's eleven steps underneath. It opens with one diagram of the pipeline every step goes through and a grid of how far each step got. For every step it has:

- a swimlane (sequence) diagram of Salesforce, adapters, core, SQLite, dispatcher and HubSpot, with the core's one transaction shaded;
- a stage-by-stage table linking to the exact lines of code;
- the rows the step leaves in SQLite, and which of them to point at in `demo --verbose`.

Read it alongside `pbc demo` to see why each outcome (`APPLIED`, `DUPLICATE`, `REJECTED_NOT_OWNER`, `SKIPPED_ECHO`) comes out as it does.

## What is built (the brief's Part B)

| # | Requirement | Where |
|---|---|---|
| 1 | Two adapters behind one interface, with realistic fakes and failures | `code/ports/` (`Source`, `Writer`). `code/adapters/salesforce`: CDC events → canonical, with GAP re-reads, multi-record fan-out and the AccountId re-read; a fake org with Salesforce error codes (`REQUEST_LIMIT_EXCEEDED` is a 403). `code/adapters/hubspot`: webhooks → canonical, and a fake CRM v3 API over real HTTP that answers 429 with `Retry-After`, 5xx, and slow responses that time out. |
| 2 | Canonical schema as code; the core sees canonical types only | `code/schema/canonical/v1/*.schema.json` (JSON Schema 2020-12), mirrored by `code/canonical/`. `code/vocab_test.go` fails if a vendor term appears in `canonical`, `core`, `store`, `schema` or `ports`; `code/core/imports_test.go` fails if the core imports an adapter. Mapping tests in `code/adapters/*/translate_test.go` cover the lossy (Industry → sector, ten stages → six), the ambiguous (HubSpot `other` is ignored) and the unknown (a custom HubSpot stage parks as `PARKED_UNMAPPED_VALUE`). |
| 3 | Closed-won, end to end | `code/e2e/closed_won_test.go` and `pbc demo`: Opportunity Closed Won in Salesforce → `pbc.DealWon` and `pbc.CustomerLifecycleChanged` (one `trace_id`) → HubSpot company `lifecyclestage=customer`. |
| 4 | Identity matching | `code/core/identity.go`: cross-reference first, then normalized domain (free-mail never matches). Two candidates, or one already linked to a different record in the same system, park as `PARKED_AMBIGUOUS_MATCH` and publish `pbc.IdentityConflictDetected`. Nothing is merged on a guess. |
| 5 | Idempotency | Inbox UNIQUE on `(source, source_event_id)`; an effect check (`SKIPPED_NO_CHANGE`); writes keyed on the canonical ID stored in each vendor. |
| 6 | Tests | Happy path `TestE2EClosedWonHappyPath`; duplicate `TestE2EDuplicateCDCDelivery`; conflict `TestE2EConflictNameReasserted`; vendor failure with retry `TestE2E429ThenRetry` and `TestTimeoutAfterApplyDoesNotDuplicate`; plus `code/core/` unit tests for staleness, echoes, parking and dead letters. |
| 7 | Observability | `audit_log`: one row per decision with a human reason, read by `pbc history`; `pbc parked` lists what needs a person, with the reason; one structured `slog` line per decision. |

**Stubbed.** Both vendors are in-process fakes. The CDC stream is replayed from recorded events in `code/fixtures/` (as the Pub/Sub API delivers them after Avro decoding), and webhooks are handed straight to the translator.

**Cut for time** (designed, not built): the `/v1` HTTP API and admin surface (the CLI reads the same store); People, Contacts, Leads and lead conversion (the slice covers Organizations and Deals); nightly reconciliation and drift checks; deletes, merges and `GAP_OVERFLOW` (each is parked as `PARKED_UNSUPPORTED` or `PARKED_UNTRANSLATABLE` for a person, and the stream carries on); a real Pub/Sub subscriber and its replay checkpoint; webhook signature checks; per-vendor rate budgets; replay of parked and dead-lettered items (`pbc parked` lists them); the deal mirror; Postgres. Each sits behind a seam that exists (`ports.Source`, `ports.Writer`, the store).

## The three riskiest assumptions

1. **Domain identifies an Organization.** Subsidiaries, agencies and shared domains break it. The slice parks those rather than guessing, which is safe but could swamp a human queue in a messy CRM. It needs measuring against real data before go-live.
2. **Ownership can be fixed per field.** Salesforce owns name, domain and industry; HubSpot may set them only while Salesforce has no record of the organization, and may only fill employee band and country. For People the design splits by kind of data: Salesforce owns the static data (name, title, phone, organization), HubSpot the lifecycle stage (DESIGN §2). Sales Ops and Marketing Ops have to agree to the table, or the PBC will enforce rules nobody accepted.
3. **The vendors behave as modelled.** The fakes follow the documentation: CDC update events without `AccountId`, GAP events, `REQUEST_LIMIT_EXCEEDED` as a 403, HubSpot's 429 with `Retry-After`, `sourceId` identifying our own writes, and the batch update and upsert endpoints. None of it has been checked against a real org or portal.

AI tools were used; see [AI_USAGE.md](AI_USAGE.md).
