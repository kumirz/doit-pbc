// Package store is the PBC's SQLite store. Every state change for one
// inbound event happens in one transaction (Store.Tx): the inbox row, the
// identity and field state, and the outbox writes and events.
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver: no C compiler needed
)

//go:embed schema.sql
var schemaSQL string

// Store is the PBC's database.
type Store struct{ db *sql.DB }

// Tx is one transaction on the store.
type Tx struct{ tx *sql.Tx }

// Open opens (and if needed creates) the store at path. SQLite allows one
// writer, so the pool holds a single connection.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	if err := addTimestampColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	return &Store{db: db}, nil
}

// timestampTables are the canonical tables that record when each row was
// created and last updated, in epoch milliseconds.
var timestampTables = []string{"canonical_record", "lifecycle_state", "identity_xref", "identity_keys"}

// addTimestampColumns brings a database made before created_at and
// updated_at existed up to date. CREATE TABLE IF NOT EXISTS leaves an
// existing table alone, so the columns are added here; rows that predate
// them get 0, which reads as "unknown".
func addTimestampColumns(db *sql.DB) error {
	for _, table := range timestampTables {
		have := map[string]bool{}
		rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			return err
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			have[name] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, col := range []string{"created_at", "updated_at"} {
			if have[col] {
				continue
			}
			if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` INTEGER NOT NULL DEFAULT 0`); err != nil {
				return err
			}
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Tx runs fn in one transaction. It commits if fn returns nil and rolls
// back on an error or a panic.
func (s *Store) Tx(ctx context.Context, fn func(*Tx) error) (err error) {
	sqlTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = sqlTx.Rollback()
			panic(p)
		}
		if err != nil {
			_ = sqlTx.Rollback()
		}
	}()
	if err = fn(&Tx{tx: sqlTx}); err != nil {
		return err
	}
	return sqlTx.Commit()
}

func ms(t time.Time) int64 { return t.UTC().UnixMilli() }

func fromMS(v int64) time.Time { return time.UnixMilli(v).UTC() }
