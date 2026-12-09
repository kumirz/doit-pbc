# DESIGN: Customer Identity & Lifecycle PBC

Status: v1. The working slice (Part B) builds what is marked **[slice]**; the rest is designed, not built. Mapping tables are in Appendix A; the processing flow and closed-won swimlane in Appendix B.

## 1. Capability definition

**Customer Identity & Lifecycle.** A business user would say: *"It knows who every organization and person we deal with is, whichever tool they first showed up in, and how far each has come with us, from first contact to customer. When a deal is won, everyone hears about it once, the same way."* Sync is the mechanism, not the capability: the capability is **one identity and one lifecycle stage per organization and person**, available to any team. v1 covers closed-won (built in the slice) and lead conversion (designed).

**Out of scope:** a customer master (the vendors keep their records); pipeline and forecasting; campaigns, scoring and consent (consent is never synced); working Leads inside Salesforce (the PBC creates them and follows their conversion, but never assigns or qualifies them); activities and emails; fuzzy de-duplication and enrichment.

## 2. Boundaries and ownership

Ownership is decided **per field, not per record**: a whole-record "Salesforce wins" or "last write wins" is what produced "nobody knows who wins". Each field has one policy. **OWNED_BY(system):** only the owner's changes apply; others are rejected, overwritten on the next write, and audited `REJECTED_NOT_OWNER` (until the owner holds a record, another system's value is accepted provisionally). **FILL_IF_EMPTY(primary, secondary):** the secondary may set it only while the primary has none. **DERIVED:** the PBC computes it; no vendor may set it. Under every policy, an older change is `SKIPPED_STALE`, and a value equal to the current one is `SKIPPED_NO_CHANGE`: agreement is not a conflict.

| Entity / fields | Source of truth | Policy | Why |
|---|---|---|---|
| Organization: name, domain, industry | Salesforce | OWNED_BY(SF) | Sales maintains accounts; industry drives territories, so HubSpot neither fills nor receives it |
| Organization: size, country | Salesforce | FILL_IF_EMPTY(SF, HubSpot) | HubSpot enrichment helps only where Sales left a gap |
| Person: name, title, phone | HubSpot, then Salesforce once there is an active deal | OWNED_BY, switching on lifecycle | Marketing knows people first; once Sales engages, the rep knows more |
| Person: email | Neither: the identity key | Identity event | A collision goes to review, never a silent overwrite |
| Deal | Salesforce | OWNED_BY(SF), mirrored one way | The pipeline and contract live there |
| **Lifecycle stage** | **The PBC** | DERIVED | HubSpot sees marketing signals, Salesforce sees deals; neither sees the whole journey |
| Consent / cross-references | HubSpot / the PBC | Not synced / owned | A legal record / the only place both IDs are known |

**Lifecycle [slice]:** `stage = max(marketingStage, salesStage)`, forward only. HubSpot's stage counts up to `SALES_QUALIFIED`; an open deal gives `ACTIVE_DEAL`, a won deal `CUSTOMER`. A regression (a cancelled contract) is an audited RevOps command; if HubSpot shows a later stage, the PBC flags `TARGET_AHEAD` rather than write backwards.

**Identity matching.** Organizations **[slice]**: cross-reference, then normalized domain (free-mail never matches). Two candidates, or one already linked elsewhere in the same system, park as `PARKED_AMBIGUOUS_MATCH` with `IdentityConflictDetected`: nothing is merged on a guess. People (designed): cross-reference → Contact by email → Lead by email → Account by domain → else create a Lead, for whoever a RevOps rule sends to Sales. Lead conversion is an identity link, not a delete and a create. Vendor deletes retire only that system's cross-reference; only privacy erasure cascades.

## 3. Canonical schema and shared vocabulary

### 3.1 Glossary

| Term | Definition (both teams should accept) |
|---|---|
| **Organization** | A company or institution we market to, sell to or serve, identified by its web domain. |
| **Person** | An individual we can contact, identified by email, who may belong to one Organization. |
| **Deal** | A commercial opportunity with one Organization, with a value, a stage and an outcome: Open, Won (contract signed) or Lost. |
| **Lifecycle stage** | The furthest point reached with us: *Subscriber* (opted in) < *Prospect* (showed interest) < *Marketing-qualified* (met Marketing's agreed threshold) < *Sales-qualified* (accepted by Sales) < *Active deal* (has an open Deal) < *Customer* < *Advocate* (refers us). |
| **Customer** | An Organization, or a Person at one, with at least one Won Deal: **a signed contract**. |

| Disputed word | Sales means | Marketing means | Resolution |
|---|---|---|---|
| **lead** | A person with no Account | Anyone who filled a form | **Retired.** A lead is a *Person* at an early stage; a Salesforce Lead stays inside the adapter. |
| **customer** | Signed contract | Anyone who bought anything, trial upgrades included | **Customer = signed contract**, the one fact v1's sources record reliably. Marketing's concept is **Buyer** (any paid Agreement), once billing arrives (§8). The vocabulary owner decides (§3.4). |
| **qualified** | Accepted by Sales | Hit the score threshold | **Never bare:** *Marketing-* or *Sales-qualified*. |
| **account / contact / opportunity** | Salesforce objects | ABM target / anyone / deal | **Retired:** *Organization*, *Person*, *Deal*. |

### 3.2 Canonical data model [slice]

Machine-readable: `schema/canonical/v1/*.schema.json`, mirrored by Go types. Every ID is PBC-issued; vendor IDs live only in the cross-reference store.

```
Organization  id "org_<ULID>" · name · primaryDomain? · industrySector? · employeeBand?
              countryCode? (ISO 3166-1) · lifecycleStage · extensions          has 0..n Persons, Deals
Person        id "per_<ULID>" · email · givenName? · familyName? · jobTitle? · phone? (E.164)
              organizationId? · lifecycleStage · extensions
Deal          id "deal_<ULID>" · organizationId · name · amount? {currency, minorUnits}
              stage · outcome OPEN|WON|LOST · expectedCloseDate? · closedOn? · extensions

LifecycleStage  SUBSCRIBER < PROSPECT < MARKETING_QUALIFIED < SALES_QUALIFIED < ACTIVE_DEAL
                < CUSTOMER < ADVOCATE ; FORMER_CUSTOMER (needs billing)
DealStage       DISCOVERY | QUALIFICATION | SOLUTION | PROPOSAL | NEGOTIATION | CLOSED | UNCLASSIFIED
IndustrySector  ~18 neutral sectors (TECHNOLOGY, FINANCIAL_SERVICES, …, OTHER): neither vendor's list
```

### 3.3 Mappings, versioning and vendor-specific data

- **Mappings** (Appendix A, both directions): Salesforce has no lifecycle field; ten deal stages collapse into six; industry is lossy both ways, so it is never written to HubSpot. An **unknown vendor value [slice]** that affects a decision parks the change (`PARKED_UNMAPPED_VALUE`, alert); otherwise it is kept and the change proceeds.
- **Versioning:** semver, major in API paths and each event's `schemaVersion`. Minor is additive (consumers must tolerate unknown fields and values; new enum values are announced two weeks ahead). Major is breaking and dual-published for 90 days. Changes are a PR to `schema/`; the **vocabulary owner** (RevOps, with Sales Ops and Marketing Ops reviewing) decides meaning, the tech lead the technical side.
- **Vendor-specific data** goes in `extensions`, namespaced by system (`extensions.hubspot.originalSource`), outside the stability guarantee and never read by core logic. It is **promoted** when two consumers need it or two systems have a counterpart, and the vocabulary owner agrees a neutral name.

## 4. Contracts

The public surface takes and returns canonical types only. **No vendor names or IDs appear in it.**

| API | Used by | Purpose |
|---|---|---|
| `GET /v1/organizations/{id}` (or `?domain=`), `GET /v1/people/{id}` (or `?email=`) | CS, Billing, Support | Reads from the PBC's own table, so they work while a vendor is down |
| `POST /v1/people:identify` (`Idempotency-Key`) | Product signup | Registers a person |
| `GET /v1/events?after={cursor}` | All consumers | The event feed |
| `GET /v1/…/{id}/history` **[slice, as a CLI]**, `/v1/admin/…` | Operators | Decision trail; replay and identity conflicts |

**Events:** at least once, ordered per subject, each with a stable `eventId` to deduplicate on; each consumer keeps its own cursor. Published: `CustomerLifecycleChanged` **[slice]** (`previousStage`, `stage`, `reason`), `DealWon` / `DealLost`, `OrganizationIdentified` / `PersonIdentified`, `IdentitiesMerged`, `IdentityRetired`, `IdentityConflictDetected`.

```json
{ "eventId": "01JF8Z3W…", "eventType": "CustomerLifecycleChanged", "schemaVersion": "1.0", "sequence": 7,
  "subject": { "type": "Organization", "id": "org_01JF8Y2C…" }, "occurredAt": "2026-12-09T10:15:02Z",
  "data": { "previousStage": "ACTIVE_DEAL", "stage": "CUSTOMER", "reason": { "kind": "DEAL_WON", "dealId": "deal_01JF8X0A…" } } }
```

**Consumed** only by adapters: Salesforce CDC (Opportunity, Account, Contact, Lead) and HubSpot webhooks (on a signed endpoint outside `/v1`); each becomes a canonical `SourceChange`. **Vendor-blind:** CS starts onboarding on `stage=CUSTOMER` and reads the name from `/v1/organizations/{id}`, with no CRM concept in its code. Replacing HubSpot changes one adapter and one mapping table, and nothing in CS.

## 5. Data it owns

SQLite in v1, Postgres in production. **Inbox, state and outbox share one database**, so each change commits in one transaction: record the event, update the state, queue the writes and events. A broker would add a dual write and still deliver at least once; at thousands of changes a day it buys nothing yet.

| Table | Holds |
|---|---|
| `inbox` **[slice]** | Every inbound change, UNIQUE on `(source, source_event_id)`, with status and reason (`PARKED_*` if undecidable) |
| `outbox` **[slice]** | Vendor writes and events; writes end `DELIVERED`, `PARKED_*` or `DEAD_LETTERED` |
| `identity_xref`, `identity_keys` **[slice]** | Canonical ID ↔ vendor record; normalized emails and domains |
| `field_state`, `lifecycle_state` **[slice]** | Per field: last source timestamp and hashes of values *we* wrote; the derived stage and its facts |
| `audit_log` **[slice]** | One row per decision, with a reason |
| `canonical_record`, `identity_conflicts`, checkpoints | API read table; ambiguous matches; CDC replay and reconciliation positions |

No table is keyed on a vendor name, so a new system adds rows, not tables. **Not stored:** vendor records, unmapped vendor fields, deal history, activities, consent.

## 6. Failure and operations

Path: adapter → `SourceChange` → inbox → core → outbox → dispatcher (Appendix B). Decisions commit first; vendors are called afterwards, so an outage never blocks or rolls back a decision.

- **Idempotency [slice].** The inbox key (CDC `transactionKey + sequenceNumber + recordId`, HubSpot `eventId`) makes a redelivery a no-op; an effect check skips a repeat of the same meaning; every write is keyed on the canonical ID stored in the vendor, so a retry cannot duplicate. Our own writes echo back and are recognised by origin **and** value hash, so a simultaneous human edit is not swallowed.
- **Ordering.** Serial per subject, no global order. Per-field source timestamps settle late arrivals (HubSpot webhooks are unordered); pending writes are coalesced per record, so a retry never overtakes a newer value.
- **Retries [slice].** `429`, `5xx`, timeouts, lock errors and `REQUEST_LIMIT_EXCEEDED` (an HTTP 403) retry with jittered backoff, never sooner than `Retry-After`; after 8 attempts (about 30 minutes) a write is dead-lettered. Other errors park under a category naming who fixes it (`PERMISSION`, `PICKLIST`, `VALIDATION`, …).
- **Rate limits.** A token bucket per vendor at about 80% of its limit, batch writes, and the PBC's own share of Salesforce's org-wide daily allowance.
- **Replay and missed changes.** Inbox replay by ID or time; CDC replay within 72 hours. HubSpot webhooks cannot be replayed, so a nightly modified-since reconciliation on both sides is the guarantee and the drift check. A CDC GAP event triggers a re-read, never an update.

**How an operator finds out.** Every inbox row and write must reach a terminal state. Alerts fire on a row not terminal after an hour (so nothing drops silently), any dead letter or unmapped value, a conflict open over a business day, rate headroom under 20%, and drift. `history <record>` **[slice]** answers "why is this different in HubSpot?" with each decision, its reason and source event; `parked` **[slice]** lists what needs a person.

| We promise | We do not promise |
|---|---|
| At-least-once processing, every change ending in a visible state | Exactly-once delivery (effects are idempotent instead) |
| No duplicates for identities the PBC matched; per-subject order | De-duplicating records people create directly; global order |
| Convergence in minutes while vendors are healthy; recovery via replay or reconciliation | A time bound while a vendor is down; Salesforce changes older than 72 h without a resync |

## 7. PBC versus the alternatives

| Option | Gain | Lose |
|---|---|---|
| **(a) Fix the script** | Cheapest | No root cause fixed: no shared vocabulary or ownership; every new team still connects to the vendors |
| **(b) iPaaS** (MuleSoft, Workato) | Prebuilt connectors and retries; fastest first flow | Ownership and vocabulary scattered across recipes; weak consumer contracts; per-task pricing |
| **(c) Fine-grained microservices** | Independent scaling and deploys | Matching and lifecycle need the same data in one transaction; splitting buys distributed consistency problems |
| **PBC** | One owner of vocabulary, ownership and identity; stable contracts; swappable vendors | A service to build, run and staff, and governance to keep alive |

HubSpot's native connector is the fourth option anyone will ask about: no code, but it polls, lets the latest edit win, and gives other teams no contract. **Recommendation: a PBC**, as one Go service owning its store. **What would change my mind:** an iPaaS team with SLAs already exists (build the adapters there: a PBC is a boundary, not a runtime); one part needs its own scaling (split out only that); Sales and Marketing are the only consumers (use the native connector with a rule per field; the fifth symptom is what justifies a PBC).

## 8. Evolution

**A third system is one new adapter** behind the existing seams (`ports.Source`, `ports.Writer`): a change source, a modified-since query, a mapping table, a writer keyed on the canonical ID, and ownership rows. Inbox, outbox, matching, lifecycle and contracts do not change. **Billing** maps its customer to an **Organization** and its contact to a **Person**, and brings one neutral concept, **Agreement** `{kind: CONTRACT | SUBSCRIPTION | SELF_SERVE_PURCHASE, status, startedOn, endedOn}`, never `plan_id`. That makes **Buyer** and **FORMER_CUSTOMER** derivable; billing owns Agreements and nothing else. **Syncing Salesforce Leads to HubSpot** is configuration, since Leads are already Persons, plus one decision for Marketing and Legal: Sales-created Leads never gave marketing consent.

**At 100×, in order:** vendor API budgets break first (coalesce, batch, Bulk API for backfills); then HubSpot search for matching (match from local `identity_keys`); then SQLite's single writer (Postgres, workers partitioned by subject, an outbox relay to a log, a shared rate limiter); then human review queues (better keys, less junk at the source).

## 9. Decisions I am least sure about

1. **Person ownership switching on lifecycle:** right in principle, hard to explain. The fallback is Salesforce as fixed owner.
2. **Domain as the Organization key:** subsidiaries and shared domains break it. v1 parks them; at scale it needs parent organizations, never looser matching.
3. **Creating a Salesforce Lead when no Account matches**, rather than waiting until sales-qualified. Sales Ops must confirm.

---

## Appendix A: Vendor mapping tables

**→C** is vendor to canonical, **C→** canonical to vendor; "—" means not mapped that way. Every lossy value keeps the original in `extensions`.

### A.1 Salesforce ↔ canonical

**Organization ↔ Account**

| Canonical | →C | C→ | Lossy / ambiguous |
|---|---|---|---|
| `id` | cross-reference of `Account.Id` | update by `Id` stamping `Canonical_Id__c`; upsert on `Canonical_Id__c` if new | 15-character IDs normalized to 18 |
| `name` | `Name` | `Name` | A display name, not always the legal name |
| `primaryDomain` | registrable domain of `Website` | `Website`, only if empty | **Lossy:** `Website` is a free URL; free-mail rejected |
| `industrySector` | `Industry` → sector | — | **Lossy:** ~32 values become ~18 sectors |
| `employeeBand` | `NumberOfEmployees` → band | lower bound, if empty | **Lossy:** a count becomes a band |
| `countryCode` | `BillingCountryCode` or parsed `BillingCountry` | ISO code | **Ambiguous** without picklists ("UK"); unparseable values park |
| `lifecycleStage` | derived from Opportunities | — | No native field |

**Person ↔ Contact / Lead** (a Lead is a Person with no Organization)

| Canonical | →C | C→ | Lossy / ambiguous |
|---|---|---|---|
| `email` | `Email`, normalized | `Email` | Two records, one email → parked; duplicate rules may block a create |
| `givenName` / `familyName` | `FirstName` / `LastName` | same | **Lossy:** `LastName` is required, so a missing one is written as flagged `"(unknown)"` |
| `jobTitle`, `phone` | `Title`, `Phone` | same | |
| `organizationId` | Contact `AccountId`; Lead none | Contact `AccountId` | **Lossy:** a Lead's required `Company` is free text, never used for matching |
| `lifecycleStage` | Lead `Status` `Working - Contacted` → SALES_QUALIFIED | `Open - Not Contacted` on create | **Lossy:** "disqualified" has no stage |
| — | `IsConverted`, `ConvertedContactId` | — | Conversion is an identity link |

**Deal ← Opportunity** (Salesforce owns it; nothing is written back)

| Canonical | →C | Lossy / ambiguous |
|---|---|---|
| `organizationId`, `name` | `AccountId` (re-read: CDC updates omit it), `Name` | |
| `amount` | `Amount` + `CurrencyIsoCode` | **Ambiguous:** without multi-currency, the org currency is assumed |
| `stage` | `StageName` (A.3) | Unknown label → `UNCLASSIFIED` + alert |
| `outcome` | `IsClosed` / `IsWon` on the whole record | Read from the flags, not the label, so it survives custom stages |
| `expectedCloseDate` / `closedOn` | `CloseDate`, split by outcome | **Ambiguous:** one field means expected, then actual |

### A.2 HubSpot ↔ canonical

**Organization ↔ Company**

| Canonical | →C | C→ | Lossy / ambiguous |
|---|---|---|---|
| `id` | cross-reference of the record ID | batch update by ID stamping `canonical_id`; batch upsert on `canonical_id` if new | |
| `name`, `primaryDomain` | `name`, `domain` | same | HubSpot edits rejected (Salesforce owns them) |
| `industrySector` | `industry` (~150 values) → sector | **not written** | **Lossy:** a sector cannot be expanded back |
| `employeeBand` | `numberofemployees` → band | — | FILL_IF_EMPTY only |
| `lifecycleStage` | `lifecyclestage` (A.4), up to SALES_QUALIFIED | `lifecyclestage` | Forward only; a regression needs a clear first |

**Person ↔ Contact**

| Canonical | →C | C→ | Lossy / ambiguous |
|---|---|---|---|
| `email`, `givenName`, `familyName`, `jobTitle`, `phone` | `email`, `firstname`, `lastname`, `jobtitle`, `phone` | same | HubSpot enforces one contact per email |
| `organizationId` | primary company association | primary association | **Lossy:** many companies allowed; only the primary maps |
| — | `hs_analytics_source`, `hubspotscore` | — | **No canonical home:** `extensions.hubspot`; the score is HubSpot's own model |

**Deal → HubSpot Deal** (one-way mirror): `name` → `dealname`, `amount` → `amount`, `expectedCloseDate`/`closedOn` → `closedate`, `stage`/`outcome` → `dealstage` (A.3).

### A.3 Deal stage enum

| Salesforce `StageName` | canonical `stage` / `outcome` | HubSpot `dealstage` | Note |
|---|---|---|---|
| Prospecting | DISCOVERY / OPEN | appointmentscheduled | |
| Qualification, Needs Analysis | QUALIFICATION / OPEN | qualifiedtobuy | **Lossy merge** |
| Value Proposition, Id. Decision Makers, Perception Analysis | SOLUTION / OPEN | presentationscheduled | **Lossy merge** |
| Proposal/Price Quote | PROPOSAL / OPEN | decisionmakerboughtin | **Ambiguous:** HubSpot's name implies buy-in |
| Negotiation/Review | NEGOTIATION / OPEN | contractsent | |
| Closed Won / Closed Lost | CLOSED / WON, LOST | closedwon / closedlost | |
| *(unknown)* | UNCLASSIFIED / from `IsWon` | not written | Alert; the outcome is still right |

HubSpot stage values are pipeline-specific IDs, so this is configuration per pipeline, not code.

### A.4 Lifecycle stage enum

| Canonical | → HubSpot `lifecyclestage` | ← from HubSpot | Salesforce (derived) |
|---|---|---|---|
| SUBSCRIBER / PROSPECT / MARKETING_QUALIFIED | subscriber / lead / marketingqualifiedlead | accepted | — |
| SALES_QUALIFIED | salesqualifiedlead | accepted | Lead `Working - Contacted` |
| ACTIVE_DEAL | opportunity | **rejected** (not owner) | any open deal |
| CUSTOMER | customer | **rejected** (not owner) | any won deal |
| ADVOCATE | evangelist | rejected in v1 (marketing is capped at SALES_QUALIFIED) | — |
| FORMER_CUSTOMER | other | `other` ignored (ambiguous) | — (needs billing) |
| *(unknown / custom)* | — | **parked** + alert | — |

## Appendix B: Flows

### B.1 One inbound change [slice]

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
    K --> J["Dispatcher, after commit:<br/>target adapter call"]
    J -- 2xx --> J1["DELIVERED: record the xref<br/>and the written-value hash"]
    J -- "429 / 5xx / timeout / lock" --> L{"attempts < 8?"}
    L -- yes --> L1["RETRY_SCHEDULED: backoff + jitter,<br/>never sooner than Retry-After"] -.-> J
    L -- no --> M["Outbox row DEAD_LETTERED: alert, replayable"]
    J -- "validation / permission / picklist" --> P["Outbox row PARKED_KIND:<br/>routed to whoever fixes it"]
```

### B.2 Closed-won, Salesforce → HubSpot [slice]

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

### B.3 Vendor facts to verify first

The design and the fakes follow vendor documentation, not a real org or portal. Before building against real systems, verify: CDC entitlement for the four objects; GAP causes and the ~1 MB event and ~100,000-record overflow thresholds; `REQUEST_LIMIT_EXCEEDED` as a 403; HubSpot rate limits for the actual tier and its `Retry-After`; the `sourceId` format on webhooks for our own writes; the batch update and upsert endpoints; and the webhook signature and retry window.
