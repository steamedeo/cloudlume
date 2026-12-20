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
	"time"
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

	// DailyCalls and DailyMetrics are how many API calls and billable
	// metrics may be used per day before cloudlume asks. 0 is no limit.
	DailyCalls   int
	DailyMetrics int

	// LookBack is how far back problems and error logs go: one of
	// LookBacks.
	LookBack time.Duration

	// ManualScan turns off every scan the user did not ask for with the
	// refresh key: at startup and after a settings change.
	ManualScan bool
}

// DefaultLookBack is the quickest and cheapest choice.
const DefaultLookBack = time.Hour

// LookBacks are the choices for Settings.LookBack, shortest first.
var LookBacks = []time.Duration{
	time.Hour, 6 * time.Hour, 24 * time.Hour, 3 * 24 * time.Hour, 7 * 24 * time.Hour,
}

const (
	// DefaultDailyCalls is about 40 scans of four mid-sized accounts.
	DefaultDailyCalls = 20_000
	// DefaultDailyMetrics costs about $0.05.
	DefaultDailyMetrics = 5_000
)

// Default returns the settings used on first run, before anything is saved.
func Default() Settings {
	return Settings{
		Regions:      []string{DefaultRegion},
		DailyCalls:   DefaultDailyCalls,
		DailyMetrics: DefaultDailyMetrics,
		LookBack:     DefaultLookBack,
	}
}

// Normalized returns a copy with every list de-duplicated and sorted, so
// equal selections always compare and persist identically.
func (s Settings) Normalized() Settings {
	s.Regions = normalized(s.Regions)
	s.HiddenAccounts = normalized(s.HiddenAccounts)
	s.DailyCalls = max(s.DailyCalls, 0)
	s.DailyMetrics = max(s.DailyMetrics, 0)
	if !slices.Contains(LookBacks, s.LookBack) {
		s.LookBack = DefaultLookBack
	}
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
	return slices.Equal(a.Regions, b.Regions) && slices.Equal(a.HiddenAccounts, b.HiddenAccounts) &&
		a.DailyCalls == b.DailyCalls && a.DailyMetrics == b.DailyMetrics &&
		a.LookBack == b.LookBack && a.ManualScan == b.ManualScan
}

// Repository loads and saves Settings. Load returns Default() values for
// anything never saved, so callers don't have to handle a first run.
type Repository interface {
	Load(ctx context.Context) (Settings, error)
	Save(ctx context.Context, s Settings) error
}
