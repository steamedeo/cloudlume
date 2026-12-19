package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/links"
	"github.com/steamedeo/cloudlume/internal/model"
)

// linkEditor is the state of the overlay that adds manual relations: pick
// one or more resources by searching, then what the relation is. The
// search text and cursor are the overlay's own.
type linkEditor struct {
	source  string   // key of the resource the editor was opened on
	reverse bool     // the picked resources point at source, not the reverse
	marked  []string // keys marked with space, in order
	targets []string // what is being linked; set once the kind is being chosen
	kind    int      // index into links.Kinds, while choosing
}

func (e linkEditor) choosingKind() bool { return len(e.targets) > 0 }

func (e linkEditor) isMarked(key string) bool {
	for _, k := range e.marked {
		if k == key {
			return true
		}
	}
	return false
}

// toggled returns marked with key added or removed. It copies: Model is
// passed by value, so older copies may share the slice.
func (e linkEditor) toggled(key string) []string {
	out := make([]string, 0, len(e.marked)+1)
	for _, k := range e.marked {
		if k != key {
			out = append(out, k)
		}
	}
	if len(out) == len(e.marked) {
		out = append(out, key)
	}
	return out
}

// edges are the relations the editor would save with the chosen kind.
func (e linkEditor) edges() []model.Edge {
	out := make([]model.Edge, 0, len(e.targets))
	for _, t := range e.targets {
		edge := model.Edge{From: e.source, Kind: links.Kinds[e.kind], To: t}
		if e.reverse {
			edge.From, edge.To = t, e.source
		}
		out = append(out, edge)
	}
	return out
}

// notice is a one-off message shown in the detail view until a key is
// pressed.
type notice struct {
	text string
	err  bool
}

// openLinkEditor starts adding relations to r.
func (m *Model) openLinkEditor(r model.Resource) {
	m.openOverlay(overlayLink)
	m.linkEditor = linkEditor{source: r.Key()}
}

// linkCandidates are the search results that can be linked to the source.
func (m Model) linkCandidates() []searchHit {
	hits := searchResources(m.all, m.overlayQuery)
	out := hits[:0]
	for _, h := range hits {
		if h.r.Key() != m.linkEditor.source {
			out = append(out, h)
		}
	}
	return out
}

// defaultKindIndex preselects the kind that suits what is pointed at, or
// the generic one when the targets disagree.
func (m Model) defaultKindIndex() int {
	pointedAt := m.linkEditor.targets
	if m.linkEditor.reverse {
		pointedAt = []string{m.linkEditor.source}
	}
	var kind model.RelationKind
	for _, key := range pointedAt {
		k := model.RelUnclassified
		if r := m.graph.Get(key); r != nil {
			k = links.DefaultKind(r.Category)
		}
		if kind != "" && k != kind {
			kind = model.RelUnclassified
			break
		}
		kind = k
	}
	for i, k := range links.Kinds {
		if k == kind {
			return i
		}
	}
	return 0
}

func (m Model) handleLinkEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	e := &m.linkEditor
	if msg.Type == tea.KeyTab {
		e.reverse = !e.reverse
		if e.choosingKind() {
			e.kind = m.defaultKindIndex()
		}
		return m, nil
	}

	if e.choosingKind() {
		switch msg.String() {
		case "esc":
			e.targets = nil // back to picking; query and marks are kept
		case "up", "k":
			e.kind = maxInt(0, e.kind-1)
		case "down", "j":
			e.kind = minInt(len(links.Kinds)-1, e.kind+1)
		case "enter":
			edges := e.edges()
			m.closeOverlay()
			return m, addLinksCmd(m.linksRepo, edges)
		}
		return m, nil
	}

	switch {
	case msg.Type == tea.KeyEsc:
		m.closeOverlay()
	case msg.Type == tea.KeyUp:
		m.overlayCursor = maxInt(0, m.overlayCursor-1)
	case msg.Type == tea.KeyDown:
		m.overlayCursor = clampInt(m.overlayCursor+1, 0, maxInt(0, len(m.linkCandidates())-1))
	case msg.String() == " ":
		if hits := m.linkCandidates(); m.overlayCursor < len(hits) {
			e.marked = e.toggled(hits[m.overlayCursor].r.Key())
		}
	case msg.Type == tea.KeyEnter:
		if len(e.marked) > 0 {
			e.targets = e.marked
		} else if hits := m.linkCandidates(); m.overlayCursor < len(hits) {
			e.targets = []string{hits[m.overlayCursor].r.Key()}
		}
		if e.choosingKind() {
			e.kind = m.defaultKindIndex()
		}
	case msg.Type == tea.KeyBackspace:
		if r := []rune(m.overlayQuery); len(r) > 0 {
			m.overlayQuery = string(r[:len(r)-1])
			m.overlayCursor = 0
		}
	case msg.Type == tea.KeyRunes:
		m.overlayQuery += msg.String()
		m.overlayCursor = 0
	}
	return m, nil
}

// linksChangedMsg reports the outcome of adding or deleting relations.
// It carries the change rather than the whole list, so saves that finish
// out of order cannot undo each other.
type linksChangedMsg struct {
	added   []model.Edge
	removed []model.Edge
	err     error
}

const linkSaveTimeout = 10 * time.Second

var errNoLinkStore = errors.New("no database to save relations to")

func addLinksCmd(repo links.Repository, edges []model.Edge) tea.Cmd {
	return func() tea.Msg {
		if repo == nil {
			return linksChangedMsg{err: errNoLinkStore}
		}
		ctx, cancel := context.WithTimeout(context.Background(), linkSaveTimeout)
		defer cancel()
		if err := repo.Add(ctx, edges...); err != nil {
			return linksChangedMsg{err: err}
		}
		return linksChangedMsg{added: edges}
	}
}

func deleteLinkCmd(repo links.Repository, edge model.Edge) tea.Cmd {
	return func() tea.Msg {
		if repo == nil {
			return linksChangedMsg{err: errNoLinkStore}
		}
		ctx, cancel := context.WithTimeout(context.Background(), linkSaveTimeout)
		defer cancel()
		if err := repo.Delete(ctx, edge); err != nil {
			return linksChangedMsg{err: err}
		}
		return linksChangedMsg{removed: []model.Edge{edge}}
	}
}

// applyLinksChanged updates the graph once a change is safely stored.
func (m Model) applyLinksChanged(msg linksChangedMsg) Model {
	if msg.err != nil {
		m.notice = notice{text: msg.err.Error(), err: true}
		return m
	}

	drop := map[model.Edge]bool{}
	for _, e := range append(append([]model.Edge(nil), msg.added...), msg.removed...) {
		drop[e] = true
	}
	kept := make([]model.Edge, 0, len(m.manual)+len(msg.added))
	for _, e := range m.manual {
		if !drop[e] {
			kept = append(kept, e)
		}
	}
	m.manual = append(kept, msg.added...)
	m.rebuildIndex()

	verb, n := "added", len(msg.added)
	if len(msg.removed) > 0 {
		verb, n = "removed", len(msg.removed)
	}
	m.notice = notice{text: fmt.Sprintf("%s %d %s", verb, n, plural(n, "relation", "relations"))}

	// Put the cursor on what was just added.
	if r := m.selectedResource(); r != nil && m.detailOpen && len(msg.added) > 0 {
		shown := false
		for i, l := range m.detailLinks(*r) {
			if l.Manual != nil && *l.Manual == msg.added[0] {
				m.linkCursor, shown = i, true
			}
		}
		if !shown && len(msg.added) == 1 {
			m.notice.text = "the scan already found this relation"
		}
	}
	return m
}

// selectedManualLink is the user-added relation under the detail view's
// cursor, if that is what is selected.
func (m Model) selectedManualLink() *model.Edge {
	r := m.selectedResource()
	if r == nil {
		return nil
	}
	ls := m.detailLinks(*r)
	if len(ls) == 0 {
		return nil
	}
	return ls[clampInt(m.linkCursor, 0, len(ls)-1)].Manual
}

func (m Model) resourceName(key string) string {
	if r := m.graph.Get(key); r != nil {
		return r.Name
	}
	return key
}

// renderLinkEditor returns the overlay's title and body.
func (m Model) renderLinkEditor(width, height int) (string, string) {
	e := m.linkEditor
	source := m.resourceName(e.source)
	sentence := func(middle, other string) string {
		if e.reverse {
			return other + " " + middle + " " + source
		}
		return source + " " + middle + " " + other
	}
	bar := lipgloss.NewStyle().Background(colSky).Foreground(colBgPage).Bold(true).Width(width)

	if e.choosingKind() {
		other := m.resourceName(e.targets[0])
		if n := len(e.targets); n > 1 {
			other = fmt.Sprintf("%d resources", n)
		}
		var lines []string
		for i, k := range links.Kinds {
			text := truncate("  "+sentence(string(k), other), width)
			if i == e.kind {
				lines = append(lines, lipgloss.NewStyle().Foreground(colSky).Background(colBgCardHi).Bold(true).
					Width(width).Render(text))
			} else {
				lines = append(lines, textStyle.Render(text))
			}
		}
		return bar.Render(truncate(" What is the relation?", width)), clampLines(strings.Join(lines, "\n"), height)
	}

	title := bar.Render(truncate(" Add relation: "+sentence("→", m.overlayQuery+"▏"), width))
	if strings.TrimSpace(m.overlayQuery) == "" {
		hint := "  type to find the resource it points at, by name, ARN, endpoint or tag"
		if e.reverse {
			hint = "  type to find the resource that points at it, by name, ARN, endpoint or tag"
		}
		if n := len(e.marked); n > 0 {
			hint = fmt.Sprintf("  %d marked: type to find more, or press enter to continue", n)
		}
		return title, dimStyle.Render(truncate(hint, width))
	}
	hits := m.linkCandidates()
	if len(hits) == 0 {
		return title, dimStyle.Render(truncate(fmt.Sprintf("  nothing matches %q", m.overlayQuery), width))
	}
	return title, renderHits(hits, m.overlayCursor, width, height, e.isMarked)
}
