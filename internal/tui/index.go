package tui

import (
	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

// applyCached shows the last saved snapshot of every discovered account
// until its live scan lands, so startup is instant and the dashboard is
// usable offline. Snapshots of accounts no longer discovered (removed or
// excluded profiles) are dropped.
func (m *Model) applyCached() {
	if len(m.pending) == 0 {
		return
	}
	withCache := 0
	for _, a := range m.accounts {
		snap, ok := m.pending[a.Name]
		if !ok {
			continue
		}
		withCache++
		m.byAccount[a.Name] = snap.Resources
		m.cached[a.Name] = true
		st := m.statuses[a.Name]
		st.ResourceCount = len(snap.Resources)
		st.LastRefresh = snap.ScannedAt
	}
	m.pending = map[string]model.Snapshot{}
	if withCache > 0 && withCache == len(m.accounts) {
		m.loadDone = true
	}
	m.rebuildIndex()
}

// rebuildIndex flattens every account's resources, rebuilds the relation
// graph over them and refreshes the new/changed markers.
func (m *Model) rebuildIndex() {
	var all []model.Resource
	for _, name := range m.sortedAccountNames() {
		all = append(all, m.byAccount[name]...)
	}
	m.all = all
	m.graph = model.BuildGraph(all, m.manual...)

	m.known = map[string][]model.Problem{}
	for _, a := range m.accounts {
		if d := provider.DiagnoserFor(m.providers, a.Provider); d != nil {
			complete := !m.cached[a.Name] && len(m.issues[a.Name]) == 0
			m.known[a.Name] = d.KnownProblems(m.byAccount[a.Name], complete)
		}
	}
	m.refreshProblems()

	m.marks = map[string]string{}
	for _, d := range m.diffs {
		for _, r := range d.Added {
			m.marks[r.Key()] = "+"
		}
		for _, c := range d.Changed {
			m.marks[c.After.Key()] = "~"
		}
	}
}

// changeCount is how many resources changed across every account's last
// scan.
func (m Model) changeCount() int {
	n := 0
	for _, d := range m.diffs {
		n += d.Count()
	}
	return n
}

// issueCount is how many service failures the given account (or, for "",
// every account) reported in its last fetch.
func (m Model) issueCount(account string) int {
	if account != "" {
		return len(m.issues[account])
	}
	n := 0
	for _, is := range m.issues {
		n += len(is)
	}
	return n
}

func categoryIndex(c model.Category) int {
	for i, cat := range model.AllCategories {
		if cat == c {
			return i
		}
	}
	return -1
}

// jumpTo selects the resource with key in its category and opens its
// detail view. The account view is kept: from All Accounts it stays there,
// from a single account it moves to the resource's own account (the same
// one unless the relation crosses accounts). It reports false, changing
// nothing, when the resource is not (or no longer) scanned.
func (m *Model) jumpTo(key string) bool {
	r := m.graph.Get(key)
	if r == nil {
		return false
	}
	tab := categoryIndex(r.Category)
	if tab < 0 {
		return false
	}
	prev := *m
	onAccount := m.selectedAccountName() != ""
	m.sidebarIndex = 0
	if onAccount {
		for i, name := range m.sortedAccountNames() {
			if name == r.Account {
				m.sidebarIndex = i + 1
			}
		}
	}
	m.tabIndex = tab
	m.filterQuery = ""
	m.filtering = false
	for i, v := range m.visibleResources() {
		if v.Key() == key {
			m.cursor = i
			m.focus = focusTable
			m.detailOpen = true
			m.detailScroll = 0
			m.linkCursor = 0
			return true
		}
	}
	*m = prev
	return false
}

// selectedResource is the resource under the table cursor, if any.
func (m Model) selectedResource() *model.Resource {
	rs := m.visibleResources()
	if m.cursor < 0 || m.cursor >= len(rs) {
		return nil
	}
	return &rs[m.cursor]
}

// closeDetail leaves the detail view, resetting its navigation state.
func (m *Model) closeDetail() {
	m.detailOpen = false
	m.detailScroll = 0
	m.linkCursor = 0
	m.history = nil
}
