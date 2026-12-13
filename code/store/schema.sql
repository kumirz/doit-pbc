-- The PBC's own store: identity and sync state plus one canonical read
-- table. It never holds vendor records. Tables key on source/system/target,
-- never on a vendor name, so a new system adds rows, not tables.

CREATE TABLE IF NOT EXISTS inbox (
  id              INTEGER PRIMARY KEY,
  source          TEXT    NOT NULL,
  source_event_id TEXT    NOT NULL,
  subject_key     TEXT    NOT NULL,
  status          TEXT    NOT NULL,
  reason          TEXT    NOT NULL DEFAULT '',
  payload         TEXT    NOT NULL,
  received_at     INTEGER NOT NULL,
  raw             TEXT    NOT NULL DEFAULT '', -- the vendor's event as received; payload is its translation
  reads           TEXT    NOT NULL DEFAULT '', -- JSON list of fetches the translation made; empty when none
  UNIQUE (source, source_event_id)
);

CREATE TABLE IF NOT EXISTS outbox (
  id              INTEGER PRIMARY KEY,
  kind            TEXT    NOT NULL CHECK (kind IN ('VENDOR_WRITE', 'EVENT')),
  target          TEXT    NOT NULL DEFAULT '',
  subject_id      TEXT    NOT NULL,
  sequence        INTEGER NOT NULL DEFAULT 0,
  payload         TEXT    NOT NULL,
  status          TEXT    NOT NULL,
  attempts        INTEGER NOT NULL DEFAULT 0,
  next_attempt_at INTEGER NOT NULL DEFAULT 0,
  last_error      TEXT    NOT NULL DEFAULT '',
  created_at      INTEGER NOT NULL,
  format_version  INTEGER NOT NULL DEFAULT 1, -- of payload: store.WriteFormat or store.EventFormat
  raw             TEXT    NOT NULL DEFAULT ''  -- what was sent: a write's last request, an event's envelope as published
);
CREATE INDEX IF NOT EXISTS outbox_due ON outbox (kind, status, next_attempt_at);
CREATE INDEX IF NOT EXISTS outbox_subject ON outbox (kind, subject_id, sequence);

CREATE TABLE IF NOT EXISTS identity_xref (
  canonical_id TEXT NOT NULL,
  entity_type  TEXT NOT NULL,
  system       TEXT NOT NULL,
  object_type  TEXT NOT NULL,
  external_id  TEXT NOT NULL,
  created_at   INTEGER NOT NULL DEFAULT 0,
  updated_at   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (system, object_type, external_id)
);
CREATE INDEX IF NOT EXISTS xref_by_canonical ON identity_xref (canonical_id, system);

CREATE TABLE IF NOT EXISTS identity_keys (
  key_type     TEXT NOT NULL,
  key_value    TEXT NOT NULL,
  canonical_id TEXT NOT NULL,
  created_at   INTEGER NOT NULL DEFAULT 0,
  updated_at   INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (key_type, key_value, canonical_id)
);

CREATE TABLE IF NOT EXISTS field_state (
  canonical_id TEXT    NOT NULL,
  field        TEXT    NOT NULL,
  applied_at   INTEGER NOT NULL,
  source       TEXT    NOT NULL,
  written_hash TEXT    NOT NULL DEFAULT '',
  PRIMARY KEY (canonical_id, field)
);

CREATE TABLE IF NOT EXISTS lifecycle_state (
  canonical_id    TEXT PRIMARY KEY,
  stage           TEXT NOT NULL,
  marketing_stage TEXT NOT NULL DEFAULT '',
  deals           TEXT NOT NULL DEFAULT '{}',
  created_at      INTEGER NOT NULL DEFAULT 0,
  updated_at      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS canonical_record (
  canonical_id TEXT PRIMARY KEY,
  entity_type  TEXT    NOT NULL,
  fields       TEXT    NOT NULL,
  extensions   TEXT    NOT NULL DEFAULT '{}',
  created_at   INTEGER NOT NULL DEFAULT 0,
  updated_at   INTEGER NOT NULL,
  format_version INTEGER NOT NULL DEFAULT 1 -- of fields and extensions: store.RecordFormat
);

CREATE TABLE IF NOT EXISTS audit_log (
  id              INTEGER PRIMARY KEY,
  at              INTEGER NOT NULL,
  canonical_id    TEXT    NOT NULL DEFAULT '',
  source          TEXT    NOT NULL DEFAULT '',
  source_event_id TEXT    NOT NULL DEFAULT '',
  subject         TEXT    NOT NULL DEFAULT '',
  field           TEXT    NOT NULL DEFAULT '',
  decision        TEXT    NOT NULL,
  reason          TEXT    NOT NULL DEFAULT '',
  detail          TEXT    NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS audit_by_canonical ON audit_log (canonical_id, at, id);

CREATE TABLE IF NOT EXISTS identity_conflicts (
  id         TEXT PRIMARY KEY,
  key_type   TEXT    NOT NULL,
  key_value  TEXT    NOT NULL,
  subject    TEXT    NOT NULL,
  candidates TEXT    NOT NULL,
  status     TEXT    NOT NULL,
  opened_at  INTEGER NOT NULL
);
