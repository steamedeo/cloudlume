package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/sahilm/fuzzy"

	"github.com/steamedeo/cloudlume/internal/model"
)

// The last tab lists every relation added by hand. Its rows are edges, not
// resources, so it is not a model.Category.
const linksTabLabel = "Manual"

// tabLabels are the tabs in display order.
func tabLabels() []string {
	out := make([]string, 0, len(model.AllCategories)+1)
	for _, c := range model.AllCategories {
		out = append(out, string(c))
	}
	return append(out, linksTabLabel)
}

func linksTabIndex() int { return len(model.AllCategories) }

func (m Model) onLinksTab() bool { return m.tabIndex == linksTabIndex() }

// linksReturnKey in the detail history stands for the manual relations
// tab; linksReturn is the state to restore there.
const linksReturnKey = "\x00manual-relations"

type linksReturn struct {
	sidebar, cursor int
	filter          string
}

// linkRow is one listed relation. The resources are nil when not scanned.
type linkRow struct {
	edge           model.Edge
	from, fromType string
	to, toType     string
	fromRes, toRes *model.Resource
}

// visibleLinks lists the manual relations touching the selected account
// (or all of them), filtered by the active query.
func (m Model) visibleLinks() []linkRow {
	account := m.selectedAccountName()
	rows := make([]linkRow, 0, len(m.manual))
	for _, e := range m.manual {
		row := linkRow{edge: e, fromRes: m.graph.Get(e.From), toRes: m.graph.Get(e.To)}
		if account != "" && !inAccount(row.fromRes, account) && !inAccount(row.toRes, account) {
			continue
		}
		row.from, row.fromType = describeEnd(e.From, row.fromRes)
		row.to, row.toType = describeEnd(e.To, row.toRes)
		rows = append(rows, row)
	}

	if m.filterQuery != "" {
		texts := make([]string, len(rows))
		for i, r := range rows {
			texts[i] = r.from + " " + string(r.edge.Kind) + " " + r.to
		}
		var out []linkRow
		for _, match := range fuzzy.Find(m.filterQuery, texts) {
			out = append(out, rows[match.Index])
		}
		return out
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].from != rows[j].from {
			return rows[i].from < rows[j].from
		}
		return rows[i].to < rows[j].to
	})
	return rows
}

func inAccount(r *model.Resource, account string) bool {
	return r != nil && r.Account == account
}

// describeEnd names one end of a relation and gives its type. An end that
// is not scanned only has its key, so the part that identifies the
// resource is used: "table/orders" from an ARN.
func describeEnd(key string, r *model.Resource) (name, typ string) {
	if r != nil {
		return r.Name, r.Type
	}
	n := 5 // provider:account:region:type:id
	if strings.HasPrefix(key, "arn:") {
		n = 6
	}
	parts := strings.SplitN(key, ":", n)
	return parts[len(parts)-1], "not scanned"
}

// handleLinksTabKey handles the keys specific to the manual relations tab.
// It reports whether it consumed the key.
func (m Model) handleLinksTabKey(key string) (Model, tea.Cmd, bool) {
	rows := m.visibleLinks()
	if m.cursor < 0 || m.cursor >= len(rows) {
		return m, nil, false
	}
	row := rows[m.cursor]
	switch key {
	case "enter":
		m.openLink(row)
		return m, nil, true
	case "d":
		return m, deleteLinkCmd(m.linksRepo, row.edge), true
	}
	return m, nil, false
}

// openLink opens a relation's source with the relation selected, or its
// target if the source is not scanned. esc returns to the tab.
func (m *Model) openLink(row linkRow) {
	back := linksReturn{sidebar: m.sidebarIndex, cursor: m.cursor, filter: m.filterQuery}
	if !m.jumpTo(row.edge.From) && !m.jumpTo(row.edge.To) {
		m.notice = notice{text: "neither resource is scanned: check the regions in Settings", err: true}
		return
	}
	m.linksReturn = back
	m.history = []string{linksReturnKey}
	m.selectManualLink(row.edge)
}

// returnToLinksTab goes back to where openLink was called.
func (m *Model) returnToLinksTab() {
	m.closeDetail()
	m.tabIndex = linksTabIndex()
	m.sidebarIndex = m.linksReturn.sidebar
	m.filterQuery = m.linksReturn.filter
	m.cursor = m.linksReturn.cursor
	m.clampCursor()
}

// selectManualLink puts the detail view's cursor on edge, and reports
// whether it is listed there.
func (m *Model) selectManualLink(edge model.Edge) bool {
	r := m.selectedResource()
	if r == nil || !m.detailOpen {
		return false
	}
	for i, l := range m.detailLinks(*r) {
		if l.Manual != nil && *l.Manual == edge {
			m.linkCursor = i
			return true
		}
	}
	return false
}

func (m Model) renderLinksTab(rows []linkRow, width, height int) string {
	// FROM and TO share what the fixed columns leave; types only show when
	// there is room for them.
	const kindWidth = 12
	labels := []string{"FROM", "RELATION", "TO"}
	widths := []int{0, kindWidth, 0}
	types := width >= 90
	if types {
		labels = []string{"FROM", "TYPE", "RELATION", "TO", "TYPE"}
		widths = []int{0, typeColumnWidth(width), kindWidth, 0, typeColumnWidth(width)}
	}
	flex := width - len(labels)
	for _, w := range widths {
		flex -= w
	}
	cols := make([]col, len(labels))
	for i := range labels {
		w := widths[i]
		if w == 0 {
			w = maxInt(4, flex/2)
		}
		cols[i] = col{labels[i], w}
	}

	lines := []string{renderRow(cols, labels, boldStyle, false)}
	if len(rows) == 0 {
		msg := "  no manual relations yet: open a resource and press a to add one"
		switch {
		case m.filterQuery != "":
			msg = fmt.Sprintf("  no relations match %q", m.filterQuery)
		case len(m.manual) > 0:
			msg = "  no manual relations in this account"
		}
		lines = append(lines, dimStyle.Render(truncate(msg, width)))
	}

	body := maxInt(1, height-3) // header above, blank line and hint below
	offset := maxInt(0, m.cursor-body+1)
	for i := offset; i < len(rows) && i < offset+body; i++ {
		r := rows[i]
		cells := []string{r.from, string(r.edge.Kind), r.to}
		if types {
			cells = []string{r.from, r.fromType, string(r.edge.Kind), r.to, r.toType}
		}
		style := textStyle
		if r.fromRes == nil && r.toRes == nil {
			style = dimStyle
		}
		if i == m.cursor {
			style = lipgloss.NewStyle().Foreground(colText).Background(colBgCardHi).Bold(true)
		}
		lines = append(lines, renderRow(cols, cells, style, i == m.cursor))
	}

	hint := ""
	if len(rows) > 0 {
		hint = "enter open   d remove relation"
	}
	return strings.Join(append(lines, "", m.renderHint(hint, width)), "\n")
}

// renderHint is the bottom line of a view: the outcome of the last
// relation change if there is one, else hint.
func (m Model) renderHint(hint string, width int) string {
	switch {
	case m.notice.err:
		return lipgloss.NewStyle().Foreground(colRed).Render(truncate(m.notice.text, width))
	case m.notice.text != "":
		return lipgloss.NewStyle().Foreground(colGreen).Render(truncate(m.notice.text, width))
	}
	return dimStyle.Render(truncate(hint, width))
}
