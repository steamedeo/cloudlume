package model

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

// Snapshot is one account's resources as of one scan.
type Snapshot struct {
	Provider string
	Account  string
	// Scope describes what the scan covered (for AWS, the regions). Only
	// snapshots with the same scope are diffed, so changing the region
	// selection does not report every resource as added or removed.
	Scope     string
	ScannedAt time.Time
	Resources []Resource
}

// Change is one resource present in both snapshots whose contents differ.
type Change struct {
	Before, After Resource
	Fields        []string // what differs, e.g. "Status", "Tags", "Memory"
}

// Diff is what changed in one account between two scans.
type Diff struct {
	Account string
	Since   time.Time // when the earlier scan ran
	Added   []Resource
	Removed []Resource
	Changed []Change
}

// Empty reports whether nothing changed.
func (d Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Changed) == 0
}

// Count is the number of resources that changed in any way.
func (d Diff) Count() int {
	return len(d.Added) + len(d.Removed) + len(d.Changed)
}

// DiffResources compares two scans of the same scope, matching resources
// by Key. Result slices are sorted by name for stable display.
func DiffResources(before, after []Resource) (added, removed []Resource, changed []Change) {
	prev := make(map[string]Resource, len(before))
	for _, r := range before {
		prev[r.Key()] = r
	}
	seen := make(map[string]bool, len(after))
	for _, r := range after {
		k := r.Key()
		seen[k] = true
		old, ok := prev[k]
		if !ok {
			added = append(added, r)
			continue
		}
		if fields := changedFields(old, r); len(fields) > 0 {
			changed = append(changed, Change{Before: old, After: r, Fields: fields})
		}
	}
	for _, r := range before {
		if !seen[r.Key()] {
			removed = append(removed, r)
		}
	}
	byName := func(rs []Resource) {
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
	}
	byName(added)
	byName(removed)
	sort.SliceStable(changed, func(i, j int) bool { return changed[i].After.Name < changed[j].After.Name })
	return added, removed, changed
}

// changedFields lists the user-visible differences between two versions
// of one resource. Volatile counters that change on every scan without
// anything happening (item counts, sizes, queue depths) are ignored, or
// every scan would report changes.
func changedFields(a, b Resource) []string {
	var out []string
	if a.Name != b.Name {
		out = append(out, "Name")
	}
	if a.Status != b.Status {
		out = append(out, "Status")
	}
	if a.Exposure != b.Exposure {
		out = append(out, "Exposure")
	}
	if !tagsEqual(a.Tags, b.Tags) {
		out = append(out, "Tags")
	}
	if !relationsEqual(a.Relations, b.Relations) {
		out = append(out, "Relations")
	}

	av := detailMap(a.Details)
	bv := detailMap(b.Details)
	var labels []string
	for l := range av {
		labels = append(labels, l)
	}
	for l := range bv {
		if _, ok := av[l]; !ok {
			labels = append(labels, l)
		}
	}
	sort.Strings(labels)
	for _, l := range labels {
		if volatileDetail(l) {
			continue
		}
		if av[l] != bv[l] {
			out = append(out, l)
		}
	}
	return out
}

func detailMap(ds []Detail) map[string]string {
	m := make(map[string]string, len(ds))
	for _, d := range ds {
		m[d.Label] = d.Value
	}
	return m
}

// volatileDetail reports detail labels whose values drift with traffic,
// not configuration.
func volatileDetail(label string) bool {
	l := strings.ToLower(label)
	for _, w := range []string{"count", "size", "messages", "running", "pending", "targets"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

func tagsEqual(a, b map[string]string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func relationsEqual(a, b []Relation) bool {
	set := func(rs []Relation) map[Relation]bool {
		m := make(map[Relation]bool, len(rs))
		for _, r := range rs {
			m[r] = true
		}
		return m
	}
	sa, sb := set(a), set(b)
	if len(sa) != len(sb) {
		return false
	}
	for r := range sa {
		if !sb[r] {
			return false
		}
	}
	return true
}

// PartialError reports that a fetch returned usable resources, but some
// services could not be read (missing permissions, a service not offered
// in a region, throttling). Callers should keep the resources and surface
// the failures as a warning rather than marking the account as failed.
type PartialError struct {
	Failures []string // one "service (region): reason" per failure
	// Skipped are parts of the scope deliberately not scanned, such as
	// opt-in regions the account has not enabled. They are notes, not
	// failures: an error with only Skipped entries is not a warning.
	Skipped []string
}

func (e *PartialError) Error() string {
	if len(e.Failures) == 0 {
		return "skipped: " + strings.Join(e.Skipped, "; ")
	}
	if len(e.Failures) == 1 {
		return "1 service failed: " + e.Failures[0]
	}
	return fmt.Sprintf("%d services failed: %s", len(e.Failures), strings.Join(e.Failures, "; "))
}

// IsPartial reports whether err is (or wraps) a *PartialError.
func IsPartial(err error) bool {
	var pe *PartialError
	return errors.As(err, &pe)
}
