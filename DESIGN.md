# Customer Identity & Lifecycle PBC — Design Summary

## 1. Capability definition

Provides a unified identity for every Organization and Person across connected business systems, while managing their lifecycle progression from initial engagement to becoming a customer. It ensures consistent customer information, clear data ownership, and reliable lifecycle updates **across all integrated systems**.

**What it is not:**

- **Not a CRM or a marketing tool.** It has no UI for editing records; Sales keeps working in Salesforce and Marketing in HubSpot.
- **Not a copy of everything.** Activities, emails, campaigns, notes, tasks, consent and marketing engagement stay in the tool that owns them.
- **Not billing, quoting or product usage.** Those are other capabilities; §8.2 shows how a billing fact would arrive.
- **Not a reporting warehouse.** It answers "who is this customer and where are they in their lifecycle?", not analytics questions.
- **Not an automatic de-duplicator.** It never merges two records on a guess; ambiguous matches go to a person.

## 2. Boundaries and ownership

Ownership is defined at the field level, not the record level. Each field has an explicit source of truth and conflict-resolution policy.

| Entity / data | Source of truth | Why |
| --- | --- | --- |
| **Organization**: name, domain, industry | Salesforce | Salesforce owns these fields, and the Sales team that curate and own this data. |
| **Organization**: employee band, country | Salesforce, HubSpot may fill an empty value | Sales rarely maintains them and Marketing's enrichment often has them. Salesforce wins as soon as it has a value. |
| **Person**: name, title, phone | HubSpot, then Salesforce once a deal is active | Ownership moves to Sales when Sales actively engages. |
| **Person**: email | Neither system | It’s an identity key, used to match; collisions go to manual review. |
| **Deal** | Salesforce | Mirrored one-way to HubSpot. |
| **Lifecycle stage** | PBC | Computed from marketing and sales signals; vendor edits rejected. |
| **Consent** | HubSpot | Not synced, stays within marketing tool |

### Resolving conflicting edits

Every incoming change is checked field by field, in this order:

1. **Stale?** Each field remembers the source time of the value it holds. A change older than that is skipped (`SKIPPED_STALE`), so a late or replayed event never overwrites a newer value.
2. **Our own write coming back?** A change made by the PBC itself (Salesforce `changeOrigin` carries our client name; HubSpot `sourceId` is our app) whose value matches one of the last 8 values we wrote is an echo and is dropped (`SKIPPED_ECHO`). This is what stops the two systems ping-ponging.
3. **From the owner?** The owner's value is applied. A non-owner's edit is rejected (`REJECTED_NOT_OWNER`) and the owner's value is written back to that system, so both show the same thing.
4. **Fill if empty.** For fill-if-empty fields, the secondary system's value is applied only while the owner has none.
5. **Lifecycle stage** is never taken from a vendor. HubSpot's stage counts as a marketing signal, capped at Sales-qualified; only a Deal can make a Customer. If HubSpot shows a later stage than the PBC derived, the PBC does not try to move it back (HubSpot refuses backward moves through the API unless the stage is cleared first); it records `TARGET_AHEAD` for a person.

Every one of these decisions is written to the audit trail with its reason.

## 3. Canonical schema and shared vocabulary

The PBC defines a vendor-neutral vocabulary shared by Sales and Marketing.

### 3.1 Business glossary

| Term | Shared Definition |
| --- | --- |
| **Organization** | A company or institution we market to, sell to, or serve, identified by its web domain. |
| **Customer** | An Organization or Person associated with at least one Won Deal, meaning a signed contract. |
| **Person** | An individual we can contact, identified by email, who may belong to one Organization. |
| **Deal** | A commercial opportunity with one Organization, with its value, stage and outcome. |
| **Lifecycle stage** | The furthest point an Organization or Person has reached in their relationship with us. |
| **Prospect** | An Organization or Person that has shown interest but that neither team has qualified yet. |
| **Buyer** | An Organization or Person that has paid for anything, including a self-serve purchase or a trial upgrade. A fact about them, not a lifecycle stage (see §8.2). |

#### Resolving differences between Sales and Marketing terminology

| Term | Problem | Agreed definition |
| --- | --- | --- |
| **Lead** | **Sales** means a person without an Account. **Marketing** means anyone who fills a form. | Retired as a shared business term. Use Person at an early lifecycle stage. |
| **Customer** | **Sales**: signed contract. **Marketing:** any purchase or trial upgrade. | Customer means signed contract. Marketing's broader concept is Buyer: a fact recorded on the same record (an Agreement, §8.2), not a lifecycle stage and not a separate record. RevOps decides (§3.4). |
| **Qualified** | **Sales:** accepted by Sales. **Marketing:** crossed a scoring threshold. | Always say Marketing-qualified or Sales-qualified. |
| **Account / Contact / Opportunity** | Salesforce object names. | Use Organization / Person / Deal. |

### 3.2 Canonical data model

The PBC owns all canonical identifiers. Vendor identifiers exist only in the identity cross-reference store.

![Canonical data model](docs/images/canonical-data-model.png)

*Canonical data model*

**Lifecycle stages:**

```text
SUBSCRIBER -> PROSPECT -> MARKETING_QUALIFIED -> SALES_QUALIFIED ->
ACTIVE_DEAL -> CUSTOMER -> ADVOCATE -> FORMER_CUSTOMER
```

**Deal stages:**

```text
DISCOVERY -> QUALIFICATION -> SOLUTION -> PROPOSAL -> NEGOTIATION -> CLOSED -> UNCLASSIFIED
```

`UNCLASSIFIED` handles unknown or unmapped stages.

### 3.3 Vendor Mapping

#### Salesforce ↔ Canonical

| Salesforce object | Canonical entity | Mapping considerations |
| --- | --- | --- |
| **Account** | Organization | Website becomes primaryDomain; Industry maps to neutral sectors. |
| **Contact** | Person | Email, name, title, phone, and AccountId mapping. |
| **Lead** | Person | A Person without an Organization, at an early lifecycle stage. Conversion becomes an identity link, not a new Person. |
| **Opportunity** | Deal | StageName maps to canonical DealStage; IsWon and IsClosed determine outcome. |

#### HubSpot ↔ Canonical

| HubSpot object | Canonical entity | Mapping considerations |
| --- | --- | --- |
| **Company** | Organization | Name, domain, industry, and employee count mapping. |
| **Contact** | Person | Email, name, title, phone, and primary company association. |
| **Deal** | Deal | Deal name, amount, close date, stage, and outcome mapping. |

People (Contact, Lead) are mapped at the object level only; the working slice covers Organizations and Deals, whose field and value mappings follow. "In" is vendor to canonical, "out" is canonical to vendor.

#### Organization fields

| Canonical | Salesforce Account (in / out) | HubSpot Company (in / out) | Lossy or ambiguous |
| --- | --- | --- | --- |
| `name` | `Name` / `Name` | `name` / `name` | None. |
| `primaryDomain` | `Website` / `Website` (`https://` + domain) | `domain` / `domain` | In: scheme, `www.` and path are dropped. Free-mail and unparseable values never become a domain; they are kept in extensions. Out: the original URL path is not restored. |
| `industrySector` | `Industry` / not written | `industry` / not written | About 32 Salesforce values and about 150 HubSpot values collapse into 18 sectors; the raw value is kept in extensions. A sector cannot be expanded back to one vendor value, so it is never written out. Unknown values become `OTHER`. |
| `employeeBand` | `NumberOfEmployees` / `NumberOfEmployees` | `numberofemployees` / not written | In: a headcount becomes a band. Out: a band becomes its lower bound (120 → `B51_200` → 51). |
| `countryCode` | `BillingCountryCode` / `BillingCountryCode` | not mapped | HubSpot's `country` is free text, not an ISO code, so it has no reliable mapping yet; the fill-if-empty rule for country applies once it does. |
| `lifecycleStage` | none | `lifecyclestage` (in as a marketing signal) / `lifecyclestage` | See the stage table below. |
| canonical id | none | `canonical_id` custom property / stamped on every write | Lets a retried create find the record it already made. |

#### Deal fields (Salesforce in; the HubSpot deal mirror is designed, not built)

| Canonical | Salesforce Opportunity (in) | HubSpot Deal (out) | Lossy or ambiguous |
| --- | --- | --- | --- |
| `organizationId` | `AccountId`, resolved through the cross-reference | association to the Company | CDC updates usually omit `AccountId`; the adapter re-reads the Opportunity. |
| `name` | `Name` | `dealname` | None. |
| `amount` | `Amount` + `CurrencyIsoCode` | `amount` + `deal_currency_code` | Stored as currency + minor units. With multi-currency off, events carry no currency and a configured default is assumed: ambiguous. |
| `expectedCloseDate` / `closedOn` | `CloseDate` | `closedate` | One Salesforce field means "expected" while open and "actual" once closed; it is split by the record's state. |
| `stage` | `StageName` | `dealstage` | See below. Pipeline stage ids are per HubSpot portal, so the out mapping is configuration. |
| `outcome` | `IsClosed` + `IsWon` | the closed-won / closed-lost stage | Derived from flags, never from the stage label, so renamed stages still work. |

#### Value mappings

| Canonical lifecycle stage | HubSpot `lifecyclestage` | Note |
| --- | --- | --- |
| `SUBSCRIBER` | `subscriber` | |
| `PROSPECT` | `lead` | HubSpot's "lead" is our Prospect (§3.1). |
| `MARKETING_QUALIFIED` | `marketingqualifiedlead` | |
| `SALES_QUALIFIED` | `salesqualifiedlead` | The highest stage HubSpot can set. |
| `ACTIVE_DEAL` | `opportunity` | Set by the PBC from an open Deal. |
| `CUSTOMER` | `customer` | Set by the PBC from a won Deal. |
| `ADVOCATE` | `evangelist` | |
| `FORMER_CUSTOMER` | `other` (out only) | Lossy: `other` means many things in HubSpot, so in it is ignored rather than guessed. |
| (none) | a custom stage | Unknown: the change is parked (`PARKED_UNMAPPED_VALUE`) for a person, never guessed. |

| Salesforce `StageName` (default picklist) | Canonical deal stage |
| --- | --- |
| Prospecting | `DISCOVERY` |
| Qualification, Needs Analysis | `QUALIFICATION` |
| Value Proposition, Id. Decision Makers, Perception Analysis | `SOLUTION` |
| Proposal/Price Quote | `PROPOSAL` |
| Negotiation/Review | `NEGOTIATION` |
| Closed Won, Closed Lost | `CLOSED` (won or lost is the outcome) |
| any other value | `UNCLASSIFIED`; the label is kept in extensions |

Ten Salesforce stages collapse into six; the original label is always kept, so nothing is lost for a later remap.

### 3.4 Versioning and change policy

- RevOps owns business vocabulary decisions, with Sales Ops and Marketing Ops reviewing.
- Schema changes require a PR to the schema repository.
- The technical lead approves technical changes.
- Semantic versioning is used for canonical schemas and APIs.
- Minor changes are additive; consumers must tolerate unknown fields and values.
- **New enum values** are additive too, which is why every enum has a fallback (`OTHER`, `UNCLASSIFIED`) and consumers must treat an unknown value as that fallback.
- **Breaking changes** (removing or renaming a field, changing a meaning) need a major version: `/v2` and `schemaVersion: 2.x` run alongside v1, events are published in both versions, and v1 is retired only after every consumer has moved, with at least one quarter's notice.
- A contract test per consumer runs in CI against the schema, so a breaking change fails a build before it reaches anyone.

### 3.5 Vendor-specific data

A vendor value with no canonical meaning is kept in a namespaced extension area, `extensions.<system>.<key>` (for example `extensions.salesforce.stageLabel` or `extensions.hubspot.industry`). The rules:

- Extensions are optional and carry no guarantee: they can change with the vendor, so consumers must not build on them.
- The core never makes a decision on an extension value.
- A value is promoted into the canonical model when a second system, or a second consumer team, needs the same concept. It then gets a vendor-neutral name and enum, goes through the §3.4 change process, and each adapter maps into it.

## 4. Contracts

![Customer Identity & Lifecycle PBC: systems of record, adapters, canonical store, contracts and consumers](docs/images/pbc-context.png)

The PBC exposes vendor-neutral APIs and events. Consumers never interact directly with Salesforce or HubSpot through its public contracts.

### 4.1 Public API

| API | Consumers | Purpose |
| --- | --- | --- |
| `GET /v1/organizations/{id}` | CS, Billing, Support | Retrieve canonical Organization. |
| `GET /v1/people/{id}` | CS, Billing, Support | Retrieve canonical Person. |
| `POST /v1/people:identify` | Product signup | Register and identify a Person using an Idempotency-Key header. |
| `GET /v1/events?after={cursor}` | All Consumers | Retrieve the event feed. |
| `GET /v1/.../{id}/history` | Operators | Inspect decisions and change history. |

**Sample Payload**

```http
GET /v1/organizations/org_01JF8Y2C
200 OK
{
  "status": "OK",
  "error": null,
  "request_id": "req.UHyygOIwAFxLGxspJnVBYg",
  "trace_id": "tu7h7EeJlJT-YKIqUROkMg",
  "data": {
    "id": "org_01JF8Y2C",
    "name": "Acme Corp",
    "primaryDomain": "acme.example",
    "industrySector": "FINANCIAL_SERVICES",
    "employeeBand": "201_500",
    "countryCode": "ID",
    "lifecycleStage": "CUSTOMER",
    "extensions": {
      "hubspot": { "originalSource": "ORGANIC_SEARCH" }
    },
    "schemaVersion": "1.0"
  }
}
```

`extensions` is the namespaced area of §3.5: optional, and not part of the contract.

**API characteristics:**

- Idempotency-Key header on POST
- Per-consumer token bucket rate limit at the gateway
- Request_id for request debugging
- Trace_id for distributed tracing.
- Every response wraps canonical data in the same envelope: status, error, request_id, trace_id and data, with schemaVersion inside data.

### 4.2 Published events

| Event | Purpose |
| --- | --- |
| `pbc.CustomerLifecycleChanged` | Lifecycle stage changes. |
| `pbc.DealWon` | A Deal becomes won. |
| `pbc.DealLost` | A Deal becomes lost. |
| `pbc.OrganizationIdentified` | An Organization is identified. |
| `pbc.PersonIdentified` | A Person is identified. |
| `pbc.IdentitiesMerged` | Identity records are linked or merged. |
| `pbc.IdentityRetired` | An identity is retired. |
| `pbc.IdentityConflictDetected` | An ambiguous identity match requires review. |

**Event characteristics:**

- At-least-once delivery.
- Ordered per subject, not globally.
- Stable event_id for deduplication.
- Trace_id for distributed tracing.
- Each consumer maintains its own cursor.
- Every event includes schemaVersion, sequence, subject, occurredAt, and canonical data.

**Sample payload:**

```json
{
  "eventType": "pbc.CustomerLifecycleChanged",
  "event_id": "01JF8Y9K3V7QJ1WWZKATRF2QS4",
  "trace_id": "tu7h7EeJlJT-YKIqUROkMg",
  "schemaVersion": "1.0",
  "occurredAt": "2026-12-09T10:15:00Z",
  "subject": { "type": "Organization", "id": "org_01JF8Y2C" },
  "sequence": 5,
  "data": {
    "previousStage": "ACTIVE_DEAL",
    "stage": "CUSTOMER",
    "reason": { "kind": "DEAL_WON", "dealId": "deal_01JF8X0A" }
  }
}
```

## 5. Data it owns

The PBC maintains its own persistence layer. Storage architecture: relational DB.

| Table | Responsibility |
| --- | --- |
| `inbox` | Incoming vendor events, processing status, and reasons. |
| `outbox` | Pending vendor writes and published events. |
| `identity_xref` | Canonical ID to vendor record mappings. |
| `identity_keys` | Normalized email and domain identity keys. |
| `field_state` | Per-field timestamps and written-value hashes. |
| `lifecycle_state` | Derived lifecycle stages and supporting facts. |
| `audit_log` | Processing decisions and reasons. |
| `canonical_record` | Canonical API read model. |
| `identity_conflicts` | Ambiguous identity matches. |
| `checkpoints` | CDC replay and reconciliation positions. |

**Dead letters** are not a separate table: an inbox change the PBC cannot process is parked with its reason (`PARKED_UNMAPPED_VALUE`, `PARKED_AMBIGUOUS_MATCH`, …), and a vendor write that runs out of retries is marked `DEAD_LETTERED` in the outbox. Both stay until a person resolves them, and `parked` lists them.

**What it deliberately does not store:**

- Raw vendor payloads. The inbox keeps the translated canonical change; only vendor values with a reason to keep go to extensions (§3.5).
- Anything §1 lists as out of scope: activities, emails, campaigns, notes, consent and marketing engagement.
- Personal data beyond the Person fields in §3.2. Email is stored once, as a normalized identity key.
- Vendor credentials, which live in the secret store of the runtime.

## 6. Failure and operations

The processing pipeline:

![The processing pipeline](docs/images/processing-pipeline.png)

### Reliability mechanisms

| Concern | Design |
| --- | --- |
| **Idempotency** | Unique inbox event keys and canonical IDs prevent duplicate effects and writes. |
| **Ordering** | Serial processing per subject; source timestamps settle late arrivals. Use ordered queue. |
| **HTTP Outbound Retries** | Jittered exponential backoff (15 s doubling to 15 min, full jitter), respecting Retry-After. A retry is safe because a write sets values on a record found by its id or by the canonical_id stamped on it, not because the vendor deduplicates requests: neither API offers an idempotency key here. |
| **Vendor write retry limit** | Eight attempts, approximately 30 minutes, before dead-lettering. |
| **Rate limits** | Token bucket per vendor, targeting approximately 80% of API limits. |
| **Partial failure** | Internal decisions commit before vendor API calls. Vendor outages do not roll back canonical state. |
| **Replay** | Inbox replay by ID or time; Also Salesforce CDC replay within 72 hours. |
| **Reconciliation** | Nightly modified-since checks on both systems to detect missed changes and drift. |
| **Ambiguous matching** | Parked for human review; never automatically merge based on guesses. |

### How each vendor behaves, and what the PBC does about it

| Vendor behaviour | Handling |
| --- | --- |
| Salesforce limits API calls per rolling 24 hours, per org; exceeding it returns `REQUEST_LIMIT_EXCEEDED` as HTTP **403**, not 429. | Classified as retryable, not as a permission error. The token bucket keeps the PBC's share well below the org's allocation, which other integrations also use. |
| Salesforce CDC update events carry only the changed fields; GAP events carry none; a very large transaction becomes an overflow event. | The adapter re-reads the record when it needs context (an Opportunity's `AccountId`) or when a GAP event arrives. Overflow is parked for a re-read. |
| Salesforce CDC keeps events for 72 hours. | Replay from the stored position; anything older is caught by nightly reconciliation. |
| Our own Salesforce writes come back as CDC events. | Writes carry `Sforce-Call-Options: client=customer-lifecycle-pbc`, which CDC reports in `changeOrigin`. |
| HubSpot limits requests per 10 seconds (about 100 to 190, depending on tier) and per day, and answers **429** when exceeded. | Retry-After is honoured when sent; batch endpoints write up to 100 records per call. |
| HubSpot creation webhooks carry ids only; property-change webhooks carry one property. | Creation triggers a re-read of the company; each property change is processed on its own. |
| HubSpot webhooks for our own writes come back with `sourceId` = our app. | Dropped as echoes (§2). |
| HubSpot will not move `lifecyclestage` backwards through the API unless it is cleared first. | The PBC only moves stages forward; a stage ahead of the derived one is flagged for a person (§2). |

### What the PBC guarantees, and what it does not

| Guaranteed | Not guaranteed |
| --- | --- |
| A vendor change is applied at most once (inbox key), however often it is delivered. | Exactly-once delivery to consumers: events are at-least-once, deduplicated on `event_id`. |
| A newer value is never overwritten by an older one, per field. | Ordering across subjects: events are ordered per subject only. |
| Every decision is committed before any vendor call, so a vendor outage delays a write but cannot lose it. | Real-time propagation: a write can wait for retries for about 30 minutes, then needs a person. |
| Every decision is recorded with its reason. | Changes made while the PBC is down and older than the vendor's replay window: those are found by reconciliation, not by the stream. |
| Nothing is merged on a guess. | Resolving ambiguous identities or a HubSpot stage set ahead by hand: both wait for a person. |

**Operational monitoring:** Alerts are triggered to operational message channel when:

- An inbox or outbox item remains non-terminal for over one hour.
- A write is dead-lettered.
- An unmapped value is detected.
- An identity conflict remains open for over one business day.
- Vendor rate-limit headroom drops below 20%.
- Reconciliation detects data drift.

**Operators use**

- `history <record>` to understand why a record has a particular value.
- `parked` to inspect changes requiring human intervention.

## 7. PBC versus alternatives

| Approach | Advantages | Disadvantages |
| --- | --- | --- |
| Improve existing point-to-point sync | Lowest cost to build. | No shared vocabulary, field ownership or reusable consumer contracts. |
| iPaaS (MuleSoft / Workato) | Prebuilt connectors and retries; fastest start. | Rules and ownership scatter across recipes; adding typical per-task SAAS pricing and weaker consumer contracts. |
| Fine-grained microservices | Independent scaling and deploys. | Identity and lifecycle need one transaction; splitting them introduces distributed consistency problems, such as needing sagas to keep them in step. |
| PBC | Centralized ownership, canonical vocabulary, stable contracts, replaceable vendor integrations, support long term evolutions. | A dedicated service to build, run, staff and govern. |

**Recommended:** Package it as a PBC: one backend service with its own persistence.

**What would change my mind:**

- **No second consumer is coming.** If only these two tools will ever share this data and no team needs it through an API, fixing the existing sync (with the ownership rules from §2) is cheaper.
- **The company already runs an iPaaS with a team that owns it,** and the canonical model and ownership rules can be enforced there centrally rather than per recipe. Then build the same design on that platform.
- **Volume or team ownership forces identity and lifecycle apart,** for example if a separate team must own identity for many more systems. Then split along that line and accept the consistency cost.

## 8. Evolution

### 8.1 Adding a third system

A new system, for example: Billing, should require only one additional adapter, without changing the core processing engine.

Required additions:

1. Implement a new `ports.Source` adapter.
2. Implement a modified-since query for reconciliation.
3. Define field and enum mapping tables.
4. Implement a writer using canonical IDs.
5. Configure field ownership policies.

### 8.2 Canonical schema evolution

> “**Case**: Adding a third-party billing tool integration, e.g **Chargebee** 3rd party billing tool.”

A new system should require only one additional adapter, without changing the core processing engine. But Billing brings a fact the current model has no place for, which is "what is this organization paying us for right now, and since when?". So Billing will introduce a new business concept:

#### Agreement

| Attribute | Meaning |
| --- | --- |
| `kind` | CONTRACT / SUBSCRIPTION / SELF_SERVE_PURCHASE |
| `status` | Agreement status |
| `startedOn` | Agreement start date |
| `endedOn` | Agreement end date |

#### Entity mapping

| Chargebee Entity | Canonical Entity | Is it a New Canonical Entity? | Mapping considerations |
| --- | --- | --- | --- |
| Customer | Organization | No | The entity matched the canonical entity definition |
| Contact | Person | No | The entity matched the canonical entity definition |
| Commercial Agreement | Agreement | Yes | The canonical model has **Organization** (who), **Person** (who, individually) and **Deal** (a sales opportunity). All of them describe the relationship up to the signature. After a Deal is won, the model goes quiet. It can't tell whether the customer is still paying, has cancelled, renewed or upgraded. |

### 8.3 What breaks first at 100x volume?

| Order | Bottleneck | Proposed evolution |
| --- | --- | --- |
| 1 | Vendor API limits (Vendor call budget) | Coalescing, batching, Salesforce Bulk API for backfills, rate limiting based on the TPS limits. |
| 2 | PBC Processing throughput | Load Test regularly, Continuous system improvement (code, DB indexes, infra scale, etc). |
| 3 | Human review queues | Improve identity keys and reduce poor-quality source data. |

100× more changes means more rows and more workers. It does not add a new way to lose, duplicate or reorder data, because each guarantee comes from the design, not from low traffic.
