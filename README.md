# Customer Identity & Lifecycle PBC: working slice

The design is in [DESIGN.md](DESIGN.md); this is Part B, a runnable slice of it, in Go 1.24 with no C compiler needed (pure-Go SQLite). What the design marks **[slice]** is built here, except the CDC replay checkpoint (listed under *Cut*).

## Run it

```sh
go test ./...                       # every package, about 3 seconds
go run ./cmd/pbc demo               # replays the closed-won story, then prints the record's history
go run ./cmd/pbc history acme.com   # "why is this record the way it is?" (a domain or an org_ id)
go run ./cmd/pbc events             # the published event feed, one JSON envelope per line
go run ./cmd/pbc parked             # everything waiting for a person: parked changes, parked or dead-lettered writes
```

`demo` writes `./pbc.db` (replaced on each run); `--db` picks another file.

Or without Go installed, with Docker (a 21 MB static image; the database lives on a volume):

```sh
docker compose up                         # the demo
docker compose run --rm pbc history acme.com   # likewise events, parked
docker compose run --rm test              # every test
```

## What is built (the brief's Part B)

| # | Requirement | Where |
|---|---|---|
| 1 | Two adapters behind one interface, with realistic fakes and failures | `ports/` (`Source`, `Writer`). `adapters/salesforce`: CDC events → canonical, with GAP re-reads, multi-record fan-out and the AccountId re-read; a fake org with Salesforce error codes (`REQUEST_LIMIT_EXCEEDED` is a 403). `adapters/hubspot`: webhooks → canonical, and a fake CRM v3 API over real HTTP that answers 429 with `Retry-After`, 5xx, and slow responses that time out. |
| 2 | Canonical schema as code; the core sees canonical types only | `schema/canonical/v1/*.schema.json` (JSON Schema 2020-12), mirrored by `canonical/`. `vocab_test.go` fails if a vendor term appears in `canonical`, `core`, `store`, `schema` or `ports`; `core/imports_test.go` fails if the core imports an adapter. Mapping tests in `adapters/*/translate_test.go` cover the lossy (Industry → sector, ten stages → six), the ambiguous (HubSpot `other` is ignored) and the unknown (a custom HubSpot stage parks as `PARKED_UNMAPPED_VALUE`). |
| 3 | Closed-won, end to end | `e2e/closed_won_test.go` and `pbc demo`: Opportunity Closed Won in Salesforce → `CustomerLifecycleChanged` → HubSpot company `lifecyclestage=customer`. |
| 4 | Identity matching | `core/identity.go`: cross-reference first, then normalized domain (free-mail never matches). Two candidates, or one already linked to a different record in the same system, park as `PARKED_AMBIGUOUS_MATCH` and publish `IdentityConflictDetected`. Nothing is merged on a guess. |
| 5 | Idempotency | Inbox UNIQUE on `(source, source_event_id)`; an effect check (`SKIPPED_NO_CHANGE`); writes keyed on the canonical ID stored in each vendor. |
| 6 | Tests | Happy path `TestE2EClosedWonHappyPath`; duplicate `TestE2EDuplicateCDCDelivery`; conflict `TestE2EConflictNameReasserted`; vendor failure with retry `TestE2E429ThenRetry` and `TestTimeoutAfterApplyDoesNotDuplicate`; plus `core/` unit tests for staleness, echoes, parking and dead letters. |
| 7 | Observability | `audit_log`: one row per decision with a human reason, read by `pbc history`; `pbc parked` lists what needs a person, with the reason; one structured `slog` line per decision. |

**Stubbed.** Both vendors are in-process fakes. The CDC stream is replayed from recorded events in `fixtures/` (as the Pub/Sub API delivers them after Avro decoding), and webhooks are handed straight to the translator.

**Cut for time** (designed, not built): the `/v1` HTTP API and admin surface (the CLI reads the same store); People, Contacts, Leads and lead conversion (the slice covers Organizations and Deals); nightly reconciliation and drift checks; deletes, merges and `GAP_OVERFLOW` (the adapter errors rather than guessing); a real Pub/Sub subscriber and its replay checkpoint; webhook signature checks; per-vendor rate budgets; replay of parked and dead-lettered items (`pbc parked` lists them); the deal mirror; Postgres. Each sits behind a seam that exists (`ports.Source`, `ports.Writer`, the store).

**Found while building**, and now in DESIGN: a record the PBC *linked* has never carried the canonical ID, so writes update it by its own ID and stamp it (upserting would have created a duplicate company); and echoes are matched against the last 8 values written to a field, because several writes can land before their echoes return. A final review then found five more, each fixed with a test that failed first: a retried older write could overwrite a newer one (writes are now coalesced per record); a deal reopened from Closed Lost to Won was read as open; a rejected HubSpot industry edit was logged as "restored" though industry is never written there; our own echo for a not-yet-linked record could create a second organization; and the owner's first value could lose to a provisional one on timestamps.

## The three riskiest assumptions

1. **Domain identifies an Organization.** Subsidiaries, agencies and shared domains break it. The slice parks those rather than guessing, which is safe but could swamp a human queue in a messy CRM. It needs measuring against real data before go-live.
2. **Ownership can be fixed per field.** Salesforce owns name, domain and industry; HubSpot may only fill employee band and country. For People the design goes further and switches owner on lifecycle (DESIGN §9). Sales Ops and Marketing Ops have to agree to the table, or the PBC will enforce rules nobody accepted.
3. **The vendors behave as modelled.** The fakes follow the documentation: CDC update events without `AccountId`, GAP events, `REQUEST_LIMIT_EXCEEDED` as a 403, HubSpot's 429 with `Retry-After`, `sourceId` identifying our own writes, and the batch update and upsert endpoints. None of it has been checked against a real org or portal; DESIGN Appendix B.3 lists what to verify first.

AI tools were used; see [AI_USAGE.md](AI_USAGE.md).
