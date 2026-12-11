# Demo walkthrough: what runs underneath `pbc demo`

`go run ./cmd/pbc demo`, run from `code/`, replays two stories against fake Salesforce and HubSpot in eleven
numbered steps: Acme's road to a closed-won customer (steps 1 to 7), then Globex, which Marketing creates in HubSpot before Sales has an Account (steps 8 to 11); add `--step` to have it wait for Enter before each one, and `--verbose` to print each vendor event, the adapter's translation steps, and every row it created or updated, in the canonical tables and in the sync bookkeeping (inbox, outbox, field state, audit log). Each step is **one vendor change** travelling through the same pipeline. This page
follows each one: where it went, what every stage decided, and which rows it left in SQLite.

It was written from a fresh run and from reading the code each step runs; the line references were last
checked against commit `e23dcbb` (branch `feat/demo-hubspot-first`). Ids, trace ids and timestamps change on every run.

- [Reading `demo --verbose`](#reading-demo---verbose)
- [The pipeline every step goes through](#the-pipeline-every-step-goes-through)
- [Where each step stopped](#where-each-step-stopped)
- [Step 1: Account created](#step-1-account-created)
- [Step 2: HubSpot links](#step-2-hubspot-links)
- [Step 3: Deal opens](#step-3-deal-opens)
- [Step 4: Closed Won and a 429](#step-4-closed-won-and-a-429)
- [Step 5: Redelivery](#step-5-redelivery)
- [Step 6: Rename rejected](#step-6-rename-rejected)
- [Step 7: Echoes dropped](#step-7-echoes-dropped)
- [Steps 8 to 11: HubSpot first, then Salesforce owns it](#steps-8-to-11-hubspot-first-then-salesforce-owns-it)
- [Inspecting the result](#inspecting-the-result)

## How to read the diagrams

Each step has a **swimlane**: who talked to whom, in order. The lanes are Salesforce, the adapters,
the core, SQLite, the dispatcher and HubSpot. **The shaded block is one SQLite transaction:** nothing
inside it reaches a vendor until it commits. What each step did at every stage of the pipeline is in
[Where each step stopped](#where-each-step-stopped) and in the step's stage table.

## Reading `demo --verbose`

`go run ./cmd/pbc demo --step --verbose` is the way to present a step and its data together. `--step`
stops before each step behind a one-line summary (`Press Enter for step 4: The deal is Closed Won, so
the Organization becomes a CUSTOMER; HubSpot answers 429 once`). `--verbose` prints, for every change
the step feeds in:

| Part | What it shows |
| --- | --- |
| `vendor event (…)` | The Salesforce CDC event or HubSpot webhook exactly as it arrives, before the adapter sees it. |
| `adapter translation (…)` | One line per mapping: the vendor value, `→`, the canonical value, and why. Re-reads show here too (`event has no AccountId → re-read Opportunity …`), and so do values left out (`canonical_id … → (ignored)`). |
| outcome line | `salesforce Opportunity 006Hs00000AcmeQ1AAC → APPLIED`: what the core decided for the whole change. |
| `canonical database:` | The rows the change wrote to `canonical_record` (one table per entity type, JSON fields spread into columns), `lifecycle_state`, `identity_xref` and `identity_keys`, or `no canonical change`. |
| `sync bookkeeping:` | The rows it wrote to `inbox`, `outbox (EVENT)`, `outbox (VENDOR_WRITE)`, `field_state`, `audit_log` and `identity_conflicts`. |
| `dispatcher: …` | After a dispatcher run: the writes still pending and what the fake HubSpot company now holds, then a `sync bookkeeping:` part with the outbox, `field_state` and audit rows that run changed. |

How to read the tables:

- **`op`** says what happened to the row: `+` inserted, a `was` row followed by its `now` row for an
  update, `-` removed. Rows the change did not touch are not printed.
- **Columns are the real SQLite columns**, so a table can be checked with `sqlite3 pbc.db`. JSON
  columns are spread out: `canonical_record.fields` becomes one column per field, an event's `data`
  becomes `data.<key>`, a vendor write's fields `fields.<field>`, an audit entry's detail
  `detail.<key>`. `field_state.written_hash` shows the first 8 characters of each hash, newest first.
- **Timestamps show what this change did:** an inserted row shows `created_at`, an updated row
  `updated_at`, and a column no row uses is dropped. `updated_at` moves only when content changes,
  which is why a rejected edit or an echo leaves the canonical tables alone.
- **Values over 32 characters are cut** with `…` in the middle. `org_…` and `deal_…` ids are 30 or 31
  characters, so they always print whole and can be followed from table to table.
- **Tables wrap to the terminal.** A table wider than the window continues in a table titled
  `(continued)` that repeats `op` and the key column. `--width N` wraps at N columns and `--width 0`
  never wraps (for `| less -S`).

## The pipeline every step goes through

```mermaid
flowchart LR
  E["Vendor event<br/>CDC or webhook"] --> A["Adapter<br/>translate to canonical"]
  A --> I["Inbox<br/>unique source + event id"]
  subgraph TX["One SQLite transaction"]
    I --> ID["Identity<br/>xref, then domain"]
    ID --> O["Ownership<br/>per-field owner"]
    O --> L["Lifecycle<br/>forward-only max"]
    L --> C["Commit<br/>audit, outbox writes, events"]
  end
  C --> D["Dispatcher<br/>retry, backoff, dead letter"]
  D --> H["HubSpot"]
  H -. echo webhook .-> A
```

The core decides everything inside one transaction ([`core/processor.go:41-62`](../code/core/processor.go#L41-L62)).
Vendor writes and events are rows in the outbox, committed with the decision. The dispatcher sends
the writes only after that commit ([`core/dispatcher.go:50-66`](../code/core/dispatcher.go#L50-L66)).

## Where each step stopped

| Step | Event | Adapter | Inbox | Identity | Ownership | Lifecycle | Commit | Dispatcher | HubSpot | Outcome |
| --- | :-: | :-: | :-: | :-: | :-: | :-: | :-: | :-: | :-: | --- |
| 1. Account created | ● | ● | ● | ● | ● | ○ | ● | · | · | `APPLIED` |
| 2. HubSpot links | ● | ● | ● | ● | **◆** | ● | ● | ● | ● | `APPLIED` |
| 3. Deal opens | ● | ● | ● | ● | ● | ● | ● | ● | ● | `APPLIED` |
| 4. Closed Won and a 429 | ● | ● | ● | ● | ● | ● | ● | **◆** | ● | `APPLIED` |
| 5. Redelivery | ● | ● | **◆** | · | · | · | ○ | · | · | `DUPLICATE` |
| 6. Rename rejected | ● | ● | ● | ● | **◆** | ○ | ● | ● | ● | `REJECTED_NOT_OWNER` |
| 7. Echoes dropped | ● | ● | ● | ● | **◆** | ○ | ○ | · | · | `SKIPPED_ECHO` |
| 8. HubSpot creates Globex | ● | ● | ● | ● | **◆** | ● | ● | ● | ● | `APPLIED` (provisional) |
| 9. HubSpot renames it | ● | ● | ● | ● | **◆** | ○ | ● | · | · | `APPLIED` (provisional) |
| 10. Salesforce takes over | ● | ● | ● | ● | **◆** | ○ | ● | ● | ● | `APPLIED` |
| 11. Rename rejected | ● | ● | ● | ● | **◆** | ○ | ● | ● | ● | `REJECTED_NOT_OWNER` |

● did work, **◆** the step's deciding moment, ○ passed with nothing to do, · not reached.

---

## Step 1: Account created

**Salesforce reports Acme first, so the PBC mints its own id.** A Salesforce Account becomes a new
Organization with a PBC id, a cross-reference and a domain key. HubSpot is not written: nothing is
linked there yet, and there is no lifecycle stage to send.

```mermaid
sequenceDiagram
  autonumber
  participant SF as Salesforce
  participant AD as Adapters
  participant CO as Core
  participant DB as SQLite
  participant DI as Dispatcher
  participant HS as HubSpot
  SF->>AD: CDC CREATE Account 001Hs000034AcmeAAA
  AD->>AD: Website to acme.com, Industry to a sector
  AD->>CO: SourceChange
  rect rgba(143, 211, 255, 0.25)
    CO->>DB: inbox insert, new key
    CO->>DB: look up xref and domain key: no match
    CO->>DB: CREATED org, xref, domain key
    CO->>DB: 5 fields APPLIED, audit rows
    CO->>DB: outbox: pbc.OrganizationIdentified
    Note over CO,DB: commit. No write queued: HubSpot is not linked yet
  end
```

| Stage | What happened | Code |
| --- | --- | --- |
| Vendor event | CDC `CREATE` on Account `001Hs000034AcmeAAA`, replayed from `account_create.json`. | [`cmd/pbc/main.go:664-668`](../code/cmd/pbc/main.go#L664-L668) |
| Adapter | Website `https://www.acme.com/en` is normalised to `acme.com`. Industry `Technology` becomes a canonical sector; the raw value is kept in extensions. | [`adapters/salesforce/translate.go:205-208`](../code/adapters/salesforce/translate.go#L205-L208) |
| Inbox | New row keyed on `(salesforce, 0004c3e1-…:1:001Hs000034AcmeAAA)`: transaction key, sequence number and record id. | [`store/inbox.go:25-31`](../code/store/inbox.go#L25-L31) |
| Identity | No cross-reference and no organization with domain acme.com, so `CREATED`: a new `org_…` id, its xref, its domain key and `pbc.OrganizationIdentified`. | [`core/identity.go:36-38`](../code/core/identity.go#L36-L38), [`core/identity.go:65-78`](../code/core/identity.go#L65-L78) |
| Ownership | Five fields `APPLIED`: name, domain, industry, country and employee band. Salesforce owns the first three. | [`core/ownership.go:112-185`](../code/core/ownership.go#L112-L185) |
| Lifecycle | No marketing stage and no deal yet, so the stage stays empty: no event and nothing to send. | [`core/lifecycle.go:58-64`](../code/core/lifecycle.go#L58-L64) |
| Commit | The audit rows and one event commit together. No vendor write: fields are only pushed to a HubSpot record the PBC has linked. | [`core/processor.go:161-168`](../code/core/processor.go#L161-L168) |
| Dispatcher | Nothing is queued, so the demo does not run the dispatcher after this step. | |
| HubSpot | Untouched: company 9001 still says Acme, salesqualifiedlead. | |

**Rows it leaves in SQLite**

| Table | What |
| --- | --- |
| `inbox` | 1 row, `APPLIED` |
| `identity_xref` | salesforce Account → org |
| `identity_keys` | domain acme.com → org |
| `canonical_record` | the organization, with 5 field states |
| `lifecycle_state` | 1 row, stage empty |
| `audit_log` | `CREATED`, then 5 `APPLIED` |
| `outbox` | 1 `EVENT` (`pbc.OrganizationIdentified`), no write |

> **Say it like this:** Salesforce is first, so the PBC creates Acme under its own id. HubSpot hears
> nothing yet, because the PBC only pushes to a HubSpot record it has linked.

**In `demo --verbose`:** the translation lists every mapped field (`Website "https://www.acme.com/en" →
primaryDomain acme.com`, `NumberOfEmployees 120 → employeeBand B51_200`, …). Under `canonical
database` all four tables have one `+` row showing only `created_at`. Under `sync bookkeeping` you
see the `inbox` row (`ORGANIZATION_OBSERVED`, `APPLIED`), one `pbc.OrganizationIdentified` event, five
`field_state` rows with Salesforce as their source, and six `audit_log` rows.

---

## Step 2: HubSpot links

**HubSpot's company links by domain, and Salesforce's name wins.** The HubSpot company joins the same
Organization by domain. Marketing's spelling is rejected and the owner's value written back, while
Marketing's stage counts as a signal and qualifies Acme.

```mermaid
sequenceDiagram
  autonumber
  participant SF as Salesforce
  participant AD as Adapters
  participant CO as Core
  participant DB as SQLite
  participant DI as Dispatcher
  participant HS as HubSpot
  HS->>AD: webhook company.creation 1001, no properties
  AD->>HS: GET /crm/v3/objects/companies/9001
  HS-->>AD: name Acme, domain acme.com, salesqualifiedlead
  AD->>CO: SourceChange, marketing stage SALES_QUALIFIED
  rect rgba(143, 211, 255, 0.25)
    CO->>DB: inbox insert, new key
    CO->>DB: domain acme.com matches one org: LINKED
    Note over CO: name Acme REJECTED_NOT_OWNER, Salesforce owns it
    CO->>DB: marketing stage APPLIED, within the cap
    CO->>DB: lifecycle none to SALES_QUALIFIED
    CO->>DB: outbox: 1 write, 2 events with one trace_id
  end
  DI->>HS: POST batch/update 9001: name Acme Inc, stage, canonical_id
  HS-->>DI: 200 OK
  DI->>DB: DELIVERED, store value hashes for echo detection
```

| Stage | What happened | Code |
| --- | --- | --- |
| Vendor event | `company.creation` webhook `1001` for company 9001. A creation webhook carries no properties. | [`cmd/pbc/main.go:669-676`](../code/cmd/pbc/main.go#L669-L676), [`adapters/hubspot/translate.go:117-123`](../code/adapters/hubspot/translate.go#L117-L123) |
| Adapter | Re-reads `GET /crm/v3/objects/companies/9001`: name Acme, domain acme.com, lifecyclestage salesqualifiedlead, which maps to the marketing stage `SALES_QUALIFIED`. | [`adapters/hubspot/translate.go:97-134`](../code/adapters/hubspot/translate.go#L97-L134) |
| Inbox | New row keyed on `(hubspot, 1001)`. | [`store/inbox.go:25-31`](../code/store/inbox.go#L25-L31) |
| Identity | Company 9001 has no xref. Domain acme.com matches one organization with no HubSpot record yet, so `LINKED` and a second `pbc.OrganizationIdentified`. | [`core/identity.go:39-41`](../code/core/identity.go#L39-L41) |
| **Ownership** | Name `Acme` is `REJECTED_NOT_OWNER`: Salesforce owns it and has a record, so `Acme Inc` is queued back. Domain is unchanged. The marketing stage is `APPLIED`, as it is within the `SALES_QUALIFIED` cap. | [`core/ownership.go:130-138`](../code/core/ownership.go#L130-L138), [`core/ownership.go:190-200`](../code/core/ownership.go#L190-L200), [`core/lifecycle.go:29-38`](../code/core/lifecycle.go#L29-L38) |
| Lifecycle | (none) → `SALES_QUALIFIED` from the marketing signal, published as `pbc.CustomerLifecycleChanged` under the same `trace_id` as the identify event. | [`core/lifecycle.go:58-83`](../code/core/lifecycle.go#L58-L83) |
| Commit | One write per target: HubSpot gets `lifecycleStage=SALES_QUALIFIED, name=Acme Inc` in a single outbox row. | [`core/processor.go:181-200`](../code/core/processor.go#L181-L200) |
| Dispatcher | `POST …/companies/batch/update` for id 9001, stamping `canonical_id`. On 200 it stores a hash of each value written, for echo detection. | [`adapters/hubspot/writer.go:57-65`](../code/adapters/hubspot/writer.go#L57-L65), [`core/dispatcher.go:99-126`](../code/core/dispatcher.go#L99-L126) |
| HubSpot | Name back to Acme Inc. The stage was already salesqualifiedlead, so only name and canonical_id change, and only those queue webhooks. | [`adapters/hubspot/fakeapi.go:181-185`](../code/adapters/hubspot/fakeapi.go#L181-L185) |

**Rows it leaves in SQLite**

| Table | What |
| --- | --- |
| `inbox` | 1 row, `APPLIED` |
| `identity_xref` | hubspot company 9001 → org |
| `audit_log` | `LINKED`, `APPLIED`, `REJECTED_NOT_OWNER`, `REASSERT_QUEUED`, `SKIPPED_NO_CHANGE`, `LIFECYCLE_CHANGED`, `WRITE_QUEUED`, then `DELIVERED` |
| `outbox` | 2 `EVENT` rows, 1 `VENDOR_WRITE` delivered on attempt 1 |
| `field_state` | `marketingStage`, plus hashes of name and lifecycleStage as written |

> **Say it like this:** HubSpot's company joins Acme by domain. Marketing's spelling loses, because
> Salesforce owns the name, but Marketing's stage counts: it qualifies Acme.

**In `demo --verbose`:** the translation shows the creation webhook carrying no properties
(`subscriptionType company.creation → re-read company 9001`), then `lifecyclestage "salesqualifiedlead" →
marketingStage SALES_QUALIFIED`. Under `canonical database`, `identity_xref` gains `+ hubspot company 9001`
and no new `canonical_record` appears: the organization's row goes from `was` to `now` with
`lifecycleStage` and `marketingStage` set to `SALES_QUALIFIED`, and its name stays `Acme Inc`. In the
bookkeeping, `audit_log` has the `LINKED`, `REJECTED_NOT_OWNER` and `REASSERT_QUEUED` rows, and after
the dispatcher line the write goes from `PENDING` to `DELIVERED` and `field_state` records the hashes
of the values written.

---

## Step 3: Deal opens

**An open deal moves the customer to `ACTIVE_DEAL`.** The Opportunity is recorded as a Deal under the
same Organization. The lifecycle stage is derived again, and an open deal outranks the marketing
stage.

```mermaid
sequenceDiagram
  autonumber
  participant SF as Salesforce
  participant AD as Adapters
  participant CO as Core
  participant DB as SQLite
  participant DI as Dispatcher
  participant HS as HubSpot
  SF->>AD: CDC CREATE Opportunity 006Hs00000AcmeQ1AAC, Prospecting
  AD->>CO: SourceChange: stage DISCOVERY, AccountId as org reference
  rect rgba(143, 211, 255, 0.25)
    CO->>DB: inbox insert, new key
    CO->>DB: Account to org by xref
    CO->>DB: CREATED deal, 5 fields APPLIED
    CO->>DB: open deal: lifecycle SALES_QUALIFIED to ACTIVE_DEAL
    CO->>DB: outbox: 1 write, 1 event
  end
  DI->>HS: POST batch/update 9001: lifecyclestage opportunity
  HS-->>DI: 200 OK
  DI->>DB: DELIVERED
```

| Stage | What happened | Code |
| --- | --- | --- |
| Vendor event | CDC `CREATE` on Opportunity `006Hs00000AcmeQ1AAC` at Prospecting, with its AccountId. | [`cmd/pbc/main.go:678-685`](../code/cmd/pbc/main.go#L678-L685) |
| Adapter | StageName Prospecting maps to `DISCOVERY`; AccountId becomes a reference to the Account. | [`adapters/salesforce/translate.go:15-16`](../code/adapters/salesforce/translate.go#L15-L16), [`adapters/salesforce/translate.go:269-272`](../code/adapters/salesforce/translate.go#L269-L272) |
| Inbox | New row for the Opportunity's event. | [`store/inbox.go:25-31`](../code/store/inbox.go#L25-L31) |
| Identity | The Account resolves to the organization by xref. The Opportunity is new, so a `deal_…` id is minted with its own xref. | [`core/deal.go:19-46`](../code/core/deal.go#L19-L46) |
| Ownership | Five deal fields `APPLIED`: name, amount, expected close, stage and outcome `OPEN`. Deals have one source here, so only staleness and no-change apply. | [`core/deal.go:104-120`](../code/core/deal.go#L104-L120) |
| Lifecycle | An open deal justifies `ACTIVE_DEAL`. The stage is the highest of previous, marketing and deals: `ACTIVE_DEAL`, reason `DEAL_OPENED`. | [`core/lifecycle.go:42-60`](../code/core/lifecycle.go#L42-L60), [`core/deal.go:87-92`](../code/core/deal.go#L87-L92) |
| Commit | One write, `lifecycleStage=ACTIVE_DEAL`, and one event. | [`core/lifecycle.go:89-104`](../code/core/lifecycle.go#L89-L104) |
| Dispatcher | Delivered on the first attempt. | [`core/dispatcher.go:68-76`](../code/core/dispatcher.go#L68-L76) |
| HubSpot | lifecyclestage becomes `opportunity`. | [`adapters/hubspot/translate.go:23-24`](../code/adapters/hubspot/translate.go#L23-L24) |

**Rows it leaves in SQLite**

| Table | What |
| --- | --- |
| `inbox` | 1 row, `APPLIED` |
| `identity_xref` | salesforce Opportunity → deal |
| `canonical_record` | the deal, with 5 field states |
| `lifecycle_state` | deal `OPEN`; stage `ACTIVE_DEAL` |
| `audit_log` | `CREATED` and 5 `APPLIED` on the deal; `LIFECYCLE_CHANGED`, `WRITE_QUEUED` and `DELIVERED` on the org |
| `outbox` | 1 `EVENT`, 1 `VENDOR_WRITE` delivered |

> **Say it like this:** The deal is Salesforce's, so the PBC records it. Its effect on the customer is
> derived: an open deal means `ACTIVE_DEAL`, and HubSpot is told.

**In `demo --verbose`:** the translation maps `StageName "Prospecting" → stage DISCOVERY` and
`IsClosed false, IsWon false → outcome OPEN`, and links the deal through `AccountId`. A new
`canonical_record (DEAL)` table appears with one `+` row, and the organization's row moves
`lifecycleStage` from `SALES_QUALIFIED` to `ACTIVE_DEAL`. `lifecycle_state.deals` gains the deal as
`OPEN`.

---

## Step 4: Closed Won and a 429

**Closed Won makes a customer, and a 429 only delays the write.** The deal's outcome moves to `WON`,
publishing `pbc.DealWon`, and the stage moves to `CUSTOMER` under the same `trace_id`. Both commit
before HubSpot is called. HubSpot answers 429, the write waits for Retry-After, and the second
attempt lands.

```mermaid
sequenceDiagram
  autonumber
  participant SF as Salesforce
  participant AD as Adapters
  participant CO as Core
  participant DB as SQLite
  participant DI as Dispatcher
  participant HS as HubSpot
  SF->>AD: CDC UPDATE: StageName Closed Won, IsWon, IsClosed, no AccountId
  AD->>SF: re-read Opportunity for AccountId
  SF-->>AD: AccountId 001Hs000034AcmeAAA
  AD->>CO: SourceChange
  rect rgba(143, 211, 255, 0.25)
    CO->>DB: inbox insert, new key
    CO->>DB: 3 fields APPLIED, outcome OPEN to WON
    CO->>DB: outbox: pbc.DealWon
    CO->>DB: lifecycle ACTIVE_DEAL to CUSTOMER, same trace_id
    CO->>DB: outbox: 1 write, pbc.CustomerLifecycleChanged
  end
  DI->>HS: POST batch/update, attempt 1
  HS-->>DI: 429 Too Many Requests, Retry-After 1
  DI->>DB: RETRY_SCHEDULED, next attempt in 1 s
  Note over DI: the demo sleeps 1.1 s
  DI->>HS: POST batch/update, attempt 2
  HS-->>DI: 200 OK, lifecyclestage customer
  DI->>DB: DELIVERED, store value hashes
```

| Stage | What happened | Code |
| --- | --- | --- |
| Vendor event | CDC `UPDATE` carrying only what changed: StageName Closed Won, IsWon, IsClosed, Probability, CloseDate. No AccountId. The demo has the fake HubSpot answer the next request with 429, Retry-After: 1. | [`cmd/pbc/main.go:687-697`](../code/cmd/pbc/main.go#L687-L697) |
| Adapter | AccountId is missing, so the adapter re-reads the Opportunity from Salesforce for context. | [`adapters/salesforce/translate.go:258-268`](../code/adapters/salesforce/translate.go#L258-L268) |
| Inbox | New row for the closed-won event. | [`store/inbox.go:25-31`](../code/store/inbox.go#L25-L31) |
| Identity | The deal is known by xref; its organization comes from AccountId. | [`core/deal.go:14-23`](../code/core/deal.go#L14-L23) |
| Ownership | Three fields `APPLIED`: stage `CLOSED`, outcome `WON`, closedOn 2026-12-09. The outcome moved from `OPEN` to `WON`, so `pbc.DealWon` is published with amount GBP 48,000.00. | [`core/deal.go:125-148`](../code/core/deal.go#L125-L148) |
| Lifecycle | A won deal justifies `CUSTOMER`: `ACTIVE_DEAL` → `CUSTOMER`, reason `DEAL_WON`. Its event shares the DealWon `trace_id`. | [`core/deal.go:77-97`](../code/core/deal.go#L77-L97), [`core/processor.go:48`](../code/core/processor.go#L48) |
| Commit | `lifecycleStage=CUSTOMER` queued; both events committed before any HubSpot call. | [`core/processor.go:41-53`](../code/core/processor.go#L41-L53) |
| **Dispatcher** | Attempt 1 gets 429. Retry-After (1 s) beats the demo's 200 ms backoff, so `RETRY_SCHEDULED` in 1 s. The demo sleeps 1.1 s, and attempt 2 is `DELIVERED`. | [`adapters/hubspot/writer.go:114-115`](../code/adapters/hubspot/writer.go#L114-L115), [`core/backoff.go:36-38`](../code/core/backoff.go#L36-L38), [`core/dispatcher.go:85-92`](../code/core/dispatcher.go#L85-L92), [`cmd/pbc/main.go:699-703`](../code/cmd/pbc/main.go#L699-L703) |
| HubSpot | lifecyclestage becomes `customer`. | |

**Rows it leaves in SQLite**

| Table | What |
| --- | --- |
| `inbox` | 1 row, `APPLIED` |
| `field_state` | 3 deal fields |
| `lifecycle_state` | deal `WON`; stage `CUSTOMER` |
| `audit_log` | 3 `APPLIED` on the deal; `LIFECYCLE_CHANGED`, `WRITE_QUEUED`, `RETRY_SCHEDULED`, `DELIVERED` on the org |
| `outbox` | 2 `EVENT` rows (`pbc.DealWon`, `pbc.CustomerLifecycleChanged`), 1 `VENDOR_WRITE` delivered on attempt 2 |

> **Say it like this:** Closed Won is the moment Acme becomes a customer. The PBC decided and committed
> that before HubSpot pushed back, so the 429 delays the delivery but cannot lose it.

**In `demo --verbose`:** the translation starts with `event has no AccountId → re-read Opportunity`.
Every change shows as `was`/`now`: the deal's `stage`, `outcome` and `closedOn`, the organization's
`lifecycleStage` `ACTIVE_DEAL → CUSTOMER`, and `lifecycle_state.deals` `OPEN → WON`. `outbox (EVENT)`
gets two `+` rows, `pbc.DealWon` and `pbc.CustomerLifecycleChanged`, with the same `trace_id`. The first
dispatcher run leaves the write `PENDING` with `attempts 1` and `last_error hubspot 429: …`; after the
wait, the second shows it `DELIVERED` on attempt 2.

---

## Step 5: Redelivery

**The same event again stops at the inbox.** Salesforce delivers at least once. The redelivered event
translates to the same source event id, the inbox's unique key refuses it, and nothing after the
inbox runs.

```mermaid
sequenceDiagram
  autonumber
  participant SF as Salesforce
  participant AD as Adapters
  participant CO as Core
  participant DB as SQLite
  participant DI as Dispatcher
  participant HS as HubSpot
  SF->>AD: the same Closed Won event, redelivered
  AD->>AD: translate again, same source event id
  AD->>CO: SourceChange
  rect rgba(143, 211, 255, 0.25)
    CO->>DB: inbox insert ON CONFLICT DO NOTHING
    DB-->>CO: nothing inserted
    Note over CO: DUPLICATE, stop here
    CO->>DB: 1 audit row on the deal
  end
```

| Stage | What happened | Code |
| --- | --- | --- |
| Vendor event | The same closed-won event, as Salesforce may redeliver it. | [`cmd/pbc/main.go:705-709`](../code/cmd/pbc/main.go#L705-L709) |
| Adapter | Translated again, re-read included, to the same source event id `0007a1b2-…:1:006Hs00000AcmeQ1AAC`. | [`adapters/salesforce/translate.go:112-121`](../code/adapters/salesforce/translate.go#L112-L121) |
| **Inbox** | `INSERT … ON CONFLICT (source, source_event_id) DO NOTHING` inserts nothing, so the change is a `DUPLICATE` and processing stops. | [`store/inbox.go:31`](../code/store/inbox.go#L31), [`core/processor.go:93-98`](../code/core/processor.go#L93-L98) |
| Identity, Ownership, Lifecycle | Not reached. | |
| Commit | Only one audit row, on the deal: "this delivery was already processed". | [`core/processor.go:98`](../code/core/processor.go#L98) |
| Dispatcher, HubSpot | Nothing queued; untouched. | |

**Rows it leaves in SQLite**

| Table | What |
| --- | --- |
| `inbox` | no new row: the key already exists |
| `audit_log` | 1 `DUPLICATE` row, on the deal |
| `outbox` | nothing: no second `pbc.DealWon`, no write |

`pbc history acme.com` does not show the `DUPLICATE` row: it is filed under the deal's id, not the
organization's.

> **Say it like this:** Salesforce may deliver the same event twice. The inbox key makes the second one
> a no-op: no second DealWon and no second write.

**In `demo --verbose`:** the translation is identical to step 4's, re-read included, and ends at
the same `sourceEventId`. The parts then say it all: `canonical database: no canonical change`, and the
only bookkeeping row is one `+` in `audit_log`. There is no `inbox` row, because the key already exists.

---

## Step 6: Rename rejected

**A person renames the company in HubSpot, and the owner's name returns.** This edit comes from a
person, not from the PBC. Salesforce owns the name, so the edit is rejected, the reason is written to
the audit trail, and Acme Inc is written back to HubSpot.

```mermaid
sequenceDiagram
  autonumber
  participant SF as Salesforce
  participant AD as Adapters
  participant CO as Core
  participant DB as SQLite
  participant DI as Dispatcher
  participant HS as HubSpot
  HS->>AD: webhook 1003: name ACME!!, changeSource CRM_UI
  AD->>AD: sourceId is a user, not the PBC app: origin OTHER
  AD->>CO: SourceChange
  rect rgba(143, 211, 255, 0.25)
    CO->>DB: inbox insert, new key
    CO->>DB: company 9001 linked by xref
    Note over CO: name REJECTED_NOT_OWNER, Salesforce owns it
    CO->>DB: REASSERT_QUEUED: outbox write name Acme Inc
  end
  DI->>HS: POST batch/update 9001: name Acme Inc
  HS-->>DI: 200 OK
  DI->>DB: DELIVERED
```

| Stage | What happened | Code |
| --- | --- | --- |
| Vendor event | The demo sets the name to ACME!! in the fake HubSpot, then replays `company.propertyChange` webhook 1003 with `changeSource CRM_UI`. | [`cmd/pbc/main.go:711-721`](../code/cmd/pbc/main.go#L711-L721) |
| Adapter | sourceId `userId:7812345` is not the PBC's app (`integration:4242`), so the origin is `OTHER`: a person made this edit. | [`adapters/hubspot/translate.go:109-111`](../code/adapters/hubspot/translate.go#L109-L111) |
| Inbox | New row keyed on `(hubspot, 1003)`. | [`store/inbox.go:25-31`](../code/store/inbox.go#L25-L31) |
| Identity | Company 9001 is already linked to the organization. | [`core/identity.go:18-20`](../code/core/identity.go#L18-L20) |
| **Ownership** | Salesforce owns name and has a record, so `REJECTED_NOT_OWNER`. HubSpot receives name, so the owner's `Acme Inc` is queued back. | [`core/ownership.go:130-138`](../code/core/ownership.go#L130-L138), [`core/ownership.go:190-200`](../code/core/ownership.go#L190-L200) |
| Lifecycle | No stage in this change: the stage stays `CUSTOMER` and no event is published. | [`core/lifecycle.go:62-64`](../code/core/lifecycle.go#L62-L64) |
| Commit | One write, `name=Acme Inc`. No event, since nothing canonical changed. | [`core/processor.go:181-200`](../code/core/processor.go#L181-L200) |
| Dispatcher | Delivered on the first attempt. | [`core/dispatcher.go:68-76`](../code/core/dispatcher.go#L68-L76) |
| HubSpot | Name back to Acme Inc. That change queues a webhook too. | [`adapters/hubspot/fakeapi.go:181-185`](../code/adapters/hubspot/fakeapi.go#L181-L185) |

**Rows it leaves in SQLite**

| Table | What |
| --- | --- |
| `inbox` | 1 row, `REJECTED_NOT_OWNER` |
| `audit_log` | `REJECTED_NOT_OWNER`, `REASSERT_QUEUED`, `WRITE_QUEUED`, `DELIVERED` |
| `outbox` | 1 `VENDOR_WRITE`, no event |
| `canonical_record` | unchanged |

> **Say it like this:** Marketing cannot rename the customer in HubSpot, because Salesforce owns the
> name. The PBC puts it back, and the audit trail says why.

**In `demo --verbose`:** the translation is one line, `name "ACME!!" → name "ACME!!"`: the adapter
passes the edit on, and rejecting it is the core's decision. `canonical database: no canonical
change`. The bookkeeping shows the `inbox` row, the `audit_log` rows `REJECTED_NOT_OWNER`,
`REASSERT_QUEUED` and `WRITE_QUEUED`, and a `+` write with `fields.name Acme Inc` that the dispatcher
then marks `DELIVERED`.

---

## Step 7: Echoes dropped

**The PBC recognises its own writes coming back and stops there.** Every write the PBC made comes back
as a HubSpot webhook. Each is dropped as an echo, so nothing is queued and the two systems never
ping-pong.

There are five webhooks, not six: in step 2 HubSpot already showed salesqualifiedlead, so that part
of the write changed nothing and sent nothing back. The order of the five outcome lines changes
between runs, because the fake HubSpot applies properties in no fixed order.

```mermaid
sequenceDiagram
  autonumber
  participant SF as Salesforce
  participant AD as Adapters
  participant CO as Core
  participant DB as SQLite
  participant DI as Dispatcher
  participant HS as HubSpot
  HS->>AD: 5 webhooks for the PBC's own writes
  AD->>AD: sourceId integration:4242 is our app: origin PBC
  AD->>CO: 5 SourceChanges
  rect rgba(143, 211, 255, 0.25)
    CO->>DB: inbox: 5 rows
    CO->>DB: read field_state: last 8 value hashes written
    Note over CO: hash matches a value we wrote: SKIPPED_ECHO
    CO->>DB: audit rows, no write queued
  end
  Note over DI,HS: nothing due, so HubSpot sends nothing back: the loop ends
```

| Stage | What happened | Code |
| --- | --- | --- |
| Vendor event | Five webhooks, one per property the PBC changed: canonical_id and name in step 2, the stage in steps 3 and 4, the name in step 6. | [`cmd/pbc/main.go:723-730`](../code/cmd/pbc/main.go#L723-L730), [`adapters/hubspot/fakeapi.go:181-185`](../code/adapters/hubspot/fakeapi.go#L181-L185) |
| Adapter | Each carries sourceId `integration:4242`, so the origin is `PBC`. | [`adapters/hubspot/translate.go:109-111`](../code/adapters/hubspot/translate.go#L109-L111) |
| Inbox | Five new rows. | [`store/inbox.go:25-31`](../code/store/inbox.go#L25-L31) |
| Identity | Company 9001 is linked by xref. | [`core/identity.go:18-20`](../code/core/identity.go#L18-L20) |
| **Ownership** | The origin is `PBC` and the value's hash is one of the last 8 the PBC wrote to that field, so `SKIPPED_ECHO`. An inbound stage is compared with what was written as lifecycleStage. The canonical_id change maps to no canonical field: `SKIPPED_NO_CHANGE`. | [`core/ownership.go:78-97`](../code/core/ownership.go#L78-L97), [`core/decisions.go:56-61`](../code/core/decisions.go#L56-L61), [`store/state.go:25`](../code/store/state.go#L25) |
| Lifecycle | Echoes stop before it. The canonical_id change passes through with nothing to derive. | |
| Commit | Audit rows only. With no write queued, HubSpot has nothing to send back: the loop ends. | |
| Dispatcher, HubSpot | Nothing due; unchanged at Acme Inc, customer. | |

**Rows it leaves in SQLite**

| Table | What |
| --- | --- |
| `inbox` | 5 rows: 4 `SKIPPED_ECHO`, 1 `SKIPPED_NO_CHANGE` |
| `audit_log` | 4 `SKIPPED_ECHO` |
| `outbox` | nothing |

> **Say it like this:** Every write the PBC makes comes back as a webhook. It recognises its own values
> and drops them, so the two systems never ping-pong.

**In `demo --verbose`:** five changes, each with its own webhook, translation and outcome. Each
echo prints `canonical database: no canonical change` and just an `inbox` row and one `SKIPPED_ECHO`
audit row; the `canonical_id` change translates to `(ignored)` and leaves only its `inbox` row. The
closing dispatcher line has no table under it: nothing was queued, so the loop ends here.

---

## Steps 8 to 11: HubSpot first, then Salesforce owns it

**Salesforce owns an organization's name and domain, but only once it has a record of the
organization.** Until then, HubSpot's values are accepted as provisional, and HubSpot may change them.
The first time Salesforce speaks, its values replace the provisional ones, whatever the timestamps
say, and they are written back to HubSpot. From then on HubSpot's edits are rejected, as in step 6.

The story runs on a second company, Globex (globex.com, HubSpot company 9002, Salesforce Account
`001Hs000034GlobAAA`), so Acme's record is left as steps 1 to 7 left it.

| Step | What happened | Code |
| --- | --- | --- |
| 8. HubSpot creates Globex | The creation webhook carries ids only; the adapter re-reads the company (name Globex, domain globex.com, stage lead). No organization has the domain, so a new one is `CREATED`. Salesforce owns name and domain but has no record of this organization, so both are `APPLIED` with the reason `provisional: owner has no record`. The stage counts as a marketing signal: PROSPECT, written to HubSpot. Nothing is queued for Salesforce: a write needs a Salesforce record to land on. | [`cmd/pbc/main.go:759-767`](../code/cmd/pbc/main.go#L759-L767), [`core/identity.go:38`](../code/core/identity.go#L38), [`core/ownership.go:131-140`](../code/core/ownership.go#L131-L140), [`core/processor.go:161-165`](../code/core/processor.go#L161-L165) |
| 9. HubSpot renames it | A marketer renames it Globex Industries. Salesforce still has no record, so the rename is accepted, provisional again. Name is written only to HubSpot, which is where the change came from, so nothing is queued. | [`cmd/pbc/main.go:769-773`](../code/cmd/pbc/main.go#L769-L773), [`core/ownership.go:131-140`](../code/core/ownership.go#L131-L140) |
| 10. Salesforce takes over | Sales creates the Account Globex Corporation with website globex.com. It is `LINKED` on the domain to the organization from step 8, not a second one. Salesforce is the owner and the name it replaces came from HubSpot, so its value is applied even if the provisional one were newer. The name is written to HubSpot, together with the canonical id. | [`cmd/pbc/main.go:775-783`](../code/cmd/pbc/main.go#L775-L783), [`core/identity.go:41`](../code/core/identity.go#L41), [`core/ownership.go:119-122`](../code/core/ownership.go#L119-L122) |
| 11. Rename rejected | The marketer renames it Globex!!. Salesforce now has a record, so the edit is `REJECTED_NOT_OWNER` and Salesforce's name is restored in HubSpot, exactly as step 6 did for Acme. | [`cmd/pbc/main.go:785-787`](../code/cmd/pbc/main.go#L785-L787), [`core/ownership.go:133-138`](../code/core/ownership.go#L133-L138) |

**Rows they leave in SQLite**

| Table | What |
| --- | --- |
| `canonical_record`, `lifecycle_state`, `identity_keys` | One Globex organization, at PROSPECT, keyed by globex.com |
| `identity_xref` | Company 9002 (step 8), then Account `001Hs000034GlobAAA` (step 10), both on the same organization |
| `field_state` | name: source hubspot after steps 8 and 9, salesforce after step 10 |
| `audit_log` | Two `provisional: owner has no record` names, `LINKED`, the Salesforce name, then `REJECTED_NOT_OWNER` and `REASSERT_QUEUED` |
| `outbox` | Writes to HubSpot only: the stage (step 8), Salesforce's name (step 10), the restore (step 11) |

> **Say it like this:** Ownership waits for the owner. A company Marketing creates first is theirs to
> name until Sales creates the Account; from then on Salesforce's name wins everywhere.

**In `demo --verbose`:** step 8 shows the re-read company and a new row in each of the four canonical
tables; its
`audit_log` table carries the two provisional reasons (trimmed in the middle, as long values are).
Step 9 changes only `canonical_record`'s name. Step 10 adds one `identity_xref` row and updates the
name; the outbox gets a `pbc.OrganizationIdentified` event for the new link and a write whose
`fields.name` is Globex Corporation. Step 11 prints
`canonical database: no canonical change`, like step 6. `pbc history globex.com`, printed at the end,
tells the whole story in order.

---

## Inspecting the result

The demo writes `pbc.db` in the current folder and rebuilds it on every run. Without Go, every command below has a Docker form in the [README](../README.md#run-it). Afterwards, still in `code/`:

```sh
go run ./cmd/pbc history acme.com   # every decision about the organization, with its reason
go run ./cmd/pbc history globex.com # the provisional values, the link, and the rejected rename
go run ./cmd/pbc events             # the published feed: 9 envelopes, one JSON object per line
go run ./cmd/pbc parked             # what needs a person: "nothing parked" after the demo
```

In `pbc events`, `pbc.DealWon` and the `pbc.CustomerLifecycleChanged` right after it share one
`trace_id`: one Salesforce event caused both. The last three envelopes are Globex's: identified from
HubSpot in step 8, its stage set to PROSPECT, and identified again in step 10 when the Salesforce
Account links.

To look at the tables directly:

```sh
sqlite3 pbc.db "select id, source, source_event_id, status from inbox"
sqlite3 pbc.db "select id, kind, target, status, attempts from outbox"
sqlite3 pbc.db "select * from identity_xref"
```

The cases the demo does not show (an ambiguous domain, a dead letter after 8 attempts, a stale
change, a timeout after HubSpot applied the write) are tests, also run from `code/`:

```sh
go test ./e2e -v
go test ./core -v -run 'TestAmbiguousDomainParks|TestDeadLetterAfterMaxAttempts|TestStaleChangeSkipped|TestMarketingCannotSetCustomer|TestDealOutcomeEvents'
```
