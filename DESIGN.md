# DESIGN: Customer Identity & Lifecycle PBC

Status: draft v1. The working slice (Part B) builds what is marked **[slice]**; everything else is designed, not built. Vendor mapping tables are in Appendix A, and operations detail in Appendix B.

---

## 1. Capability definition

**Customer Identity & Lifecycle.** What a business user would say:

> "It knows who every organization and person we deal with is, whichever tool they first showed up in, and how far each has come with us, from first contact to customer. When a deal is won, everyone (marketing, CS, billing) hears about it once and the same way."

Moving data between Salesforce and HubSpot is the mechanism, not the capability, so *sync* is not in the name. The capability is **one identity and one lifecycle stage per organization and person**, available to any team.

**Out of scope:**
- **A customer master.** The PBC holds identity, cross-references, lifecycle and a canonical read copy (§5). The vendors keep their records.
- **Pipeline and forecasting** (Sales, in Salesforce), and **campaigns, email, scoring and consent** (Marketing, in HubSpot). Consent is never synced.
- **Lead handling inside Salesforce:** assignment, status, qualification and conversion. The PBC creates Leads and follows their conversions, but never works them.
- **Activities, notes, emails and attachments.** They are high volume and carry little shared meaning.
- **Fuzzy de-duplication and enrichment.** Matching is deterministic, and an ambiguous match goes to a human.

**v1 covers both flows in the brief:**
- **Closed-won:** a won deal makes the HubSpot company a customer. The slice builds this flow.
- **Lead conversion:** a sales-intent form fill is matched or created in Salesforce, and its conversion is followed. This flow is designed only.

---

## 2. Boundaries and ownership

Ownership is decided **per field, not per record**. A whole-record "Salesforce wins" or "last write wins" is what produced today's "nobody knows who wins". Each canonical field has exactly one policy:
- **OWNED_BY(system):** only the owner's changes apply. Others are rejected, overwritten on the next write, and audited as `REJECTED_NOT_OWNER`. Until the owner system holds a record for it (a company Marketing found first), another system's value is accepted **provisionally**, audited as such, and replaced by the owner's first value.
- **FILL_IF_EMPTY(primary, secondary):** the secondary may set the value only while the primary has none.
- **DERIVED:** the PBC computes the value from facts, and no vendor may set it.

Under every policy, a change older than the last applied change to that field is `SKIPPED_STALE`, and a value equal to the current one is `SKIPPED_NO_CHANGE` whoever sends it: agreement is not a conflict.

| Entity / fields | Source of truth | Policy | Why |
|---|---|---|---|
| Organization: name, domain, industry | Salesforce | OWNED_BY(SF) | Sales maintains accounts contractually. Industry drives territory assignment, so HubSpot never fills it. |
| Organization: size, country | Salesforce | FILL_IF_EMPTY(SF, HubSpot) | HubSpot enrichment helps only where Sales left a gap. |
| Person: name, title, phone | HubSpot, then Salesforce once the organization has an active deal | OWNED_BY, switching on lifecycle | Marketing knows people first. Once Sales engages, the rep's knowledge is fresher. The switch is explicit and audited. |
| Person: email | Neither: it is the identity key | Identity event | A changed email adds a key and raises a review if it collides. It is never a silent overwrite. |
| Deal (all fields) | Salesforce | OWNED_BY(SF), mirrored one way to HubSpot | The pipeline and the contract live in Salesforce. |
| **Lifecycle stage** | **The PBC** | DERIVED | Neither tool sees the whole journey: HubSpot sees marketing signals, Salesforce sees deals. (HubSpot's own connector moves stage only through opportunity contact roles, so a won deal without them changes nothing.) |
| Consent | HubSpot | Not synced | It is a legal record. |
| Cross-references | The PBC | Owned | The PBC is the only place both IDs are known. |

**Lifecycle rule [slice]:** `stage = max(marketingStage, salesStage)`.
- HubSpot supplies `marketingStage`, accepted only up to `SALES_QUALIFIED`.
- Salesforce deal facts supply `salesStage`: an open deal gives `ACTIVE_DEAL`, and a won deal gives `CUSTOMER`.
- The stage moves **forward only**, as HubSpot's own stage does. A regression (a cancelled contract, say) is an audited RevOps command.
- HubSpot edits to `ACTIVE_DEAL` or any later stage are rejected.

**Lead creation (v1, designed).**
- **Who goes to Salesforce:** a RevOps-owned rule, held in configuration, sends a person who submits a sales-intent form or reaches `MARKETING_QUALIFIED`.
- **Matching order:** cross-reference → Contact by email → Lead by email → Account by email domain (free-mail never matches; create a Contact under it) → otherwise create a Lead.
  - Two or more candidates at any step park the person for a human.
  - Writes upsert on `Canonical_Id__c`. A block by the org's own duplicate rule is parked as `DUPLICATE_RULE`.
- **Sales owns** Lead status, owner and conversion. `Working - Contacted` raises the person to `SALES_QUALIFIED`.
- **Conversion is an identity link**, not a delete and a create: the same PersonId gains the new Contact, or two PersonIds merge (`IdentitiesMerged`).
- **Sales-created Leads** become Persons, but are not pushed to HubSpot in v1 (consent; see §8).

**The first match follows ownership, not recency.** With no history, the owner's value wins and FILL_IF_EMPTY fills from the secondary. HubSpot's connector instead takes Salesforce as the baseline, which can overwrite newer HubSpot values. The backfill runs dry first, and Sales Ops and Marketing Ops sign off its change report before anything is written.

**Deletes do not cascade.** A vendor delete is usually local housekeeping. After a merge check, the PBC tombstones only that system's cross-reference, and publishes `IdentityRetired` once no system holds the identity. The one cascading delete is **privacy erasure**, an explicit, audited admin command.

---

## 3. Canonical schema and shared vocabulary

### 3.1 Glossary

| Term | Definition (both teams should accept) |
|---|---|
| **Organization** | A company or institution we market to, sell to or serve, identified by its primary web domain. |
| **Person** | An individual we have contact details for, identified by email, who may belong to an Organization. |
| **Deal** | A specific commercial opportunity with one Organization, with a value, a stage and eventually an outcome. |
| **Deal stage** | How far a Deal has progressed: Discovery, Qualification, Solution, Proposal, Negotiation, Closed. |
| **Deal outcome** | Whether a Deal is Open, Won (contract signed) or Lost. |
| **Lifecycle stage** | The furthest point an Organization or Person has reached with us. The stages, in order, are the eight rows below. |
| **Subscriber** | A Person who has only opted in to hear from us. |
| **Prospect** | Showed interest (for example a form fill) but is not yet qualified. |
| **Marketing-qualified** | Engagement met Marketing's agreed threshold, so Sales should look. |
| **Sales-qualified** | Sales has reviewed and accepted them as worth pursuing. |
| **Active deal** | Has at least one open Deal. |
| **Customer** | An Organization (or a Person at one) with **at least one Won Deal, meaning a signed contract**. |
| **Advocate** | A Customer who actively refers or promotes us. |
| **Former customer** | Was a Customer and has no active contract. *Not derivable in v1; it needs billing (§8).* |

**Disputed words:**

| Word | Sales means | Marketing means | Resolution |
|---|---|---|---|
| **lead** | An unconverted person with no Account | Anyone who filled in a form | **Retired.** A lead is a *Person* at an early lifecycle stage. A Salesforce Lead is how Salesforce stores a Person with no Organization, and that detail stays inside the adapter. |
| **account** | A company we sell to | An ABM target, sometimes a product login | **Retired.** Use *Organization*. |
| **customer** | Signed contract | Anyone who bought anything, trial upgrades included | **Customer = signed contract**, the only commercial fact v1's sources record reliably. Marketing's concept is real and gets its own name, **Buyer** (any paid Agreement), once billing arrives (§8). Two facts get two terms. The vocabulary owner decides (§3.4). |
| **qualified** | Accepted by Sales | Hit the scoring threshold | **Never used bare:** always *Marketing-qualified* or *Sales-qualified*. |
| **contact** | A person on an Account | Anyone in the database | Use *Person*. Belonging to an Organization is a separate, optional link. |
| **opportunity / deal** | Opportunity | Deal | Use *Deal*. |

### 3.2 Canonical data model [slice]

Machine-readable source: `schema/canonical/v1/*.schema.json`, mirrored by Go types.

```
Organization  id: "org_<ULID>" (PBC-issued) · name · primaryDomain? (registrable, "example.com")
              industrySector?: IndustrySector · employeeBand?: B1_10 | B11_50 | B51_200 | B201_1000
              | B1001_5000 | B5001_PLUS · countryCode? (ISO 3166-1) · lifecycleStage · extensions
Person        id: "per_<ULID>" · email (lowercased; the identity key) · givenName? · familyName?
              jobTitle? · phone? (E.164 where parseable) · organizationId? · lifecycleStage · extensions
Deal          id: "deal_<ULID>" · organizationId · name · amount?: { currency (ISO 4217), minorUnits }
              stage: DealStage · outcome: OPEN | WON | LOST · expectedCloseDate? (while OPEN)
              closedOn? (once not OPEN) · extensions

LifecycleStage  SUBSCRIBER < PROSPECT < MARKETING_QUALIFIED < SALES_QUALIFIED < ACTIVE_DEAL
                < CUSTOMER < ADVOCATE ; FORMER_CUSTOMER (off the ladder)
DealStage       DISCOVERY | QUALIFICATION | SOLUTION | PROPOSAL | NEGOTIATION | CLOSED | UNCLASSIFIED
IndustrySector  ~18 NAICS-style sectors (FINANCIAL_SERVICES, HEALTHCARE, TECHNOLOGY, …, OTHER);
                deliberately neither Salesforce's picklist nor HubSpot's ~150 values
```

**Relationships:**
- An Organization has 0..n Persons and 0..n Deals.
- A Person belongs to 0..1 Organization: the primary one only, in v1.
- Every ID is PBC-issued. Vendor IDs live only in the cross-reference store (§5), never in types, APIs or events.

**Unknown vendor enum values [slice]:**
- If the value affects a decision, the change is parked as `PARKED_UNMAPPED_VALUE`, the raw value is kept in `extensions`, and an alert fires. Nothing is guessed.
- Otherwise the change proceeds. An unknown Salesforce stage with `IsWon=true` still yields `outcome=WON`, with `stage=UNCLASSIFIED`.

### 3.3 Vendor mappings

The full tables, in both directions, are in **Appendix A**, with a note on every lossy or ambiguous case. The ones that matter most:
- **Salesforce has no lifecycle field,** so lifecycle is not written back in v1.
- **Deal stages collapse,** 10 Salesforce stages into 6.
- **Industry is lossy both ways.**

The precise vendor value is always kept in `extensions`.

### 3.4 Versioning and change policy

- **Semver.** The major version is in API paths (`/v1`) and in each event's `schemaVersion`.
- **Minor = additive:** a new optional field or a new enum value. Consumers must tolerate unknown fields and values; the consumer test kit checks this. A new enum value is announced at least 2 weeks before it is first emitted.
- **Major = breaking:** a rename, removal, type change or change of meaning. The old and new versions are dual-published for at least 90 days, and the old one is retired only when its traffic reaches zero.
- **Approval:** changes come as a PR to `schema/`, and a CI check diffs it against the previous version.
  - The **vocabulary owner** approves: the RevOps lead, with Sales Ops and Marketing Ops as required reviewers.
  - The PBC tech lead reviews the technical side but does not decide meaning.
  - *Assumption:* a RevOps function exists. If not, the VPs of Sales and Marketing decide jointly.

### 3.5 Vendor-specific data

- **Extensions:** `extensions` is namespaced by system, for example `extensions.hubspot.originalSource`.
  - It is outside the stability guarantee, and the API returns it only with `?include=extensions`.
  - Core logic never reads it. Go package layout and a test enforce this.
- **Promotion:** a value moves into the canonical model when both of these hold:
  1. two or more consumers need it, or two or more systems have a counterpart;
  2. the vocabulary owner agrees a neutral name and definition.

  The old extension key then stays, deprecated, for one major version.

---

## 4. Contracts

The public surface takes and returns canonical types only. **No vendor names or IDs appear in it.**

| API | Used by | Purpose |
|---|---|---|
| `GET /v1/organizations/{id}` and `?domain=`, `GET /v1/people/{id}` and `?email=` | CS, Billing, Support, Analytics | Reads come from the PBC's read table (§5), so they keep working while a vendor is down |
| `POST /v1/people:identify` (`Idempotency-Key` required) | Product signup | Registers a person and returns their `PersonId` |
| `GET /v1/events?after={cursor}` | All consumers | The event feed (the v1 transport) |
| `GET /v1/{organizations\|people}/{id}/history` **[slice, as a CLI]** | Operators, RevOps | The decision trail for one record |
| `POST /v1/admin/dead-letters/{id}:replay`, `GET /v1/admin/identity-conflicts` | Operators only | The only surface that may show vendor cross-references |

**Events published:**
- **Delivery:** at least once, ordered per subject, each with a stable `eventId`. Consumers deduplicate on `eventId`.
- **Feed:** each consumer keeps its own cursor and replays by moving it back.

| Event | When | `data` |
|---|---|---|
| `CustomerLifecycleChanged` **[slice]** | An Organization's or Person's stage changes | `previousStage`, `stage`, `reason {kind, dealId?}` |
| `DealWon` / `DealLost` | A Deal's outcome becomes WON or LOST | `organizationId`, `amount`, `closedOn` |
| `OrganizationIdentified` / `PersonIdentified` | An identity is created or linked | `how` (CREATED / LINKED); for a Person, `organizationId` |
| `IdentitiesMerged` | Two identities turn out to be the same | `survivorId`, `retiredIds[]` |
| `IdentityRetired` | No system holds the identity any more | `reason` (DELETED_EVERYWHERE / ERASURE) |
| `IdentityConflictDetected` | A match was ambiguous | `conflictId`, `keyType`, `candidateIds[]` |

```json
{ "eventId": "01JF8Z3W9Q4K7N2M5P6R8T0V1X", "eventType": "CustomerLifecycleChanged",
  "schemaVersion": "1.0", "occurredAt": "2026-12-09T10:15:02Z",
  "subject": { "type": "Organization", "id": "org_01JF8Y2C3D4E5F6G7H8J9K0M1N" }, "sequence": 7,
  "data": { "previousStage": "ACTIVE_DEAL", "stage": "CUSTOMER",
            "reason": { "kind": "DEAL_WON", "dealId": "deal_01JF8X0A1B2C3D4E5F6G7H8J9K" } } }
```

**Events consumed.** Only adapters consume vendor events, and each turns them into a canonical `SourceChange`:
- **Salesforce:** CDC on Opportunity, Account, Contact and Lead.
- **HubSpot:** webhooks for contact and company creation, property change, deletion and merge. Form fills arrive as a change to `recent_conversion_event_name`.

**HubSpot-facing surface.** HubSpot reaches the PBC only through a signed webhook endpoint outside `/v1`, in HubSpot's own format, which is deleted along with the adapter. Salesforce needs no inbound surface, because the PBC dials out to the Pub/Sub API. Details are in Appendix B.4.

**Vendor-blindness, demonstrated.**
- **A consumer:** CS starts onboarding on `CustomerLifecycleChanged` with `stage=CUSTOMER`, and fetches the name and domain with `GET /v1/organizations/{id}`. Its code holds no Salesforce or HubSpot concept.
- **Replacing a vendor:** if HubSpot were replaced, one adapter and one mapping table would change, and CS would change nothing.

---

## 5. Data it owns

The store is SQLite (WAL mode) in v1, and Postgres in production. It holds identity and sync state plus one canonical read table, and **never vendor records**.

**One database, one transaction.** The inbox, the state and the outbox share one database, so each change applies in **one transaction**:
1. record the inbound event (the duplicate check);
2. update the state;
3. queue the outbound writes and events.

A crash leaves either all three done or none. A message broker (Kafka, SQS) would still need this database for identity and state, would add a dual write with no shared transaction, and would still deliver at least once. At thousands of changes a day it buys nothing yet; §8 says when it starts to.

| Table | Holds |
|---|---|
| `inbox` **[slice]** | Every inbound change, UNIQUE on `(source, source_event_id)`: subject key, status, the reason for that status, canonical payload. A change the core cannot decide ends here as `PARKED_*`. |
| `outbox` **[slice]** | Everything sent out, with a per-subject `sequence`: vendor writes (with a `target`, attempts and a delivery status) and published events. A write that runs out of retries is `DEAD_LETTERED`; one a person must fix is `PARKED_<KIND>`. So a dead letter is an inbox row (the PBC could not decide) or an outbox row (a vendor would not take the write), each with its last error and one replay call. |
| `identity_xref` **[slice]** | Canonical ID ↔ `(system, object_type, external_id)`, unique per external ID |
| `identity_keys` **[slice]** | Normalized emails and domains, used for matching |
| `field_state` **[slice]** | Per record and field: the last applied source timestamp, the owner, and hashes of the last few values *we* wrote (used for staleness and echo checks; several, because writes can land before their echoes return) |
| `lifecycle_state` **[slice]** | The derived stage and the facts behind it (for example the won deal) |
| `canonical_record` | The read table behind the API: current canonical fields as JSON, with `extensions` in a separate column. It is written in the same transaction, and lifecycle is joined from `lifecycle_state` so the stage has one home. |
| `audit_log` **[slice]** | One row per decision: applied, skipped (and why), rejected, parked, retried, dead-lettered |
| `identity_conflicts` | Ambiguous matches awaiting a human |
| `subscription_checkpoint` | The last stored `replay_id` per Salesforce CDC topic. It is written **in the same transaction** as its batch's inbox rows, never before them. |
| `reconcile_watermark` | Per system and object: the modified-since time fully covered. It advances only after a slice commits. |

**No table is keyed on a vendor name.** Tables key on `source`, `system` or `target`, so a new system adds rows, not tables (§8).

**A read table, not a read-through.** Reading through to the vendors would spend their API budget on every consumer read, and would fail whenever a vendor is down. The cost is lag of up to one sync delay, and the nightly drift check (Appendix B.3) catches divergence.

**Not stored:** vendor records, vendor fields outside `extensions`, deal history, activities and consent. Emails and domains are stored because matching needs them. An erasure removes them along with the `canonical_record` row.

---

## 6. Failure and operations

Every change takes the same path: adapter → canonical `SourceChange` → inbox → core → outbox → dispatcher. Deciding commits in one transaction; the dispatcher calls the vendor afterwards, so a vendor outage never blocks or rolls back a decision. Appendix B has the processing flow (B.1), the closed-won swimlane (B.2) and each mechanism in detail (B.3).

- **Idempotency [slice].**
  - The inbox is UNIQUE on `(source, source_event_id)`, so a redelivered event is a no-op.
  - An effect check against `field_state` skips a different message with the same meaning.
  - Every vendor write is keyed on the canonical ID stored in the vendor: a known record is updated by its ID and stamped with it, and a new one is upserted on it, so a retry cannot create a duplicate.
- **Ordering.** Changes are processed serially per subject; there is no global order. Writes are coalesced per record and target, so a retry never overtakes a newer value. Per-field source timestamps settle late arrivals, which is needed because HubSpot webhooks are unordered.
- **Retries [slice].**
  - `429`, `5xx`, timeouts and Salesforce's lock and limit errors retry with jittered backoff that honours `Retry-After`. After 8 attempts (at most about 30 minutes) the write is dead-lettered.
  - Every other error is parked under a named category routed to whoever fixes it, such as `PERMISSION` to the Salesforce admin or `PICKLIST` to the mapping owner.
- **Rate limits.** There is one token bucket per vendor, at about 80% of its limit, and writes use the batch APIs. Salesforce's daily allowance is shared across the whole org, so the PBC is given its own budget within it.
- **Partial failure.** There are no distributed transactions. Each flow is a series of idempotent steps whose state lives in its inbox row, so a crash resumes safely.
- **Replay and missed changes.**
  - The inbox can be replayed by ID or time range, and Salesforce CDC by `replayId` within 72 hours.
  - HubSpot webhooks cannot be replayed. Nightly modified-since reconciliation on both sides is the guarantee, and also checks for drift.
  - A Salesforce GAP or overflow event triggers a re-read; it is never applied as data.

**How an operator finds out.** Every inbox row must reach a terminal state (`APPLIED`, `SKIPPED_*`, `REJECTED_*`, `PARKED_*`), and every outbox write one of `DELIVERED`, `PARKED_*` or `DEAD_LETTERED`. Alerts fire on:
- a row not terminal after 1 hour, so a silent drop is impossible;
- any dead letter or unmapped enum value;
- an identity conflict open longer than a business day;
- rate-limit headroom below 20%;
- consumer feed lag;
- a CDC checkpoint older than 24 hours;
- a subject held behind a change that keeps failing (a "poison event", B.3);
- drift above zero.

The thresholds are starting guesses: alerts run notify-only for two weeks, then are tuned with on-call.

`history <record>` **[slice]** answers "why is this Contact different in HubSpot?". It lists each decision, its reason (for example `REJECTED_NOT_OWNER: industry is owned by Salesforce`), and the inbound event behind it.

**Guarantees:**

| We promise | We do not promise |
|---|---|
| At-least-once processing, with every change ending in a visible terminal state | Exactly-once delivery: effects are idempotent instead |
| No duplicate records for an identity the PBC has matched | De-duplicating records humans or other tools create directly (reconciliation detects these; a human resolves them) |
| Per-subject ordering of applied changes and of events | Global ordering |
| Convergence within minutes while vendors are healthy | Any time bound while a vendor is down or rate-limiting |
| Recovery of anything missed, via CDC replay (within 72 hours) or reconciliation | Recovering Salesforce changes older than 72 hours without a full resync |

---

## 7. PBC versus the alternatives

| Option | Gain | Lose |
|---|---|---|
| **(a) Fix the script** | Cheapest; no migration | Fixes no root cause: still no shared vocabulary or ownership, and every new team still connects to the vendors directly |
| **(b) iPaaS** (MuleSoft, Workato) | Prebuilt connectors, retries and monitoring; fastest first flow | Ownership and vocabulary end up scattered across recipes; weak consumer contracts; per-task pricing; lock-in |
| **(c) Fine-grained microservices** | Independent scaling and deploys | Matching and lifecycle need the same data in one transaction, so splitting them creates distributed consistency problems a small team will not win |
| **(d) HubSpot's native connector** (not in the brief, but the first thing anyone will ask) | No code; supported; sync-health dashboard | Polls about every 15 minutes; "two-way" means the latest edit wins; lifecycle moves only via contact roles; connects only these two tools, with no contract for other teams |
| **PBC** | One owner of vocabulary, ownership and identity; a stable API and events; vendors swappable behind adapters | A service to build, run and staff; governance to keep alive; it becomes critical infrastructure |

**Recommendation: a PBC**, built as a single Go service (a modular monolith) that owns its store.

**What would change my mind:**
- **An iPaaS team with SLAs already exists:** I would build the *adapters* there and keep the model, the ownership rules and the identity store as the PBC. A PBC is a boundary, not a runtime.
- **One part develops its own scaling or ownership profile:** I would split out only that part.
- **Sales and Marketing are the only consumers:** I would use the native connector, set an explicit rule on every field, and fix lifecycle with a workflow. The brief's fifth symptom, every new team building its own connection, is what justifies a PBC.
- **CDC is unavailable** (wrong edition, or security refuses streaming): I would poll Salesforce every few minutes, using `getDeleted()` for deletes. Only the Salesforce adapter would change.
- **During migration**, the native connector may coexist for plain fields, provided each field has exactly one writer. The PBC takes identity, lifecycle and the consumer contracts first.

---

## 8. Evolution

**A new system is one new adapter.** No table, API or event is keyed on a vendor name, so a new system adds rows, not tables. The adapter provides five things:
1. **A change source:** events, or polling if the system has none. Its output is a `SourceChange` with a stable `(source, source_event_id)`.
2. **A safety net:** a modified-since query, tracked in `reconcile_watermark`.
3. **A mapping table** in the Appendix A format, noting every lossy case. Unknown values are parked.
4. **A writer:** it keys every write on the canonical ID, classifies errors into the categories in Appendix B.3, has its own rate budget, and recognises its own echoes.
5. **Ownership rows,** agreed with the vocabulary owner. A system may own nothing.

```go
type Source interface     { Run(ctx context.Context, emit func(SourceChange) error) error }
type Reconciler interface { ChangedSince(ctx context.Context, object string, since time.Time, emit func(SourceChange) error) error }
type Writer interface     { Apply(ctx context.Context, w OutboundWrite) (WriteResult, error) }
```

**What does not change:** the inbox, the outbox, matching, lifecycle derivation, and the API and event contracts. The canonical model changes only for a genuinely new business concept, and that is a minor version under §3.4.

**Adding billing:**
- **Identity:** a billing "customer" is an **Organization** and a billing "contact" is a **Person**, matched by the same domain and email rules.
- **New concept:** billing brings one, named neutrally: **Agreement** `{ kind: CONTRACT | SUBSCRIPTION | SELF_SERVE_PURCHASE, status, startedOn, endedOn }`, never `plan_id` or `invoice_customer`. It makes two terms derivable:
  - **Buyer**, Marketing's "customer": any paid Agreement;
  - **FORMER_CUSTOMER**: all Agreements have ended.
- **Ownership:** billing owns Agreements and the billing address, and nothing else.

**Salesforce Leads are already in v1, as Persons** (§2). "Sync Salesforce Leads into HubSpot too" is mostly configuration, plus one decision: Sales-created Leads never gave marketing consent, so they enter HubSpot as non-marketing contacts. Marketing and Legal decide whether that is acceptable.

**At 100× volume, what breaks first, in order:**
1. **Vendor API budgets.** Fix: coalesce repeated changes per record, batch everything, use Bulk API for backfills, and prioritize reconciliation.
2. **Search-based matching** (HubSpot search at about 5 per second). Fix: match from the local `identity_keys`, and use search only for the first backfill.
3. **SQLite's single writer.** Fix:
   - move to Postgres and partition workers by subject;
   - relay the outbox to a log (Kafka or SNS) once consumers outgrow a polled feed;
   - share the rate limiter between instances, or give one lease-holding instance all vendor writes;
   - keep exactly one Salesforce subscriber per topic with a leader lock.
4. **Human review queues.** Fix: better deterministic keys, and less junk at the source (for example, turn off HubSpot's company auto-creation).

---

## 9. Decisions I am least sure about

1. **Person ownership switching on lifecycle.** It is right in principle but hard to explain to users. I would validate it first with Sales Ops and Marketing Ops. The fallback is a fixed owner: Salesforce, with FILL_IF_EMPTY from HubSpot.
2. **Domain as the Organization key.** Subsidiaries, agencies and shared domains break it. In v1 they park as ambiguous matches. At scale this needs a parent-organization concept and an explicit domain table, never looser matching.
3. **A polled event feed as the v1 transport.** It is simple and honest, and fine for 2–5 consuming teams. Beyond that it needs revisiting.
4. **Creating a Salesforce Lead when no Account matches.** The alternative is keeping people HubSpot-only until they are sales-qualified: a cleaner Salesforce, but later visibility for Sales. Sales Ops must confirm. The RevOps rule is the place to adjust if Salesforce fills with noise.

---

## Appendix A: Vendor mapping tables

**→C** means vendor to canonical, and **C→** means canonical to vendor. "—" means not mapped in that direction.

### A.1 Salesforce ↔ canonical

**Organization ↔ Account**

| Canonical | →C | C→ | Lossy / ambiguous |
|---|---|---|---|
| `id` | cross-reference of `Account.Id` | update by `Id`, stamping `Canonical_Id__c`; upsert on `Canonical_Id__c` (External ID, unique) for a new record | 15-character IDs are normalized to 18 |
| *(merge)* | losers' deletes + `MasterRecordId` → identity merge | — | Never treated as a plain delete |
| `name` | `Name` | `Name` | A display name, not always the legal name |
| `primaryDomain` | registrable domain of `Website` | `Website`, only if empty | **Lossy:** `Website` is a free URL. Free-mail domains are rejected. |
| `industrySector` | `Industry` → sector | sector → closest value | **Lossy:** ~32 values become ~18 sectors; the original is kept in `extensions` |
| `employeeBand` | `NumberOfEmployees` → band | lower bound, only if empty | **Lossy:** an exact count becomes a band |
| `countryCode` | `BillingCountryCode`, or parsed `BillingCountry` | ISO code | **Ambiguous** when picklists are off ("UK"); unparseable values are parked |
| `lifecycleStage` | derived from Opportunities | — (v1) | No native field |

**Person ↔ Contact / Lead.** A Lead is a Person with no Organization.

| Canonical | →C | C→ | Lossy / ambiguous |
|---|---|---|---|
| `id` | cross-reference of `Contact.Id` / `Lead.Id` | upsert on `Canonical_Id__c` | After conversion, one PersonId points to both |
| `email` | `Email`, normalized | `Email` | Two records with one email → parked. Duplicate rules may block a Lead create (`DUPLICATE_RULE`). |
| `givenName` / `familyName` | `FirstName` / `LastName` | same | **Lossy:** `LastName` is required, so it is written as a flagged `"(unknown)"` |
| `jobTitle`, `phone` | `Title`, `Phone` | same | |
| `organizationId` | Contact: cross-reference of `AccountId`. Lead: none. | Contact: `AccountId` | **Lossy:** a Lead's required `Company` is free text, written from the HubSpot company name or the email domain. It is read only into `extensions` and never used for matching. |
| `lifecycleStage` | Lead `Status`: `Working - Contacted` → SALES_QUALIFIED; others → no change | `Status = Open - Not Contacted` on create | **Lossy:** "disqualified" has no stage; it is a promotion candidate (§3.5) |
| — | `IsConverted`, `ConvertedContactId` | — | Conversion is an identity link (§2) |
| — | — | `LeadSource` not written | **No canonical home:** the acquisition channel is HubSpot data, and extensions never pass between vendors |

**Deal ↔ Opportunity** (Salesforce owns, so nothing is written back)

| Canonical | →C | Lossy / ambiguous |
|---|---|---|
| `organizationId` | cross-reference of `AccountId` | |
| `name` | `Name` | |
| `amount` | `Amount` + `CurrencyIsoCode` | **Ambiguous:** with multi-currency off, the configured org currency is assumed |
| `stage` | `StageName` (A.3) | An unknown label becomes `UNCLASSIFIED`, kept in an extension, and raises an alert |
| `outcome` | `IsClosed` / `IsWon` | Read from the flags, not the label, so it survives custom stages |
| `expectedCloseDate` / `closedOn` | `CloseDate`, split by outcome | **Ambiguous:** one field means "expected" while open and "actual" once closed |
| — | CDC header `changedFields` / `nulledFields` | In an update event, a null means "not sent", not "cleared" |

### A.2 HubSpot ↔ canonical

**Organization ↔ Company**

| Canonical | →C | C→ | Lossy / ambiguous |
|---|---|---|---|
| `id` | cross-reference of the record ID | batch update by record ID, stamping `canonical_id`; batch upsert on `canonical_id` (unique property) for a new company | |
| `name` | `name` | `name` | HubSpot edits are rejected (Salesforce owns this field) |
| `primaryDomain` | `domain` | `domain` | HubSpot de-duplicates companies by domain |
| `industrySector` | `industry` (~150 values) → sector | **not written** | **Lossy:** a sector cannot be expanded back, so HubSpot's own value is left alone |
| `employeeBand` | `numberofemployees` → band | — | FILL_IF_EMPTY only |
| `lifecycleStage` | `lifecyclestage` (A.4), accepted up to SALES_QUALIFIED | `lifecyclestage` | Forward-only; a regression needs an explicit clear first |

**Person ↔ Contact**

| Canonical | →C | C→ | Lossy / ambiguous |
|---|---|---|---|
| `email` | `email` | `email` | HubSpot enforces one contact per email |
| `givenName` / `familyName` / `jobTitle` / `phone` | `firstname` / `lastname` / `jobtitle` / `phone` | same | Ownership switches with lifecycle (§2) |
| `organizationId` | primary company association | primary association (v4) | **Lossy:** HubSpot allows many companies; only the primary one maps |
| — | `hs_analytics_source`, `hubspotscore` | — | **No canonical home:** kept in `extensions.hubspot`. The score is HubSpot's own model, so it is not promoted. |

**Deal → HubSpot Deal** (a one-way mirror):

| Canonical | HubSpot property |
|---|---|
| `name` | `dealname` |
| `amount` | `amount` (with its currency) |
| `expectedCloseDate` / `closedOn` | `closedate` |
| `stage` / `outcome` | `dealstage` (A.3) |

Edits made in HubSpot to mirrored deals are audited as `REJECTED_NOT_OWNER`.

### A.3 Deal stage enum

| Salesforce `StageName` | canonical `stage` / `outcome` | HubSpot `dealstage` | Note |
|---|---|---|---|
| Prospecting | DISCOVERY / OPEN | appointmentscheduled | |
| Qualification, Needs Analysis | QUALIFICATION / OPEN | qualifiedtobuy | **Lossy merge** |
| Value Proposition, Id. Decision Makers, Perception Analysis | SOLUTION / OPEN | presentationscheduled | **Lossy merge** |
| Proposal/Price Quote | PROPOSAL / OPEN | decisionmakerboughtin | **Ambiguous:** HubSpot's name implies buy-in |
| Negotiation/Review | NEGOTIATION / OPEN | contractsent | |
| Closed Won / Closed Lost | CLOSED / WON, LOST | closedwon / closedlost | |
| *(unknown)* | UNCLASSIFIED / from `IsWon` | not written | Alert; the outcome is still correct |

HubSpot stage values are pipeline-specific internal IDs, so this table is configuration per pipeline, not code.

### A.4 Lifecycle stage enum

| Canonical | → HubSpot `lifecyclestage` | ← from HubSpot | Salesforce (derived) |
|---|---|---|---|
| SUBSCRIBER | subscriber | accepted | — |
| PROSPECT | lead | accepted | — |
| MARKETING_QUALIFIED | marketingqualifiedlead | accepted | — |
| SALES_QUALIFIED | salesqualifiedlead | accepted | Lead `Working - Contacted` |
| ACTIVE_DEAL | opportunity | **rejected** (not owner) | any OPEN deal |
| CUSTOMER | customer | **rejected** (not owner) | any WON deal |
| ADVOCATE | evangelist | accepted only if already CUSTOMER (the slice rejects it: marketing is capped at SALES_QUALIFIED) | — |
| FORMER_CUSTOMER | other | `other` is ignored (ambiguous) | — (needs billing) |
| *(unknown / custom)* | — | **parked** + alert | — |

---

## Appendix B: Operations detail

### B.1 Flow: one inbound change [slice]

Deciding and writing are separate. The core commits its decision, the vendor writes it implies and the events it publishes in **one transaction**; the dispatcher calls the vendors afterwards. A vendor outage therefore never blocks or rolls back a decision, and an event is never published for a state change that did not commit.

```mermaid
flowchart TD
    A["Vendor change<br/>CDC event / webhook / reconciliation"] --> B["Adapter: translate to canonical SourceChange"]
    B --> C{"(source, eventId)<br/>already in inbox?"}
    C -- yes --> C1["DUPLICATE: audit, ack, stop"]
    C -- no --> D["Inbox: RECEIVED"]
    D --> F{"All enum values mapped?"}
    F -- "unknown, affects decision" --> F1["PARKED_UNMAPPED_VALUE + alert"]
    F -- ok --> G{"Resolve identity"}
    G -- "xref hit / exactly 1 candidate" --> E
    G -- "0 candidates" --> G2["Create Organization<br/>OrganizationIdentified"] --> E
    G -- "2+ candidates, or one already<br/>linked in the same system" --> G3["PARKED_AMBIGUOUS_MATCH<br/>IdentityConflictDetected"]
    G -- "deal whose organization is unknown" --> G4["PARKED_MISSING_PARENT"]
    E{"Echo of our own write?<br/>origin PBC and a value we wrote"} -- yes --> E1["SKIPPED_ECHO"]
    E -- no --> H{"Newer? Different? Owner?"}
    H -- no --> H1["SKIPPED_STALE / SKIPPED_NO_CHANGE /<br/>REJECTED_NOT_OWNER + reassert the owner's value"]
    H -- yes --> I["Apply, derive lifecycle, compute target writes"]
    H1 --> K
    I --> K["One transaction: inbox status + field_state + canonical_record<br/>+ audit + outbox (vendor writes and events)"]
    K --> J["Dispatcher, after commit:<br/>target adapter call<br/>(rate-limited in production; not in the slice)"]
    J -- 2xx --> J1["DELIVERED: record the xref<br/>and the written-value hash"]
    J -- "429 / 5xx / timeout / lock" --> L{"attempts < 8?"}
    L -- yes --> L1["RETRY_SCHEDULED: backoff + jitter,<br/>never sooner than Retry-After"] -.-> J
    L -- no --> M["Outbox row DEAD_LETTERED: alert, replayable"]
    J -- "validation / permission / picklist" --> P["Outbox row PARKED_KIND:<br/>routed to whoever fixes it"]
```

### B.2 Swimlane: closed-won, Salesforce → HubSpot [slice]

```mermaid
sequenceDiagram
    autonumber
    box Salesforce side
        participant SF as Salesforce
        participant SFA as Salesforce adapter
    end
    box PBC (canonical types only)
        participant IN as Inbox
        participant CORE as Core
        participant OUT as Outbox
        participant DSP as Dispatcher
    end
    box HubSpot side
        participant HSA as HubSpot adapter
        participant HS as HubSpot
    end
    participant CON as Consumers

    SF->>SFA: OpportunityChangeEvent, IsWon true (no AccountId)
    SFA->>SF: re-read the Opportunity for AccountId
    SFA->>IN: canonical SourceChange (deal outcome WON), key transactionKey+sequenceNumber+recordId
    alt duplicate
        IN-->>SFA: DUPLICATE, audited, no-op
    else new
        IN->>CORE: process, serialized per Organization
        CORE->>CORE: resolve Organization, derive ACTIVE_DEAL to CUSTOMER
        CORE->>OUT: one transaction: inbox APPLIED + field_state + audit<br/>+ write(HubSpot, lifecycleStage=CUSTOMER) + CustomerLifecycleChanged
        OUT-->>CON: feed, at least once, ordered per subject
        DSP->>OUT: take due writes
        DSP->>HSA: apply write
        HSA->>HS: batch update company by record ID, stamping canonical_id
        alt 429, 5xx or timeout
            HS-->>HSA: 429, Retry-After 10s
            DSP->>OUT: RETRY_SCHEDULED, next attempt in at least 10s
        else 200
            DSP->>OUT: DELIVERED + xref + written-value hash
        end
    end
    HS-->>HSA: webhook: our own write echoing back (sourceId integration:appId)
    HSA->>IN: canonical change, origin PBC
    CORE->>IN: SKIPPED_ECHO (the value is one we wrote)
```

### B.3 Mechanisms

| | Salesforce | HubSpot |
|---|---|---|
| Learn about changes | CDC (Pub/Sub API) | Webhooks |
| Safety net (nightly) | REST query by `SystemModstamp` | REST search by `hs_lastmodifieddate` |
| Write | REST update by `Id` (stamping `Canonical_Id__c`); upsert on `Canonical_Id__c` for a new record | REST batch update by record ID (stamping `canonical_id`); batch upsert on `canonical_id` for a new company |

**Change detection: events first, polling as the safety net.** Both adapters emit the same canonical `SourceChange`, so the choice never reaches the core.
- **Salesforce uses CDC, not polling.** Polling cannot see deletes, merges, which fields changed or intermediate states. It has no idempotency key, and it spends the shared daily API allowance on empty polls. CDC needs no code in Sales' org.
- **HubSpot uses webhooks.** HubSpot has no change stream, and its search (about 5 requests per second, eventually consistent) is too fragile as a main path. Its webhooks are unordered and cannot be replayed, so reconciliation matters more on that side.

**Idempotency [slice].**
- **Message:** the inbox is UNIQUE on `(source, source_event_id)`. The key is CDC `transactionKey + sequenceNumber + recordId`, or the HubSpot `eventId`.
- **Effect:** the desired state is compared with `field_state` before writing, so a different message with the same meaning is `SKIPPED_NO_CHANGE`.
- **Writes:** every vendor write is keyed on the canonical ID stored in the vendor. A record the PBC linked has never carried it, so a known record is updated by its own ID and stamped; a record the PBC creates is upserted on the canonical ID, so a retry after a lost response updates it instead of creating a second. The canonical ID goes into the vendors; no vendor ID ever goes into the model.

**Ordering.** Changes are processed serially per subject; there is no global order. Late arrivals are settled by per-field source timestamps (`commitTimestamp`, `occurredAt`), which is required because HubSpot webhooks are unordered.

**Salesforce CDC edge cases.** Each becomes an explicit action, never a silent skip:
- **GAP events** carry record IDs but no values. Read as a normal update, one looks like "nothing changed" or "everything was cleared". The adapter re-fetches the records by ID instead (`REFETCHED_GAP`), and the fake source emits one in tests.
- **Overflow** (`GAP_OVERFLOW`, a transaction over about 100,000 records) queues a Bulk API reconciliation of that object from the commit time.
- **Merges** (deletes plus `MasterRecordId`) become identity merges. **Lead conversions** become identity links.
- **Formula fields** are invisible to CDC, so they are never mapped; their source fields are.

**Retries and errors [slice].**
- **Retryable:** `429`, `5xx`, timeouts, `UNABLE_TO_LOCK_ROW`, and `REQUEST_LIMIT_EXCEEDED`. The last is an HTTP 403, a classic trap.
- **Backoff:** exponential from 15 s to a 15-minute cap, with full jitter, never sooner than `Retry-After`. After 8 attempts (at most about 30 minutes, 15 typical) the write is dead-lettered. A write still pending for a record absorbs newer values for it and keeps its place, so a retried older value never lands after a newer one.
- **Anything else is parked** under a named category that tells the operator who fixes it. The categories come from HubSpot's own Salesforce connector. Once fixed, an item is replayed with one call.

| Category | Example | Fixed by |
|---|---|---|
| `PERMISSION` | `INSUFFICIENT_ACCESS_OR_READONLY`, missing scope | Salesforce admin / app owner |
| `PICKLIST` | `INVALID_OR_NULL_FOR_RESTRICTED_PICKLIST` | Mapping owner (§3.4) |
| `DUPLICATE_RULE` | `DUPLICATES_DETECTED` | Identity review queue |
| `VALIDATION` | `FIELD_CUSTOM_VALIDATION_EXCEPTION`, failing Flow | Salesforce admin with the business owner |
| `VALUE` | `STRING_TOO_LONG`, `REQUIRED_FIELD_MISSING` | Data owner |
| `NOT_FOUND` | 404, `ENTITY_IS_DELETED` | Identity reconciliation |

**Other mechanisms:**
- **Poison events hold their subject.** Later changes for that subject wait rather than skip, because CDC sends only the changed fields. Other subjects keep flowing.
- **Drift check.** Nightly reconciliation compares owned values across systems and reports `drift.cdc_missed` and `drift.value_mismatch`. Repair is an idempotent replay.
- **Rate limits.** There is one token bucket per vendor, at about 80% of its limit.
  - *HubSpot:* about 100–190 requests per 10 seconds by tier, and a daily cap. Writes use batches of 100.
  - *Salesforce:* a rolling 24-hour allowance shared across the org. The PBC watches `Sforce-Limit-Info` and backfills with Bulk API.

  The bucket lives in process memory, which is correct only with one instance (§8).
- **Partial failure.** Each flow is a series of idempotent steps whose state lives in its inbox row, so a crash resumes safely. HubSpot `207` batch responses retry only the failed items.
- **Echo suppression [slice].** Our own writes are recognised by origin (HubSpot `sourceId`, Salesforce `changeOrigin`) **and** by value hash, so a simultaneous human edit is not swallowed. The hashes of the last 8 values written to each field count, because several writes can land before their echoes return, and the echo of a superseded write is still ours.
- **Replay.** The inbox can be replayed by ID or time range, and Salesforce CDC by `replayId` within 72 hours. HubSpot webhooks cannot be replayed: they are a hint, and the nightly reconciliation is the guarantee.
- **Field visibility.** A Salesforce field hidden from the integration user reads as empty, not as an error, so FILL_IF_EMPTY would let HubSpot fill it. The adapter checks every mapped field at startup and daily, and refuses to run if any is inaccessible.

**Vendor facts to verify** before building against real orgs: CDC entitlement (the 4 objects within the default 5), GAP causes, the ~1 MB event and ~100,000-record overflow thresholds, rate-limit figures for the actual editions, and the webhook signature and retry window.

### B.4 HubSpot-facing surface

The surface sits outside `/v1`, is vendor-shaped, and goes when the adapter goes.
- **Inbound: `POST /adapters/hubspot/webhooks`**, the only path reachable from the internet.
  - It verifies the v3 signature (at most 5 minutes old, our `portalId`).
  - It stores each event in the inbox keyed on `(hubspot, eventId)` and commits before answering `200`. No matching happens first.
  - It answers `401` for a bad signature, and `503` when the store is down so HubSpot retries.
- **Outbound:** batch update by record ID, batch upsert on `idProperty=canonical_id` for new companies, batch read, search for reconciliation, and v4 associations for the deal mirror.
- **Setup:** a PBC-owned app with the contacts, companies and deals scopes, and a unique `canonical_id` property on each object. While the native connector still runs, every field the PBC writes is set to "Don't sync" there.
