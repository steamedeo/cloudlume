package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
)

// renderTabs renders the category tabs within width. When they do not all
// fit, it shows a window of tabs around the active one, with ‹ › marking
// tabs hidden on either side.
func (m Model) renderTabs(width int) string {
	labels := tabLabels()
	n := len(labels)
	rendered := make([]string, n)
	widths := make([]int, n)
	for i, label := range labels {
		if i == m.tabIndex {
			rendered[i] = pill(label, colSky, true)
		} else {
			rendered[i] = dimStyle.Render(" " + label + " ")
		}
		widths[i] = lipgloss.Width(rendered[i])
	}

	// Grow a window around the active tab, alternating right then left,
	// while it fits (reserving room for the ‹ › markers).
	lo, hi := m.tabIndex, m.tabIndex
	used := widths[m.tabIndex]
	for {
		grew := false
		if hi+1 < n && used+1+widths[hi+1]+4 <= width {
			hi++
			used += 1 + widths[hi]
			grew = true
		}
		if lo > 0 && used+1+widths[lo-1]+4 <= width {
			lo--
			used += 1 + widths[lo]
			grew = true
		}
		if !grew {
			break
		}
	}
	if lo == 0 && hi == n-1 {
		return strings.Join(rendered, " ")
	}
	var b strings.Builder
	if lo > 0 {
		b.WriteString(dimStyle.Render("‹ "))
	}
	b.WriteString(strings.Join(rendered[lo:hi+1], " "))
	if hi < n-1 {
		b.WriteString(dimStyle.Render(" ›"))
	}
	return b.String()
}

// renderTabsRow adds a right-aligned indicator next to the category tabs:
// a filter tag once confirmed, or otherwise a plain "N/total" position —
// otherwise scrolling past the first page, or an active search, has no
// visible cue. While actively typing a filter, renderFilterBar takes over
// the whole row instead (see there for why).
func (m Model) renderTabsRow(count, width int) string {
	if m.filtering {
		return m.renderFilterBar(width)
	}

	tabs := m.renderTabs(width)
	if m.detailOpen {
		return tabs
	}

	var right string
	switch {
	case m.filterQuery != "" && count == 0:
		right = dimStyle.Render(fmt.Sprintf("/%s  no matches", m.filterQuery))
	case m.filterQuery != "":
		right = dimStyle.Render(fmt.Sprintf("/%s  %d/%d", m.filterQuery, m.cursor+1, count))
	case count > 0:
		right = dimStyle.Render(fmt.Sprintf("%d/%d", m.cursor+1, count))
	default:
		return tabs
	}

	// Narrow the tabs if needed to make room for the position indicator.
	if gap := width - lipgloss.Width(tabs) - lipgloss.Width(right); gap < 1 {
		tabs = m.renderTabs(width - lipgloss.Width(right) - 1)
	}
	gap := width - lipgloss.Width(tabs) - lipgloss.Width(right)
	if gap < 1 {
		return tabs
	}
	return tabs + strings.Repeat(" ", gap) + right
}

// renderIssuesLine is a one-line warning about logins that expired and
// services the selected account(s) could not read, or "" when there are none.
func (m Model) renderIssuesLine(width int) string {
	var parts []string
	if login := m.loginWarning(); login != "" {
		parts = append(parts, login)
	}
	n := 0
	for _, a := range m.accountsInView() {
		if !m.needsLogin[a.Name] {
			n += m.issueCount(a.Name)
		}
	}
	if n > 0 {
		parts = append(parts, fmt.Sprintf("%d %s could not be read — press e for details", n, plural(n, "service", "services")))
	}
	if len(parts) == 0 {
		return ""
	}
	text := "⚠ " + strings.Join(parts, " · ")
	return lipgloss.NewStyle().Foreground(colAmber).Render(truncate(text, width))
}

// renderFilterBar renders a full-width, solid-color bar for the fuzzy
// filter input. A small corner label was too easy to miss while typing —
// this can't be — and it matches the pill convention of using the page
// background as foreground so it visually "punches through".
func (m Model) renderFilterBar(width int) string {
	text := truncate(fmt.Sprintf(" Filter: %s▏", m.filterQuery), width)
	return lipgloss.NewStyle().
		Background(colSky).
		Foreground(colBgPage).
		Bold(true).
		Width(width).
		Render(text)
}

func (m Model) renderMain(width, height int) string {
	if m.overlay != overlayNone {
		return m.renderOverlayMain(width, height)
	}
	if m.onSettings() {
		return m.renderSettingsMain(width, height)
	}

	resources := m.visibleResources()
	showAccountCol := m.selectedAccountName() == ""

	innerWidth := width - cardPaddingX // usable width inside the card's padding

	contentHeight := height - 3 // tabs + divider + one spare line
	issues := m.renderIssuesLine(innerWidth)
	if issues != "" {
		contentHeight--
	}
	if contentHeight < 3 {
		contentHeight = 3
	}

	count := len(resources)
	var content string
	switch {
	case m.onLinksTab():
		rows := m.visibleLinks()
		count = len(rows)
		content = m.renderLinksTab(rows, innerWidth, contentHeight)
	case m.detailOpen:
		content = m.renderDetailView(resources, innerWidth, contentHeight)
	default:
		content = m.renderTable(resources, innerWidth, contentHeight, showAccountCol)
	}

	tabsRow := m.renderTabsRow(count, innerWidth)

	body := tabsRow + "\n"
	if issues != "" {
		body += issues + "\n"
	}
	body += dimStyle.Render(strings.Repeat("─", innerWidth)) + "\n" + content

	// Never emit more lines than the card has room for — an overflowing
	// main panel would spill past its box and break the side-by-side join
	// with the sidebar.
	body = clampLines(body, height)
	return m.mainCard(body, width, height)
}

// renderSettingsMain renders the settings area in the main panel, with the
// same card frame and header/divider rhythm as the resource view.
func (m Model) renderSettingsMain(width, height int) string {
	innerWidth := width - cardPaddingX
	contentHeight := height - 2 // header + divider
	if contentHeight < 3 {
		contentHeight = 3
	}

	body := m.renderSettingsHeader(innerWidth) + "\n" +
		dimStyle.Render(strings.Repeat("─", innerWidth)) + "\n" +
		m.renderSettingsBody(innerWidth, contentHeight)
	return m.mainCard(clampLines(body, height), width, height)
}

// mainCard frames main-panel content, highlighting the border when the
// panel has focus.
func (m Model) mainCard(body string, width, height int) string {
	style := cardStyle
	if m.focus == focusTable {
		style = cardStyleFocused
	}
	return style.Width(width).Height(height).Render(body)
}

func clampLines(s string, maxLines int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	return strings.Join(lines, "\n")
}

type col struct {
	label string
	width int
}

func (m Model) renderTable(resources []model.Resource, width, height int, showAccount bool) string {
	cols := tableColumns(width, showAccount)

	var b strings.Builder
	b.WriteString(renderRow(cols, headerCells(cols, showAccount), boldStyle, false))
	b.WriteString("\n")

	if len(resources) == 0 {
		msg := "  no resources in this category yet"
		if m.filterQuery != "" {
			msg = fmt.Sprintf("  no resources match \"%s\"", m.filterQuery)
		} else if m.neverScanned() {
			msg = "  not scanned yet · press r to scan"
		}
		b.WriteString(dimStyle.Render(msg))
		return b.String()
	}

	maxRows := height - 1
	if maxRows < 1 {
		maxRows = 1
	}

	// Scroll the visible window so the cursor is always on screen — without
	// this, moving the cursor past the first page of rows leaves it
	// selected but never rendered, since the loop below only ever drew
	// resources[0:maxRows].
	offset := 0
	if len(resources) > maxRows {
		if m.cursor >= maxRows {
			offset = m.cursor - maxRows + 1
		}
		if offset > len(resources)-maxRows {
			offset = len(resources) - maxRows
		}
	}

	end := offset + maxRows
	if end > len(resources) {
		end = len(resources)
	}

	for i := offset; i < end; i++ {
		r := resources[i]
		cells := rowCells(r, showAccount, m.marks[r.Key()])
		selected := i == m.cursor
		rowStyle := textStyle
		if selected {
			rowStyle = lipgloss.NewStyle().Foreground(colText).Background(colBgCardHi).Bold(true)
		}
		b.WriteString(renderRow(cols, cells, rowStyle, selected))
		if i < end-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func tableColumns(width int, showAccount bool) []col {
	var cols []col
	if showAccount {
		cols = append(cols, col{"ACCOUNT", 14})
	}
	cols = append(cols,
		col{"REGION", 14},
		col{"NAME", 0}, // flexible, filled below
		col{"TYPE", typeColumnWidth(width)},
		col{"STATUS", 12},
	)

	fixed := 0
	for _, c := range cols {
		fixed += c.width
	}
	flex := width - fixed - (len(cols) * 1)
	if flex < 8 {
		flex = 8
	}
	for i := range cols {
		if cols[i].label == "NAME" {
			cols[i].width = flex
		}
	}
	return cols
}

// typeColumnWidth fits most type names ("cloudfront-distribution") on
// wide terminals but gives the name column priority on narrow ones.
func typeColumnWidth(width int) int {
	if width >= 100 {
		return 23
	}
	return 14
}

func headerCells(cols []col, showAccount bool) []string {
	cells := make([]string, len(cols))
	for i, c := range cols {
		cells[i] = c.label
	}
	return cells
}

// rowCells builds one table row. mark is "+" for a resource that is new
// since the previous scan, "~" for one that changed, or "".
func rowCells(r model.Resource, showAccount bool, mark string) []string {
	var cells []string
	if showAccount {
		cells = append(cells, r.Account)
	}
	name := r.Name
	if mark != "" {
		name = mark + " " + name
	}
	cells = append(cells, r.Region, name, r.Type, statusLabel(r))
	return cells
}

func renderRow(cols []col, cells []string, style lipgloss.Style, selected bool) string {
	var parts []string
	for i, c := range cols {
		val := ""
		if i < len(cells) {
			val = cells[i]
		}
		parts = append(parts, style.Width(c.width).MaxWidth(c.width).Render(truncate(val, c.width)))
	}
	line := strings.Join(parts, " ")
	return line
}

func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	r := []rune(s)
	if width <= 1 {
		return string(r[:width])
	}
	return string(r[:width-1]) + "…"
}
