package store

import (
	"context"
	"database/sql"
	"fmt"
)

// migrations is the ordered schema history. Each entry runs once, in its
// own transaction, and its index+1 is recorded as the schema version.
// Never edit or reorder an entry that has shipped — append a new one.
var migrations = []string{
	// 1: key/value settings, values JSON-encoded by the repository.
	`CREATE TABLE settings (
		key        TEXT PRIMARY KEY,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
	)`,

	// 2: resource snapshots — one scan row per account fetch, the
	// resources it found, and the relations between them as edges.
	`CREATE TABLE scans (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		provider    TEXT NOT NULL,
		account     TEXT NOT NULL,
		scope       TEXT NOT NULL,
		scanned_at  TEXT NOT NULL,
		resources   INTEGER NOT NULL
	);
	CREATE INDEX scans_by_account ON scans (provider, account, id);

	CREATE TABLE resources (
		scan_id    INTEGER NOT NULL REFERENCES scans(id) ON DELETE CASCADE,
		key        TEXT NOT NULL,
		account_id TEXT NOT NULL,
		region     TEXT NOT NULL,
		category   TEXT NOT NULL,
		type       TEXT NOT NULL,
		id         TEXT NOT NULL,
		arn        TEXT NOT NULL,
		name       TEXT NOT NULL,
		status     TEXT NOT NULL,
		health     TEXT NOT NULL,
		details    TEXT NOT NULL, -- JSON [{label, value}]
		tags       TEXT NOT NULL, -- JSON {key: value}
		aliases    TEXT NOT NULL, -- JSON [string]
		PRIMARY KEY (scan_id, key)
	);
	CREATE INDEX resources_by_arn ON resources (arn);

	CREATE TABLE edges (
		scan_id   INTEGER NOT NULL REFERENCES scans(id) ON DELETE CASCADE,
		holder    TEXT NOT NULL, -- key of the resource the relation was found on
		kind      TEXT NOT NULL,
		target    TEXT NOT NULL, -- as configured: ARN, id, URL or DNS name
		via       TEXT NOT NULL,
		incoming  INTEGER NOT NULL, -- 1: target → holder
		ord       INTEGER NOT NULL  -- position in the holder's relation list
	);
	CREATE INDEX edges_by_scan ON edges (scan_id, holder);
	CREATE INDEX edges_by_target ON edges (target);`,

	// 3: why a resource is reachable from the internet, "" if it is not.
	`ALTER TABLE resources ADD COLUMN exposure TEXT NOT NULL DEFAULT ''`,

	// 4: relations added by the user. Ends are resource keys, not foreign
	// keys: a link outlives scans that no longer include its resources.
	`CREATE TABLE manual_links (
		from_key   TEXT NOT NULL,
		kind       TEXT NOT NULL,
		to_key     TEXT NOT NULL,
		created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		PRIMARY KEY (from_key, kind, to_key)
	)`,

	// 5: API calls made per local day, account and service.
	`CREATE TABLE api_usage (
		day      TEXT NOT NULL,
		provider TEXT NOT NULL,
		account  TEXT NOT NULL,
		service  TEXT NOT NULL,
		calls    INTEGER NOT NULL,
		metrics  INTEGER NOT NULL, -- billable metrics requested
		PRIMARY KEY (day, provider, account, service)
	)`,
}

func (db *DB) migrate(ctx context.Context) error {
	if _, err := db.sql.ExecContext(ctx,
		`CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("create schema_version: %w", err)
	}

	current, err := db.schemaVersion(ctx)
	if err != nil {
		return err
	}
	if current > len(migrations) {
		return fmt.Errorf("database schema v%d is newer than this cloudlume (v%d): upgrade cloudlume",
			current, len(migrations))
	}

	for i := current; i < len(migrations); i++ {
		if err := db.applyMigration(ctx, i+1, migrations[i]); err != nil {
			return err
		}
	}
	return nil
}

func (db *DB) schemaVersion(ctx context.Context) (int, error) {
	var v sql.NullInt64
	if err := db.sql.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_version`).Scan(&v); err != nil {
		return 0, fmt.Errorf("read schema version: %w", err)
	}
	return int(v.Int64), nil
}

func (db *DB) applyMigration(ctx context.Context, version int, stmt string) error {
	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migration %d: %w", version, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, stmt); err != nil {
		return fmt.Errorf("migration %d: %w", version, err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO schema_version (version) VALUES (?)`, version); err != nil {
		return fmt.Errorf("migration %d: record version: %w", version, err)
	}
	return tx.Commit()
}
