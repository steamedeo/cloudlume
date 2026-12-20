package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
)

const sidebarWidth = 28

func (m Model) renderSidebar(height int) string {
	style := cardStyle
	if m.focus == focusSidebar {
		style = cardStyleFocused
	}

	var rows []string
	rows = append(rows, boldStyle.Render("Accounts"), "")

	totalResources := 0
	for _, rs := range m.byAccount {
		totalResources += len(rs)
	}
	rows = append(rows, m.sidebarRow(sidebarAll, model.HealthOK, totalResources, m.sidebarIndex == 0, m.refreshing()))

	for i, name := range m.sortedAccountNames() {
		st := m.statuses[name]
		health := model.HealthUnknown
		count := 0
		if st != nil {
			health = st.Health
			count = st.ResourceCount
		}
		rows = append(rows, m.sidebarRow(name, health, count, m.sidebarIndex == i+1, m.isFetching(name)))
	}

	// The Settings row is pinned to the bottom of the card, under a
	// divider. Account rows get whatever height is left: never emit more
	// lines than the card has room for, or the sidebar would spill past
	// its box and break the side-by-side join with the main panel.
	footer := []string{
		dimStyle.Render(strings.Repeat("─", sidebarWidth-cardPaddingX)),
		m.settingsRow(m.onSettings()),
	}
	room := height - len(footer)
	if room < 0 {
		room = 0
	}
	if len(rows) > room {
		rows = rows[:room]
	}
	for len(rows) < room {
		rows = append(rows, "")
	}
	rows = append(rows, footer...)
	if len(rows) > height {
		rows = rows[len(rows)-height:] // tiny terminals: keep Settings visible
	}

	content := strings.Join(rows, "\n")
	return style.Width(sidebarWidth).Height(height).Render(content)
}

// settingsRow renders the pinned Settings entry: the same selection
// indicator as account rows, with the region count (or an unsaved-edits
// marker) where accounts show their resource count.
func (m Model) settingsRow(selected bool) string {
	inner := sidebarWidth - cardPaddingX

	bg := colBgCard
	labelColor := colText
	if selected {
		bg = colBgCardHi
		labelColor = colSky
	}
	base := lipgloss.NewStyle().Background(bg)

	indicator := base.Foreground(bg).Render("▎")
	if selected {
		indicator = base.Foreground(colSky).Render("▎")
	}
	icon := base.Foreground(colViolet).Render("≡")
	label := base.Foreground(labelColor).Bold(selected).Render("Settings")
	left := indicator + base.Render(" ") + icon + base.Render(" ") + label

	var right string
	if m.settingsPage.dirty(m.settings) {
		right = base.Foreground(colAmber).Render("unsaved")
	} else {
		n := len(m.settings.Regions)
		right = base.Foreground(colDim).Render(fmt.Sprintf("%d %s", n, plural(n, "region", "regions")))
	}

	pad := inner - lipgloss.Width(left) - lipgloss.Width(right)
	if pad < 1 {
		return padLine(left, inner, bg)
	}
	return left + base.Render(strings.Repeat(" ", pad)) + right
}

// sidebarRow renders one account row. While the account is being fetched
// its health dot becomes the refresh spinner (same width, so nothing
// shifts).
func (m Model) sidebarRow(name string, health model.Health, count int, selected, fetching bool) string {
	// One indicator column + one space, dot + space, then name/pad/count.
	inner := sidebarWidth - cardPaddingX // usable width inside the card's padding
	const indicatorWidth = 2             // "▎ "

	countRaw, countColor := fmt.Sprintf("%d", count), colDim
	if m.needsLogin[name] && !fetching {
		countRaw, countColor = "login", colAmber
	}
	nameWidth := inner - indicatorWidth - 2 - len(countRaw) - 1
	if nameWidth < 1 {
		nameWidth = 1
	}
	name = truncate(name, nameWidth)

	bg := colBgCard
	nameColor := colText
	if selected {
		bg = colBgCardHi
		nameColor = colSky
	}

	indicator := lipgloss.NewStyle().Foreground(bg).Background(bg).Render("▎")
	if selected {
		indicator = lipgloss.NewStyle().Foreground(colSky).Background(bg).Render("▎")
	}

	dot := lipgloss.NewStyle().Foreground(healthColor(health)).Background(bg).Render("●")
	if fetching {
		dot = lipgloss.NewStyle().Foreground(colSky).Background(bg).Render(m.spinnerFrame())
	}
	nameRendered := lipgloss.NewStyle().Foreground(nameColor).Background(bg).Bold(selected).Render(name)
	label := fmt.Sprintf("%s %s %s", indicator, dot, nameRendered)

	countStr := lipgloss.NewStyle().Foreground(countColor).Background(bg).Render(countRaw)

	pad := inner - lipgloss.Width(label) - lipgloss.Width(countStr)
	if pad < 1 {
		pad = 1
	}
	padding := lipgloss.NewStyle().Background(bg).Render(strings.Repeat(" ", pad))

	return label + padding + countStr
}
