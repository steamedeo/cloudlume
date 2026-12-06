// Package settings defines cloudlume's user-editable, persisted
// preferences — the ones changed from inside the TUI rather than from the
// optional cloudlume.yaml file. It is storage-agnostic: the Repository
// interface is implemented by internal/store (SQLite), so the TUI and
// providers never depend on how settings are persisted.
package settings

import (
	"context"
	"errors"
	"sort"
)

// DefaultRegion is the single region scanned until the user picks others.
const DefaultRegion = "us-east-1"

// ErrNoRegions is returned by Validate when no region is selected — a
// scan over zero regions would silently show an empty dashboard.
var ErrNoRegions = errors.New("select at least one region to scan")

// Settings is the full set of persisted preferences. Add new fields here,
// give them a default in Default, and a key in the store's codec.
type Settings struct {
	// Regions is the set of regions resources are scanned in, for every
	// account without an explicit per-profile override in cloudlume.yaml.
	Regions []string
}

// Default returns the settings used on first run, before anything is saved.
func Default() Settings {
	return Settings{Regions: []string{DefaultRegion}}
}

// Normalized returns a copy with regions de-duplicated and sorted, so
// equal selections always compare and persist identically.
func (s Settings) Normalized() Settings {
	seen := make(map[string]bool, len(s.Regions))
	regions := make([]string, 0, len(s.Regions))
	for _, r := range s.Regions {
		if r == "" || seen[r] {
			continue
		}
		seen[r] = true
		regions = append(regions, r)
	}
	sort.Strings(regions)
	s.Regions = regions
	return s
}

// Validate reports whether the settings can be saved.
func (s Settings) Validate() error {
	if len(s.Normalized().Regions) == 0 {
		return ErrNoRegions
	}
	return nil
}

// Equal reports whether two settings hold the same values.
func (s Settings) Equal(o Settings) bool {
	a, b := s.Normalized().Regions, o.Normalized().Regions
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Repository loads and saves Settings. Load returns Default() values for
// anything never saved, so callers don't have to handle a first run.
type Repository interface {
	Load(ctx context.Context) (Settings, error)
	Save(ctx context.Context, s Settings) error
}
