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
	if err := addMissingColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	return &Store{db: db}, nil
}

// addedColumns are columns that arrived after their table did, with the
// definition each is added with. CREATE TABLE IF NOT EXISTS leaves an
// existing table alone, so a database made before a column existed gets it
// here. Existing rows take the default:
//
//   - created_at and updated_at: 0, which reads as "unknown".
//   - format_version: 1, the only format that existed before the column,
//     so an old row is read as exactly what it is.
//   - raw and reads: the empty string, which reads as "not kept": rows
//     from before the column have no original to show.
var addedColumns = []struct{ table, column, def string }{
	{"canonical_record", "created_at", "INTEGER NOT NULL DEFAULT 0"},
	{"canonical_record", "updated_at", "INTEGER NOT NULL DEFAULT 0"},
	{"lifecycle_state", "created_at", "INTEGER NOT NULL DEFAULT 0"},
	{"lifecycle_state", "updated_at", "INTEGER NOT NULL DEFAULT 0"},
	{"identity_xref", "created_at", "INTEGER NOT NULL DEFAULT 0"},
	{"identity_xref", "updated_at", "INTEGER NOT NULL DEFAULT 0"},
	{"identity_keys", "created_at", "INTEGER NOT NULL DEFAULT 0"},
	{"identity_keys", "updated_at", "INTEGER NOT NULL DEFAULT 0"},
	{"canonical_record", "format_version", "INTEGER NOT NULL DEFAULT 1"},
	{"outbox", "format_version", "INTEGER NOT NULL DEFAULT 1"},
	{"inbox", "raw", "TEXT NOT NULL DEFAULT ''"},
	{"inbox", "reads", "TEXT NOT NULL DEFAULT ''"},
	{"outbox", "raw", "TEXT NOT NULL DEFAULT ''"},
}

// addMissingColumns adds every column in addedColumns that its table lacks.
func addMissingColumns(db *sql.DB) error {
	have := map[string]map[string]bool{}
	for _, c := range addedColumns {
		if have[c.table] == nil {
			cols, err := columnsOf(db, c.table)
			if err != nil {
				return err
			}
			have[c.table] = cols
		}
		if have[c.table][c.column] {
			continue
		}
		if _, err := db.Exec(`ALTER TABLE ` + c.table + ` ADD COLUMN ` + c.column + ` ` + c.def); err != nil {
			return err
		}
		have[c.table][c.column] = true
	}
	return nil
}

func columnsOf(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		cols[name] = true
	}
	return cols, rows.Err()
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
