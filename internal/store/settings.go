package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/steamedeo/cloudlume/internal/settings"
)

// Setting keys. One row per field keeps each setting independently
// readable and lets new fields be added without a schema migration.
const (
	keyRegions        = "scan.regions"
	keyHiddenAccounts = "accounts.hidden"
	keyDailyCalls     = "limits.daily_calls"
	keyDailyMetrics   = "limits.daily_metrics"
	keyLookBack       = "problems.look_back"
	keyManualScan     = "scan.manual"
)

// SettingsRepo persists settings.Settings in the settings table. It
// implements settings.Repository.
type SettingsRepo struct {
	db *sql.DB
}

var _ settings.Repository = (*SettingsRepo)(nil)

// Load returns the saved settings, with defaults for anything never saved.
func (r *SettingsRepo) Load(ctx context.Context) (settings.Settings, error) {
	s := settings.Default()

	rows, err := r.db.QueryContext(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return s, fmt.Errorf("load settings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return s, fmt.Errorf("load settings: %w", err)
		}
		if err := decodeSetting(&s, key, value); err != nil {
			return s, err
		}
	}
	if err := rows.Err(); err != nil {
		return s, fmt.Errorf("load settings: %w", err)
	}
	return s.Normalized(), nil
}

// Save validates and writes every setting in one transaction.
func (r *SettingsRepo) Save(ctx context.Context, s settings.Settings) error {
	s = s.Normalized()
	if err := s.Validate(); err != nil {
		return err
	}

	values, err := encodeSettings(s)
	if err != nil {
		return err
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save settings: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for key, value := range values {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO settings (key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET
				value = excluded.value,
				updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`,
			key, value); err != nil {
			return fmt.Errorf("save setting %q: %w", key, err)
		}
	}
	return tx.Commit()
}

// encodeSettings maps each Settings field to its key and JSON value.
func encodeSettings(s settings.Settings) (map[string]string, error) {
	regions, err := json.Marshal(s.Regions)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", keyRegions, err)
	}
	hidden, err := json.Marshal(s.HiddenAccounts)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", keyHiddenAccounts, err)
	}
	return map[string]string{
		keyRegions:        string(regions),
		keyHiddenAccounts: string(hidden),
		keyDailyCalls:     strconv.Itoa(s.DailyCalls),
		keyDailyMetrics:   strconv.Itoa(s.DailyMetrics),
		keyLookBack:       s.LookBack.String(),
		keyManualScan:     strconv.FormatBool(s.ManualScan),
	}, nil
}

// decodeSetting applies one stored key/value onto s. Unknown keys are
// ignored, so a database written by a newer cloudlume still loads.
func decodeSetting(s *settings.Settings, key, value string) error {
	switch key {
	case keyRegions:
		var regions []string
		if err := json.Unmarshal([]byte(value), &regions); err != nil {
			return fmt.Errorf("decode %s: %w", keyRegions, err)
		}
		if len(regions) > 0 {
			s.Regions = regions
		}
	case keyHiddenAccounts:
		if err := json.Unmarshal([]byte(value), &s.HiddenAccounts); err != nil {
			return fmt.Errorf("decode %s: %w", keyHiddenAccounts, err)
		}
	case keyLookBack:
		d, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("decode %s: %w", key, err)
		}
		s.LookBack = d
	case keyManualScan:
		manual, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("decode %s: %w", key, err)
		}
		s.ManualScan = manual
	case keyDailyCalls, keyDailyMetrics:
		n, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("decode %s: %w", key, err)
		}
		if key == keyDailyCalls {
			s.DailyCalls = n
		} else {
			s.DailyMetrics = n
		}
	}
	return nil
}
