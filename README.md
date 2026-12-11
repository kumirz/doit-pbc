# Customer Identity & Lifecycle PBC

![The PBC between Salesforce and HubSpot: each vendor talks only to its adapter, the core matches identity, applies ownership and derives the lifecycle in one transaction, and consuming teams read an API and event feed. There is no direct vendor-to-vendor sync.](docs/images/pbc-architecture.png)

## Layout

| Path | What |
|---|---|
| [`DESIGN.md`](DESIGN.md) | Part A, the design |
| [`code/`](code) | Part B, Source code and tests, see [demo walkthrough](docs/demo-walkthrough.md) for guideline |
| [`code/`](code) | Part B, The canonical schema in machine-readable form |
| [`README.md`](README.md)  | Part C, How to run it and run the test, what I built, what I stubbed, and what I cut for time |
| [`AI_USAGE.md`](AI_USAGE.md) | Part C, An honest note on how I used AI tools.|
| [`Dockerfile`](Dockerfile), [`compose.yml`](compose.yml) | Build and run the slice without Go installed |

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
