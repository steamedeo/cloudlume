// Package provider defines the pluggable interface cloud backends implement,
// and a registry so the TUI layer can iterate over "whatever providers are
// wired in" without a hardcoded switch on AWS/GCP/Azure.
package provider

import (
	"context"
	"sort"

	"github.com/steamedeo/cloudlume/internal/model"
)

// Provider is one cloud backend (AWS, GCP, Azure, ...). Implementations
// discover local credentials themselves (profiles, ADC, CLI config) rather
// than accepting explicit secrets, matching cloudlume's "local creds only"
// design.
type Provider interface {
	// Name is the short provider identifier, e.g. "aws".
	Name() string

	// Accounts returns every locally-configured identity this provider
	// found (e.g. every AWS profile in ~/.aws/config).
	Accounts(ctx context.Context) ([]model.Account, error)

	// FetchResources returns the current snapshot of resources for one
	// account, across every category the provider supports.
	FetchResources(ctx context.Context, account model.Account) ([]model.Resource, error)
}

// RegionScoped is optionally implemented by providers whose scan is
// limited to a user-selected set of regions. The TUI uses it to list the
// choices on the settings page and to apply a new selection at runtime,
// without knowing which provider it is talking to.
type RegionScoped interface {
	// AvailableRegions lists every region the user can choose from.
	AvailableRegions() []model.Region

	// SetRegions replaces the selected regions. It takes effect on the
	// next FetchResources call and must be safe to call concurrently with
	// one.
	SetRegions(codes []string)
}

// Scoped is optionally implemented by providers that can describe what a
// fetch for one account covers (for AWS, its regions). Snapshots record
// it so scans are only diffed against earlier scans of the same scope.
type Scoped interface {
	Scope(account model.Account) string
}

// ScopeOf returns p's scope for account, or "" if p does not describe one.
func ScopeOf(p Provider, account model.Account) string {
	if s, ok := p.(Scoped); ok {
		return s.Scope(account)
	}
	return ""
}

var registry = map[string]Provider{}

// Register adds a provider implementation to the global registry. Providers
// call this from an init() in their own package so wiring a new cloud in
// means importing its package for side effects, nothing more.
func Register(p Provider) {
	registry[p.Name()] = p
}

// All returns every registered provider, sorted by name so anything built
// from it (like the settings page's region list) has a stable order.
func All() []Provider {
	out := make([]Provider, 0, len(registry))
	for _, p := range registry {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

// AvailableRegions returns every region offered by the region-scoped
// providers among ps, de-duplicated by code, in provider then catalog order.
func AvailableRegions(ps []Provider) []model.Region {
	seen := map[string]bool{}
	var out []model.Region
	for _, p := range ps {
		rs, ok := p.(RegionScoped)
		if !ok {
			continue
		}
		for _, r := range rs.AvailableRegions() {
			if seen[r.Code] {
				continue
			}
			seen[r.Code] = true
			out = append(out, r)
		}
	}
	return out
}

// ApplyRegions pushes a region selection to every region-scoped provider
// among ps; providers without regions are left alone.
func ApplyRegions(ps []Provider, codes []string) {
	for _, p := range ps {
		if rs, ok := p.(RegionScoped); ok {
			rs.SetRegions(codes)
		}
	}
}
