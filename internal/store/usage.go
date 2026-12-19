package store

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/steamedeo/cloudlume/internal/usage"
)

// usageDays is how many days of API usage are kept.
const usageDays = 90

// UsageRepo persists daily API call counts in the api_usage table. It
// implements usage.Repository.
type UsageRepo struct {
	db *sql.DB
}

var _ usage.Repository = (*UsageRepo)(nil)

// Add adds records to the stored counts and drops days that are too old.
func (r *UsageRepo) Add(ctx context.Context, records []usage.Record) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save API usage: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, u := range records {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO api_usage (day, provider, account, service, calls, metrics)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (day, provider, account, service) DO UPDATE SET
				calls = calls + excluded.calls,
				metrics = metrics + excluded.metrics`,
			u.Day, u.Provider, u.Account, u.Service, u.Calls, u.Metrics); err != nil {
			return fmt.Errorf("save API usage: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM api_usage WHERE day < date('now', 'localtime', ?)`,
		fmt.Sprintf("-%d days", usageDays)); err != nil {
		return fmt.Errorf("prune API usage: %w", err)
	}
	return tx.Commit()
}

// Day returns the counts stored for one day.
func (r *UsageRepo) Day(ctx context.Context, day string) ([]usage.Record, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT day, provider, account, service, calls, metrics FROM api_usage WHERE day = ?`, day)
	if err != nil {
		return nil, fmt.Errorf("load API usage: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []usage.Record
	for rows.Next() {
		var u usage.Record
		if err := rows.Scan(&u.Day, &u.Provider, &u.Account, &u.Service, &u.Calls, &u.Metrics); err != nil {
			return nil, fmt.Errorf("load API usage: %w", err)
		}
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load API usage: %w", err)
	}
	return out, nil
}
