# Customer Identity & Lifecycle PBC — Design Summary

## 1. Capability definition

Provides a unified identity for every Organization and Person across connected business systems, while managing their lifecycle progression from initial engagement to becoming a customer. It ensures consistent customer information, clear data ownership, and reliable lifecycle updates **across all integrated systems**.

### What it is not
- Not a CRM or marketing tool: Sales and Marketing continue managing records in Salesforce and HubSpot.
- Not a data repository for everything: Activities, emails, campaigns, notes, tasks, consent, and engagement data remain in their respective systems.
- Not a reporting warehouse: It focuses on customer identity and lifecycle, not business analytics.
- Not an automatic de-duplicator: Ambiguous identity matches are flagged for human review, never merged based on guesses.

## 2. Boundaries and ownership

Ownership is defined at the field level, not the record level. Each field has an explicit source of truth and conflict-resolution policy.

| Entity | Fields | Source of truth | Why |
| --- | --- | ---|  --- |
| **Organization** | Name, Domain, Industry, Employee Band, Country | Salesforce | Sales curates them. HubSpot may set them while Salesforce has no record; after that, only Salesforce can change them. |
| **Organization** | Lifecycle stage | PBC | Computed from marketing and sales signals; vendor edits rejected. |
| **Person** | Name, Title, Phone, Organization | Salesforce | Sales curates them. HubSpot may set them while Salesforce has no record; after that, only Salesforce can change them. |
| **Person** | Lifecycle stage | HubSpot | Marketing's view of the person. Empty for people only in Salesforce until a HubSpot contact links to them. |
| **Person** | Email | Neither system | It’s an identity key, used to match; collisions go to manual review. |
| **Deal** | Name, Amount, Stage, Outcome | Salesforce | Mirrored one-way to HubSpot. |
| **Consent** | Subscription types, Legal basis for processing (GDPR), | HubSpot | Not synced, stays within marketing tool |

### Every incoming change is checked field by field:

1. **Stale changes**: Older updates are skipped to prevent overwriting newer values.
2. **Echo detection**: Changes originating from the PBC are ignored to prevent Salesforce and HubSpot from repeatedly updating each other.
3. **Field ownership**: Only the designated source of truth (owner) can update a field; non-owner changes are rejected, and the owner's value is restored.
4. **Provisional values**: Until the owner has a record of the organization or person (for example, a company Marketing creates in HubSpot before Sales has an Account), the other system's changes are accepted as provisional. The owner's first value replaces them, and from then on rule 3 applies.
5. **Fill-if-empty**: Secondary sources can populate a field only when the primary source has no value, but cannot change it once set.
6. **Lifecycle updates**: An Organization's lifecycle stage is calculated by the PBC, not copied from vendors. HubSpot provides marketing signals, while only a won Deal can move an Organization to Customer. A Person's stage is copied from HubSpot (§3.2). Conflicting later stages are flagged for manual review.

All decisions are recorded in the audit trail with a reason, ensuring every change is traceable.

## 3. Canonical schema and shared vocabulary

The PBC defines a vendor-neutral vocabulary shared by Sales and Marketing.

### 3.1 Business glossary

| Term | Shared Definition |
| --- | --- |
| **Organization** | A company or institution we market to, sell to, or serve, identified by its web domain. |
| **Customer** | An Organization or Person associated with at least one Won Deal, meaning a signed contract. |
| **Person** | An individual we can contact, identified by email, who may belong to Organization or an individual Customer without Organization. |
| **Deal** | A commercial opportunity with one Organization, with its value, stage and outcome. |
| **Lifecycle stage** | The furthest point an Organization or Person has reached in their relationship with us. |

### 3.2 Resolving differences between Sales and Marketing terminology

| Term | Problem | Agreed definition |
| --- | --- | --- |
| **Lead** | **Sales** means a person without an Account. **Marketing** means anyone who fills a form. | Retired as a shared business term. Use **Person** at an early lifecycle stage. |
| **Customer** | **Sales**: signed contract. **Marketing:** any purchase or trial upgrade. | **Customer** means signed contract state. It is a lifecycle state of an existing **Person** or **Organization** record, not a separate record. |
| **Qualified** | **Sales:** accepted by Sales. **Marketing:** crossed a scoring threshold. | Always say **Marketing-qualified** or **Sales-qualified** state of the **Person** or **Organization**. |
| **Account / Contact / Opportunity** | Salesforce object names. | Use **Organization** / **Person** / **Deal**. |

### 3.3 Canonical data model

The PBC owns all canonical identifiers. Vendor identifiers exist only in the identity cross-reference store.

![Canonical data model](docs/images/canonical-data-model.png)

*Canonical data model*

### Organization lifecycle stages:

```text
SUBSCRIBER -> PROSPECT -> MARKETING_QUALIFIED -> SALES_QUALIFIED ->
ACTIVE_DEAL -> CUSTOMER -> ADVOCATE -> FORMER_CUSTOMER
```

**Person lifecycle stages:** the same stages, but copied from HubSpot's contact lifecycle stage, not derived. A Salesforce Contact has no stage, so Salesforce never sets it; a Person known only in Salesforce has none until a HubSpot contact with the same email links to them. A Person's stage is Marketing's view of the person and may differ from their Organization's stage, which is derived from deals.

*Cut from the working slice: People, Leads and Lead conversion are designed here but not built (README, "Cut for time").*

### Deal stages

```text
DISCOVERY -> QUALIFICATION -> SOLUTION -> PROPOSAL -> NEGOTIATION -> CLOSED -> UNCLASSIFIED
```

`UNCLASSIFIED` handles unknown or unmapped stages.

### 3.4 Vendor Mapping

#### Salesforce ↔ Canonical

| Salesforce object | Canonical entity | Mapping considerations |
| --- | --- | --- |
| **Account** | Organization | Website becomes primaryDomain; Industry maps to neutral sectors. |
| **Contact** | Person | Email, name, title, phone, and AccountId mapping. |
| **Lead** | Person | A Person without an Organization. Conversion links the Lead and its new Contact to the same Person. |
| **Opportunity** | Deal | StageName maps to canonical DealStage; IsWon and IsClosed determine outcome. |

#### HubSpot ↔ Canonical

| HubSpot object | Canonical entity | Mapping considerations |
| --- | --- | --- |
| **Company** | Organization | Name, domain, industry, and employee count mapping. |
| **Contact** | Person | Email, name, title, phone, and primary company association. |
| **Deal** | Deal | Deal name, amount, close date, stage, and outcome mapping. |

### 3.5 Versioning and change policy

- RevOps owns business vocabulary decisions, with Sales Ops and Marketing Ops reviewing.
- Schema changes require a PR to the schema repository.
- The technical lead approves technical changes.
- Semantic versioning is used for canonical schemas and APIs.
- Minor changes are additive; consumers must tolerate unknown fields and values.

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
```

**API characteristics:**

- Idempotency-Key header on POST
- Per-consumer token bucket rate limit at the gateway
- Request_id for request debugging
- Trace_id for distributed tracing.
- Every request & response includes schemaVersion, sequence, subject, occurredAt, and canonical data.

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
  "event_id": "req.UHyygOIwAFxLGxspJnVBYg",
  "trace_id": "tu7h7EeJlJT-YKIqUROkMg",
  "schemaVersion": "1.0",
  "subject": { "type": "Organization", "id": "org_01JF8Y2C" },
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
| `inbox` | Incoming vendor events: each one as received, any fetches its translation made, and as translated, with its processing status and reasons. |
| `outbox` | Pending vendor writes, with the last request sent for each, and published events, with the envelope as published. |
| `identity_xref` | Canonical ID to vendor record mappings. |
| `identity_keys` | Normalized email and domain identity keys. |
| `field_state` | Per-field timestamps and written-value hashes. |
| `lifecycle_state` | Derived lifecycle stages and supporting facts. |
| `audit_log` | Processing decisions and reasons. |
| `canonical_record` | Canonical API read model. |
| `identity_conflicts` | Ambiguous identity matches. |
| `checkpoints` | CDC replay and reconciliation positions. |

How the tables relate, with PostgreSQL column types. Every link is by `canonical_id` (or by the inbox's event key); the schema declares no foreign keys, so each table can be written in the same transaction in any order.

```mermaid
erDiagram
    canonical_record ||--o{ identity_xref : "is known in each vendor as"
    canonical_record ||--o{ identity_keys : "is matched by"
    canonical_record ||--o{ field_state : "tracks each field in"
    canonical_record ||--o| lifecycle_state : "derives its stage in"
    canonical_record ||--o{ outbox : "is written and announced by"
    canonical_record ||--o{ audit_log : "has every decision in"
    inbox ||--o{ audit_log : "is decided in"
    identity_keys }o--o{ identity_conflicts : "collide in"

    canonical_record {
        VARCHAR canonical_id PK "org_, per_ or deal_ ULID"
        VARCHAR entity_type "ORGANIZATION, PERSON, DEAL"
        VARCHAR fields "JSON map of canonical fields"
        VARCHAR extensions "JSON, vendor-only data"
        TIMESTAMP created_at
        TIMESTAMP updated_at
        INTEGER format_version "storage format of fields and extensions"
    }
    identity_xref {
        VARCHAR system PK "salesforce, hubspot"
        VARCHAR object_type PK "Account, company"
        VARCHAR external_id PK "the vendor's record ID"
        VARCHAR canonical_id FK
        VARCHAR entity_type
        TIMESTAMP created_at
        TIMESTAMP updated_at
    }
    identity_keys {
        VARCHAR key_type PK "domain, email"
        VARCHAR key_value PK "normalized, e.g. acme.com"
        VARCHAR canonical_id PK, FK
        TIMESTAMP created_at
        TIMESTAMP updated_at
    }
    field_state {
        VARCHAR canonical_id PK, FK
        VARCHAR field PK "e.g. name"
        TIMESTAMP applied_at "source time of the applied value"
        VARCHAR source "system that set it"
        VARCHAR written_hash "hash of our last write, for echo detection"
    }
    lifecycle_state {
        VARCHAR canonical_id PK, FK
        VARCHAR stage "derived lifecycle stage"
        VARCHAR marketing_stage "latest marketing signal"
        VARCHAR deals "JSON facts: deal outcomes"
        TIMESTAMP created_at
        TIMESTAMP updated_at
    }
    inbox {
        BIGINT id PK
        VARCHAR source UK "system that sent the event"
        VARCHAR source_event_id UK "unique per source: idempotency"
        VARCHAR subject_key "vendor record the event is about"
        VARCHAR status "APPLIED, DUPLICATE, PARKED_..."
        VARCHAR reason
        VARCHAR payload "the canonical change, JSON"
        TIMESTAMP received_at
        VARCHAR raw "the vendor event as received"
        VARCHAR reads "fetches the translation made, JSON"
    }
    outbox {
        BIGINT id PK
        VARCHAR kind "VENDOR_WRITE or EVENT"
        VARCHAR target "vendor to write to, empty for events"
        VARCHAR subject_id FK "canonical_id"
        BIGINT sequence "per-subject event order"
        VARCHAR payload "JSON write or event envelope"
        VARCHAR status "PENDING, DELIVERED, DEAD_LETTERED, PARKED_..."
        BIGINT attempts
        TIMESTAMP next_attempt_at "backoff"
        VARCHAR last_error
        TIMESTAMP created_at
        INTEGER format_version "storage format of payload"
        VARCHAR raw "what was sent: last request, or event envelope"
    }
    audit_log {
        BIGINT id PK
        TIMESTAMP at
        VARCHAR canonical_id FK
        VARCHAR source
        VARCHAR source_event_id "links to inbox"
        VARCHAR subject
        VARCHAR field
        VARCHAR decision "APPLIED, REJECTED_NOT_OWNER, ..."
        VARCHAR reason "human-readable why"
        VARCHAR detail "JSON"
    }
    identity_conflicts {
        VARCHAR id PK
        VARCHAR key_type "the key that matched twice"
        VARCHAR key_value
        VARCHAR subject "the incoming vendor record"
        VARCHAR candidates "JSON list of canonical_ids"
        VARCHAR status "OPEN until a person resolves it"
        TIMESTAMP opened_at
    }
    checkpoints {
        VARCHAR source PK "designed, not built in the slice"
        VARCHAR position "CDC replay ID or reconciliation time"
        TIMESTAMP updated_at
    }
```

`checkpoints` stands alone: it records how far each source has been read, not anything about a record. It is designed but not built in the working slice.

**Built to adapt without migrations.** No table names an entity or a vendor in its structure. Tables key on generic columns (`entity_type`, `system`, `object_type`, `field`) and keep canonical data as JSON. A new entity or a new system adds rows, not tables or columns. For example, a billing tool's Agreement (§8.2) is stored like this:

| Table | What an Agreement adds (sample values) |
| --- | --- |
| `canonical_record` | `agr_01JG2K7Q`, entity type `AGREEMENT`, fields `{"organizationId": "org_01JF8Y2C", "kind": "SUBSCRIPTION", "status": "ACTIVE"}` |
| `identity_xref` | `chargebee` / `subscription` / `sub_9F2c` → `agr_01JG2K7Q` |
| `inbox`, `field_state`, `outbox`, `audit_log` | The same kind of rows as any other change |

`lifecycle_state` keeps the lifecycle's supporting facts as one JSON value (deal outcomes today, agreements next), so a new kind of fact adds a key, not a column.

## 6. Failure and operations

The processing pipeline:

![The processing pipeline](docs/images/processing-pipeline.png)

### Reliability mechanisms

| Concern | Design |
| --- | --- |
| **Idempotency** | Unique inbox event keys and canonical IDs prevent duplicate effects and writes. |
| **Ordering** | Serial processing per subject; source timestamps settle late arrivals. Use ordered queue. |
| **HTTP Outbound Retries** | Jittered exponential backoff, respecting Retry-After. Deduplication using idempotency key. |
| **Event Consume Retry limit** | Eight attempts, approximately 30 minutes, before dead-lettering. |
| **Rate limits** | Token bucket per vendor, targeting approximately 80% of API limits. |
| **Partial failure** | Internal decisions commit before vendor API calls. Vendor outages do not roll back canonical state. |
| **Replay** | Inbox replay by ID or time; Also Salesforce CDC replay within 72 hours. |
| **Reconciliation** | Nightly modified-since checks on both systems to detect missed changes and drift. |
| **Ambiguous matching** | Parked for human review; never automatically merge based on guesses. |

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
| Fine-grained microservices | Independent scaling and deploys. | Identity and lifecycle need one transaction; splitting them adds distributed consistency problems such as: Introduces distributed consistency complexity like SAGA pattern. |
| PBC | Centralized ownership, canonical vocabulary, stable contracts, replaceable vendor integrations, support long term evolutions. | A dedicated service to build, run, staff and govern. |

**Recommended:** Package it as a PBC: one backend service with its own persistence.

## 8. Evolution

### 8.1 Adding a third system

A new system, for example: Billing, should require only one additional adapter, without changing the core processing engine.

Required additions:

1. Implement a new adapter.
2. Define field and enum mapping tables.
3. Implement a writer using canonical IDs.
4. Configure field ownership policies.

### 8.2 Canonical schema evolution

> “**Case**: Adding a third-party billing tool integration, e.g **Chargebee** 3rd party billing tool.”

A new system should require only one additional adapter, without changing the core processing engine. But Billing brings a fact the current model has no place for, which is "what is this organization paying us for right now, and since when?". 

So Billing will introduce a new business concept:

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
| Commercial Agreement | Agreement | Yes | Organization, Person and Deal stop at the signed deal. None of them shows whether the customer is still paying, has cancelled, renewed or upgraded. So need to create new entity. |

Storing Agreement needs no database migration: it is new rows in the existing `canonical_record` table (§5).

### 8.3 What breaks first at 100x volume?

| Order | Bottleneck | Proposed evolution |
| --- | --- | --- |
| 1 | Vendor API limits (Vendor call budget) | Coalescing, batching, Salesforce Bulk API for backfills, rate limiting based on the TPS limits. |
| 2 | PBC Processing throughput | Load Test regularly, Continuous system improvement (code, DB indexes, infra scale, etc). |
| 3 | Human review queues | Improve identity keys and reduce poor-quality source data. |

100× more changes means more rows and more workers. It does not add a new way to lose, duplicate or reorder data, because each guarantee comes from the design, not from low traffic.
