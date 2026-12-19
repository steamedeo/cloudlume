// Package store is cloudlume's local SQLite database. It owns the file
// location, the connection and schema migrations, and exposes one
// repository per domain (see settings.go) — so adding a new kind of
// persisted data means a migration plus a repository file, nothing more.
//
// It uses modernc.org/sqlite, a pure-Go driver, so cloudlume still builds
// without CGO on every platform.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // registers the "sqlite" database/sql driver
)

// fileName is the database file created inside the cloudlume config dir.
const fileName = "cloudlume.db"

// DB is an open, migrated cloudlume database.
type DB struct {
	sql *sql.DB
}

// DefaultPath returns where the database lives: the OS user config dir
// (%AppData% on Windows, ~/Library/Application Support on macOS,
// $XDG_CONFIG_HOME or ~/.config on Linux) under a cloudlume folder.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config dir: %w", err)
	}
	return filepath.Join(dir, "cloudlume", fileName), nil
}

// Open opens (creating if needed) the database at path and applies any
// pending migrations.
func Open(ctx context.Context, path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create database dir: %w", err)
	}

	// busy_timeout avoids "database is locked" if two cloudlume instances
	// write at once; WAL keeps readers from blocking the writer.
	dsn := "file:" + filepath.ToSlash(path) +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// SQLite allows one writer at a time; a single connection keeps
	// database/sql from interleaving writes across pooled connections.
	conn.SetMaxOpenConns(1)

	db := &DB{sql: conn}
	if err := db.migrate(ctx); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return db, nil
}

// Close releases the database connection.
func (db *DB) Close() error {
	return db.sql.Close()
}

// Settings returns the repository for user settings.
func (db *DB) Settings() *SettingsRepo {
	return &SettingsRepo{db: db.sql}
}

// Usage returns the repository for daily API call counts.
func (db *DB) Usage() *UsageRepo {
	return &UsageRepo{db: db.sql}
}

// Links returns the repository for user-added relations.
func (db *DB) Links() *LinksRepo {
	return &LinksRepo{db: db.sql}
}

// Snapshots returns the repository for resource scan history.
func (db *DB) Snapshots() *SnapshotRepo {
	return &SnapshotRepo{db: db.sql, keep: defaultKeepScans}
}
