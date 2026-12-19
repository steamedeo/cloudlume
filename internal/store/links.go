package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/steamedeo/cloudlume/internal/links"
	"github.com/steamedeo/cloudlume/internal/model"
)

// LinksRepo persists user-added relations in the manual_links table, which
// no scan ever touches. It implements links.Repository.
type LinksRepo struct {
	db *sql.DB
}

var _ links.Repository = (*LinksRepo)(nil)

// List returns every saved link, oldest first.
func (r *LinksRepo) List(ctx context.Context) ([]model.Edge, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT from_key, kind, to_key FROM manual_links ORDER BY created_at, rowid`)
	if err != nil {
		return nil, fmt.Errorf("load manual relations: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []model.Edge
	for rows.Next() {
		var e model.Edge
		if err := rows.Scan(&e.From, &e.Kind, &e.To); err != nil {
			return nil, fmt.Errorf("load manual relations: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load manual relations: %w", err)
	}
	return out, nil
}

// Add validates and saves edges in one transaction.
func (r *LinksRepo) Add(ctx context.Context, edges ...model.Edge) error {
	for _, e := range edges {
		if err := links.Validate(e); err != nil {
			return err
		}
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save relation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, e := range edges {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO manual_links (from_key, kind, to_key) VALUES (?, ?, ?)
			ON CONFLICT DO NOTHING`, e.From, string(e.Kind), e.To); err != nil {
			return fmt.Errorf("save relation: %w", err)
		}
	}
	return tx.Commit()
}

// Delete removes one link.
func (r *LinksRepo) Delete(ctx context.Context, e model.Edge) error {
	if _, err := r.db.ExecContext(ctx,
		`DELETE FROM manual_links WHERE from_key = ? AND kind = ? AND to_key = ?`,
		e.From, string(e.Kind), e.To); err != nil {
		return fmt.Errorf("delete relation: %w", err)
	}
	return nil
}
