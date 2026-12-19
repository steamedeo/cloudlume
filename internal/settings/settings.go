// Package settings defines cloudlume's user-editable, persisted
// preferences — the ones changed from inside the TUI rather than from the
// optional cloudlume.yaml file. It is storage-agnostic: the Repository
// interface is implemented by internal/store (SQLite), so the TUI and
// providers never depend on how settings are persisted.
package settings

import (
	"context"
	"errors"
	"slices"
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

	// HiddenAccounts are profiles neither shown nor scanned. Hidden ones
	// are stored rather than shown ones, so a new profile shows up without
	// having to be selected.
	HiddenAccounts []string
}

// Default returns the settings used on first run, before anything is saved.
func Default() Settings {
	return Settings{Regions: []string{DefaultRegion}}
}

// Normalized returns a copy with every list de-duplicated and sorted, so
// equal selections always compare and persist identically.
func (s Settings) Normalized() Settings {
	s.Regions = normalized(s.Regions)
	s.HiddenAccounts = normalized(s.HiddenAccounts)
	return s
}

func normalized(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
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
	a, b := s.Normalized(), o.Normalized()
	return slices.Equal(a.Regions, b.Regions) && slices.Equal(a.HiddenAccounts, b.HiddenAccounts)
}

// Repository loads and saves Settings. Load returns Default() values for
// anything never saved, so callers don't have to handle a first run.
type Repository interface {
	Load(ctx context.Context) (Settings, error)
	Save(ctx context.Context, s Settings) error
}
