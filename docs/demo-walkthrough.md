# Demo walkthrough: what runs underneath `pbc demo`
![The PBC between Salesforce and HubSpot: each vendor talks only to its adapter, the core matches identity, applies ownership and derives the lifecycle in one transaction, and consuming teams read an API and event feed. There is no direct vendor-to-vendor sync.](images/pbc-architecture.png)

## How to run the demo
Run `go run ./cmd/pbc demo --step --verbose` from `code/`, or using docker `docker compose run --rm pbc demo --step --verbose` to replay three scenarios across fake Salesforce and HubSpot in 12 steps: 
- **Acme's** journey to becoming a customer (steps 1–7),
- **Globex**, created by Marketing before Sales (steps 8–11), and
- a **duplicate Account** on acme.com, parked for a person instead of guessed (step 12).

Use `--step` to pause before each step or `--verbose` to see vendor events, adapter processing, and database changes. Each step represents one vendor change going through the same pipeline.

This walkthrough explains how each change is processed, what decisions each stage makes, and what gets stored in SQLite.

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
- [Step 12: Duplicate Account parked](#step-12-duplicate-account-parked)
- [Inspecting the result](#inspecting-the-result)

## How to read the diagrams

Each step has a **swimlane**: who talked to whom, in order. The lanes are Salesforce, the adapters,
the core, SQLite, the dispatcher and HubSpot. **The shaded block is one SQLite transaction:** nothing
inside it reaches a vendor until it commits. What each step did at every stage of the pipeline is in
[Where each step stopped](#where-each-step-stopped) and in the step's stage table.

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
| 12. Duplicate Account parked | ● | ● | ● | **◆** | · | · | ● | · | · | `PARKED_AMBIGUOUS_MATCH` |

● did work, **◆** the step's deciding moment, ○ passed with nothing to do, · not reached.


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
| Vendor event | CDC `CREATE` on Account `001Hs000034AcmeAAA`, replayed from `account_create.json`. | [`cmd/pbc/main.go:677-681`](../code/cmd/pbc/main.go#L677-L681) |
| Adapter | Website `https://www.acme.com/en` is normalised to `acme.com`. Industry `Technology` becomes a canonical sector; the raw value is kept in extensions. | [`adapters/salesforce/translate.go:217-220`](../code/adapters/salesforce/translate.go#L217-L220) |
| Inbox | New row keyed on `(salesforce, 0004c3e1-…:1:001Hs000034AcmeAAA)`: transaction key, sequence number and record id. | [`store/inbox.go:25-37`](../code/store/inbox.go#L25-L37) |
| Identity | No cross-reference and no organization with domain acme.com, so `CREATED`: a new `org_…` id, its xref, its domain key and `pbc.OrganizationIdentified`. | [`core/identity.go:36-38`](../code/core/identity.go#L36-L38), [`core/identity.go:65-78`](../code/core/identity.go#L65-L78) |
| Ownership | Five fields `APPLIED`: name, domain, industry, country and employee band. Salesforce owns the first three. | [`core/ownership.go:112-188`](../code/core/ownership.go#L112-L188) |
| Lifecycle | No marketing stage and no deal yet, so the stage stays empty: no event and nothing to send. | [`core/lifecycle.go:58-64`](../code/core/lifecycle.go#L58-L64) |
| Commit | The audit rows and one event commit together. No vendor write: fields are only pushed to a HubSpot record the PBC has linked. | [`core/processor.go:161-168`](../code/core/processor.go#L161-L168) |
| Dispatcher | Nothing is queued, so the demo does not run the dispatcher after this step. | |
| HubSpot | Untouched: company 9001 still says Acme, salesqualifiedlead. | |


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
| Vendor event | `company.creation` webhook `1001` for company 9001. A creation webhook carries no properties. | [`cmd/pbc/main.go:682-689`](../code/cmd/pbc/main.go#L682-L689), [`adapters/hubspot/translate.go:136-143`](../code/adapters/hubspot/translate.go#L136-L143) |
| Adapter | Re-reads `GET /crm/v3/objects/companies/9001`: name Acme, domain acme.com, lifecyclestage salesqualifiedlead, which maps to the marketing stage `SALES_QUALIFIED`. | [`adapters/hubspot/translate.go:116-154`](../code/adapters/hubspot/translate.go#L116-L154) |
| Inbox | New row keyed on `(hubspot, 1001)`. | [`store/inbox.go:25-37`](../code/store/inbox.go#L25-L37) |
| Identity | Company 9001 has no xref. Domain acme.com matches one organization with no HubSpot record yet, so `LINKED` and a second `pbc.OrganizationIdentified`. | [`core/identity.go:39-41`](../code/core/identity.go#L39-L41) |
| **Ownership** | Name `Acme` is `REJECTED_NOT_OWNER`: Salesforce owns it and has a record, so `Acme Inc` is queued back. Domain is unchanged. The marketing stage is `APPLIED`, as it is within the `SALES_QUALIFIED` cap. | [`core/ownership.go:133-141`](../code/core/ownership.go#L133-L141), [`core/ownership.go:211-221`](../code/core/ownership.go#L211-L221), [`core/lifecycle.go:29-38`](../code/core/lifecycle.go#L29-L38) |
| Lifecycle | (none) → `SALES_QUALIFIED` from the marketing signal, published as `pbc.CustomerLifecycleChanged` under the same `trace_id` as the identify event. | [`core/lifecycle.go:58-83`](../code/core/lifecycle.go#L58-L83) |
| Commit | One write per target: HubSpot gets `lifecycleStage=SALES_QUALIFIED, name=Acme Inc` in a single outbox row. | [`core/processor.go:181-200`](../code/core/processor.go#L181-L200) |
| Dispatcher | `POST …/companies/batch/update` for id 9001, stamping `canonical_id`. On 200 it stores a hash of each value written, for echo detection. | [`adapters/hubspot/writer.go:57-65`](../code/adapters/hubspot/writer.go#L57-L65), [`core/dispatcher.go:104-131`](../code/core/dispatcher.go#L104-L131) |
| HubSpot | Name back to Acme Inc. The stage was already salesqualifiedlead, so only name and canonical_id change, and only those queue webhooks. | [`adapters/hubspot/fakeapi.go:181-185`](../code/adapters/hubspot/fakeapi.go#L181-L185) |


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
| Vendor event | CDC `CREATE` on Opportunity `006Hs00000AcmeQ1AAC` at Prospecting, with its AccountId. | [`cmd/pbc/main.go:691-698`](../code/cmd/pbc/main.go#L691-L698) |
| Adapter | StageName Prospecting maps to `DISCOVERY`; AccountId becomes a reference to the Account. | [`adapters/salesforce/translate.go:15-16`](../code/adapters/salesforce/translate.go#L15-L16), [`adapters/salesforce/translate.go:282-285`](../code/adapters/salesforce/translate.go#L282-L285) |
| Inbox | New row for the Opportunity's event. | [`store/inbox.go:25-37`](../code/store/inbox.go#L25-L37) |
| Identity | The Account resolves to the organization by xref. The Opportunity is new, so a `deal_…` id is minted with its own xref. | [`core/deal.go:19-46`](../code/core/deal.go#L19-L46) |
| Ownership | Five deal fields `APPLIED`: name, amount, expected close, stage and outcome `OPEN`. Deals have one source here, so only staleness and no-change apply. | [`core/deal.go:104-120`](../code/core/deal.go#L104-L120) |
| Lifecycle | An open deal justifies `ACTIVE_DEAL`. The stage is the highest of previous, marketing and deals: `ACTIVE_DEAL`, reason `DEAL_OPENED`. | [`core/lifecycle.go:42-60`](../code/core/lifecycle.go#L42-L60), [`core/deal.go:87-92`](../code/core/deal.go#L87-L92) |
| Commit | One write, `lifecycleStage=ACTIVE_DEAL`, and one event. | [`core/lifecycle.go:89-104`](../code/core/lifecycle.go#L89-L104) |
| Dispatcher | Delivered on the first attempt. | [`core/dispatcher.go:68-81`](../code/core/dispatcher.go#L68-L81) |
| HubSpot | lifecyclestage becomes `opportunity`. | [`adapters/hubspot/translate.go:25-26`](../code/adapters/hubspot/translate.go#L25-L26) |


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
| Vendor event | CDC `UPDATE` carrying only what changed: StageName Closed Won, IsWon, IsClosed, Probability, CloseDate. No AccountId. The demo has the fake HubSpot answer the next request with 429, Retry-After: 1. | [`cmd/pbc/main.go:700-710`](../code/cmd/pbc/main.go#L700-L710) |
| Adapter | AccountId is missing, so the adapter re-reads the Opportunity from Salesforce for context. | [`adapters/salesforce/translate.go:270-281`](../code/adapters/salesforce/translate.go#L270-L281) |
| Inbox | New row for the closed-won event. | [`store/inbox.go:25-37`](../code/store/inbox.go#L25-L37) |
| Identity | The deal is known by xref; its organization comes from AccountId. | [`core/deal.go:14-23`](../code/core/deal.go#L14-L23) |
| Ownership | Three fields `APPLIED`: stage `CLOSED`, outcome `WON`, closedOn 2026-12-09. The outcome moved from `OPEN` to `WON`, so `pbc.DealWon` is published with amount GBP 48,000.00. | [`core/deal.go:125-148`](../code/core/deal.go#L125-L148) |
| Lifecycle | A won deal justifies `CUSTOMER`: `ACTIVE_DEAL` → `CUSTOMER`, reason `DEAL_WON`. Its event shares the DealWon `trace_id`. | [`core/deal.go:77-97`](../code/core/deal.go#L77-L97), [`core/processor.go:48`](../code/core/processor.go#L48) |
| Commit | `lifecycleStage=CUSTOMER` queued; both events committed before any HubSpot call. | [`core/processor.go:41-53`](../code/core/processor.go#L41-L53) |
| **Dispatcher** | Attempt 1 gets 429. Retry-After (1 s) beats the demo's 200 ms backoff, so `RETRY_SCHEDULED` in 1 s. The demo sleeps 1.1 s, and attempt 2 is `DELIVERED`. | [`adapters/hubspot/writer.go:115-116`](../code/adapters/hubspot/writer.go#L115-L116), [`core/backoff.go:36-38`](../code/core/backoff.go#L36-L38), [`core/dispatcher.go:90-97`](../code/core/dispatcher.go#L90-L97), [`cmd/pbc/main.go:712-716`](../code/cmd/pbc/main.go#L712-L716) |
| HubSpot | lifecyclestage becomes `customer`. | |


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
| Vendor event | The same closed-won event, as Salesforce may redeliver it. | [`cmd/pbc/main.go:718-722`](../code/cmd/pbc/main.go#L718-L722) |
| Adapter | Translated again, re-read included, to the same source event id `0007a1b2-…:1:006Hs00000AcmeQ1AAC`. | [`adapters/salesforce/translate.go:123-132`](../code/adapters/salesforce/translate.go#L123-L132) |
| **Inbox** | `INSERT … ON CONFLICT (source, source_event_id) DO NOTHING` inserts nothing, so the change is a `DUPLICATE` and processing stops. | [`store/inbox.go:37`](../code/store/inbox.go#L37), [`core/processor.go:93-98`](../code/core/processor.go#L93-L98) |
| Identity, Ownership, Lifecycle | Not reached. | |
| Commit | Only one audit row, on the deal: "this delivery was already processed". | [`core/processor.go:98`](../code/core/processor.go#L98) |
| Dispatcher, HubSpot | Nothing queued; untouched. | |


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
| Vendor event | The demo sets the name to ACME!! in the fake HubSpot, then replays `company.propertyChange` webhook 1003 with `changeSource CRM_UI`. | [`cmd/pbc/main.go:724-734`](../code/cmd/pbc/main.go#L724-L734) |
| Adapter | sourceId `userId:7812345` is not the PBC's app (`integration:4242`), so the origin is `OTHER`: a person made this edit. | [`adapters/hubspot/translate.go:128-130`](../code/adapters/hubspot/translate.go#L128-L130) |
| Inbox | New row keyed on `(hubspot, 1003)`. | [`store/inbox.go:25-37`](../code/store/inbox.go#L25-L37) |
| Identity | Company 9001 is already linked to the organization. | [`core/identity.go:18-20`](../code/core/identity.go#L18-L20) |
| **Ownership** | Salesforce owns name and has a record, so `REJECTED_NOT_OWNER`. HubSpot receives name, so the owner's `Acme Inc` is queued back. | [`core/ownership.go:133-141`](../code/core/ownership.go#L133-L141), [`core/ownership.go:211-221`](../code/core/ownership.go#L211-L221) |
| Lifecycle | No stage in this change: the stage stays `CUSTOMER` and no event is published. | [`core/lifecycle.go:62-64`](../code/core/lifecycle.go#L62-L64) |
| Commit | One write, `name=Acme Inc`. No event, since nothing canonical changed. | [`core/processor.go:181-200`](../code/core/processor.go#L181-L200) |
| Dispatcher | Delivered on the first attempt. | [`core/dispatcher.go:68-81`](../code/core/dispatcher.go#L68-L81) |
| HubSpot | Name back to Acme Inc. That change queues a webhook too. | [`adapters/hubspot/fakeapi.go:181-185`](../code/adapters/hubspot/fakeapi.go#L181-L185) |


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
| Vendor event | Five webhooks, one per property the PBC changed: canonical_id and name in step 2, the stage in steps 3 and 4, the name in step 6. | [`cmd/pbc/main.go:736-743`](../code/cmd/pbc/main.go#L736-L743), [`adapters/hubspot/fakeapi.go:181-185`](../code/adapters/hubspot/fakeapi.go#L181-L185) |
| Adapter | Each carries sourceId `integration:4242`, so the origin is `PBC`. | [`adapters/hubspot/translate.go:128-130`](../code/adapters/hubspot/translate.go#L128-L130) |
| Inbox | Five new rows. | [`store/inbox.go:25-37`](../code/store/inbox.go#L25-L37) |
| Identity | Company 9001 is linked by xref. | [`core/identity.go:18-20`](../code/core/identity.go#L18-L20) |
| **Ownership** | The origin is `PBC` and the value's hash is one of the last 8 the PBC wrote to that field, so `SKIPPED_ECHO`. An inbound stage is compared with what was written as lifecycleStage. The canonical_id change maps to no canonical field: `SKIPPED_NO_CHANGE`. | [`core/ownership.go:78-97`](../code/core/ownership.go#L78-L97), [`core/decisions.go:56-61`](../code/core/decisions.go#L56-L61), [`store/state.go:26`](../code/store/state.go#L26) |
| Lifecycle | Echoes stop before it. The canonical_id change passes through with nothing to derive. | |
| Commit | Audit rows only. With no write queued, HubSpot has nothing to send back: the loop ends. | |
| Dispatcher, HubSpot | Nothing due; unchanged at Acme Inc, customer. | |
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
| 8. HubSpot creates Globex | The creation webhook carries ids only; the adapter re-reads the company (name Globex, domain globex.com, stage lead). No organization has the domain, so a new one is `CREATED`. Salesforce owns name and domain but has no record of this organization, so both are `APPLIED` with the reason `provisional: owner has no record`. The stage counts as a marketing signal: PROSPECT, written to HubSpot. Nothing is queued for Salesforce: a write needs a Salesforce record to land on. | [`cmd/pbc/main.go:780-788`](../code/cmd/pbc/main.go#L780-L788), [`core/identity.go:38`](../code/core/identity.go#L38), [`core/ownership.go:134-143`](../code/core/ownership.go#L134-L143), [`core/processor.go:161-165`](../code/core/processor.go#L161-L165) |
| 9. HubSpot renames it | A marketer renames it Globex Industries. Salesforce still has no record, so the rename is accepted, provisional again. Name is written only to HubSpot, which is where the change came from, so nothing is queued. | [`cmd/pbc/main.go:790-794`](../code/cmd/pbc/main.go#L790-L794), [`core/ownership.go:134-143`](../code/core/ownership.go#L134-L143) |
| 10. Salesforce takes over | Sales creates the Account Globex Corporation with website globex.com. It is `LINKED` on the domain to the organization from step 8, not a second one. Salesforce is the owner and the name it replaces came from HubSpot, so its value is applied even if the provisional one were newer. The name is written to HubSpot, together with the canonical id. | [`cmd/pbc/main.go:796-804`](../code/cmd/pbc/main.go#L796-L804), [`core/identity.go:41`](../code/core/identity.go#L41), [`core/ownership.go:119-122`](../code/core/ownership.go#L119-L122) |
| 11. Rename rejected | The marketer renames it Globex!!. Salesforce now has a record, so the edit is `REJECTED_NOT_OWNER` and Salesforce's name is restored in HubSpot, exactly as step 6 did for Acme. | [`cmd/pbc/main.go:806-808`](../code/cmd/pbc/main.go#L806-L808), [`core/ownership.go:136-141`](../code/core/ownership.go#L136-L141) |


## Step 12: Duplicate Account parked

**A second Account on acme.com is parked for a person: nothing is merged and nothing is created.**
Sales creates "Acme Holdings" with the website acme.com. The domain finds Acme's organization, but
that organization already has a Salesforce Account, so the domain cannot say whether this is the
same company entered twice, a subsidiary, or another company on a shared domain. The PBC does not
guess. It leaves Acme's organization as it was, opens an identity conflict, announces it, and stops.

```mermaid
sequenceDiagram
  autonumber
  participant SF as Salesforce
  participant AD as Adapters
  participant CO as Core
  participant DB as SQLite
  participant DI as Dispatcher
  participant HS as HubSpot
  SF->>AD: CDC CREATE Account 001Hs000034HoldAAA, Website https://acme.com
  AD->>AD: translate, website normalizes to acme.com
  AD->>CO: SourceChange
  rect rgba(143, 211, 255, 0.25)
    CO->>DB: inbox insert
    CO->>DB: xref lookup: not linked
    CO->>DB: domain key acme.com: Acme's organization
    CO->>DB: does it have a Salesforce record already? yes
    Note over CO: PARKED_AMBIGUOUS_MATCH, stop here
    CO->>DB: identity_conflicts row (OPEN), pbc.IdentityConflictDetected, audit row on Acme
  end
```

| Stage | What happened | Code |
| --- | --- | --- |
| Vendor event | Sales creates the Account Acme Holdings, website `https://acme.com`. | [`cmd/pbc/main.go:749-755`](../code/cmd/pbc/main.go#L749-L755) |
| Adapter | A CREATE carries every field. The website normalizes to `acme.com`, the same key Acme's organization holds. | [`adapters/salesforce/translate.go:217-224`](../code/adapters/salesforce/translate.go#L217-L224) |
| Inbox | A new source event id, so the change is recorded. | [`store/inbox.go:25-37`](../code/store/inbox.go#L25-L37) |
| **Identity** | Not linked yet, so the domain key is looked up: one candidate, Acme's organization. It already links Salesforce Account `001Hs000034AcmeAAA`, so this would be a second Salesforce record on one organization, and the PBC will not choose. | [`core/identity.go:22-42`](../code/core/identity.go#L22-L42) |
| Ownership, Lifecycle | Not reached: Acme's record is unchanged. | [`core/ownership.go:23-26`](../code/core/ownership.go#L23-L26) |
| Commit | An `OPEN` row in `identity_conflicts` naming the key, the new Account and the candidate; a `pbc.IdentityConflictDetected` event; an audit entry on Acme with the reason. The inbox row is `PARKED_AMBIGUOUS_MATCH`. | [`core/identity.go:43-62`](../code/core/identity.go#L43-L62), [`store/identity.go:85-92`](../code/store/identity.go#L85-L92) |
| Dispatcher, HubSpot | Nothing queued; untouched. | |

`pbc parked` lists both: the parked change, then the open conflict, which says what a person has to
decide ([`cmd/pbc/main.go:166-169`](../code/cmd/pbc/main.go#L166-L169),
[`store/parked.go:66`](../code/store/parked.go#L66)). Nothing resolves a conflict yet. Replay is cut
from this slice, so once a person has decided, the change stays parked until Salesforce sends another
event for that Account.

The same conflict opens when a domain matches two or more organizations. That can happen when a
domain change gives an organization a domain another one already holds.

## Inspecting the result

The demo writes `pbc.db` in the current folder and rebuilds it on every run. Without Go, every command below has a Docker form in the [README](../README.md#run-it). Afterwards, still in `code/`:

```sh
go run ./cmd/pbc history acme.com   # every decision about the organization, with its reason
go run ./cmd/pbc history globex.com # the provisional values, the link, and the rejected rename
go run ./cmd/pbc events             # the published feed: 10 envelopes, one JSON object per line
go run ./cmd/pbc parked             # what needs a person: step 12's duplicate and its open conflict
```

In `pbc events`, `pbc.DealWon` and the `pbc.CustomerLifecycleChanged` right after it share one
`trace_id`: one Salesforce event caused both. Globex's three come next: identified from HubSpot in
step 8, its stage set to PROSPECT, and identified again in step 10 when the Salesforce Account links.
The last is step 12's `pbc.IdentityConflictDetected`, naming the conflict and Acme's organization.

To look at the tables directly:

```sh
sqlite3 pbc.db "select id, source, source_event_id, status from inbox"
sqlite3 pbc.db "select id, kind, target, status, attempts from outbox"
sqlite3 pbc.db "select * from identity_xref"
sqlite3 pbc.db "select id, key_value, subject, candidates, status from identity_conflicts"
```

The cases the demo does not show (a dead letter after 8 attempts, a stale change, a timeout after
HubSpot applied the write) are tests, also run from `code/`:

```sh
go test ./e2e -v
go test ./core -v -run 'TestDeadLetterAfterMaxAttempts|TestStaleChangeSkipped|TestMarketingCannotSetCustomer|TestDealOutcomeEvents'
```
