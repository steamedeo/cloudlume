package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
)

func (m Model) renderHeader() string {
	wordmark := gradientText("cloudlume", hexSky, hexViolet, true)

	ok, warn, down := 0, 0, 0
	for _, st := range m.statuses {
		switch st.Health {
		case model.HealthOK:
			ok++
		case model.HealthWarn:
			warn++
		case model.HealthDown:
			down++
		}
	}

	var pills []string
	problems := m.problemsPill()
	if problems != "" {
		pills = append(pills, problems)
	}
	if ok > 0 {
		pills = append(pills, pill(fmt.Sprintf("%d UP", ok), colGreen, true))
	}
	if warn > 0 {
		pills = append(pills, pill(fmt.Sprintf("%d SYNCING", warn), colAmber, true))
	}
	if down > 0 {
		pills = append(pills, pill(fmt.Sprintf("%d ERROR", down), colRed, true))
	}
	if n := m.changeCount(); n > 0 {
		pills = append(pills, pill(fmt.Sprintf("Δ %d", n), colViolet, true))
	}
	if m.refreshing() {
		pills = append(pills, pill(m.spinnerFrame()+" REFRESHING", colSky, true))
	}
	status := strings.Join(pills, " ")

	// When the last fetch landed. Refresh is manual, so this is how stale
	// the data is, and it shows a refresh that changed nothing still
	// completed. There is no wall clock: the view only redraws on input
	// or fetch events, so a clock would sit frozen.
	var synced string
	if t := m.lastSynced(); !t.IsZero() {
		label := "synced " + t.Format("15:04:05")
		if len(m.cached) > 0 {
			// Still showing the snapshot saved by an earlier run.
			label = "cached " + t.Local().Format("Jan 2 15:04")
		}
		synced = lipgloss.NewStyle().Foreground(colText).Background(colBgPage).Render(label)
	}

	left := wordmark
	right := status
	if right != "" && synced != "" {
		right += "  "
	}
	right += synced

	leftW := lipgloss.Width(left)
	rightW := lipgloss.Width(right)
	if leftW+1+rightW > m.width {
		// Of everything on the right, problems matter most.
		right = problems
		rightW = lipgloss.Width(right)
	}
	// If there's still no room for both sides, drop the right side rather
	// than let the line run wider
	// than the terminal — an overlong line gets soft-wrapped by the outer
	// page style, which corrupts the whole layout below it, not just this
	// row.
	var line string
	if leftW+1+rightW > m.width {
		line = padLine(left, m.width, colBgPage)
	} else {
		gap := m.width - leftW - rightW
		line = left + lipgloss.NewStyle().Background(colBgPage).Render(strings.Repeat(" ", gap)) + right
	}
	line = padLine(line, m.width, colBgPage)

	rule := gradientRule(m.width, hexSky, hexViolet)

	return line + "\n" + rule
}

func (m Model) renderFooter() string {
	legend := "↑/↓ select   ←/→ panel   enter details   / filter   f search   w problems   p entry points   c changes   tab/0-9 category   r refresh   q quit"
	switch {
	case m.overlay == overlaySearch:
		legend = "type to search   ↑/↓ select   enter open   esc close"
	case m.overlay == overlayLink && m.linkEditor.choosingKind():
		legend = "↑/↓ select   enter save   tab flip direction   esc back"
	case m.overlay == overlayLink:
		legend = "type to search   ↑/↓ select   space mark several   enter continue   tab flip direction   esc cancel"
	case m.overlay == overlayProblems:
		legend = "↑/↓ select   enter open   o search all Lambda logs   t time span   r check again   e unread services   esc close"
	case m.overlay == overlayLogSearch && m.search.stopped != "":
		legend = "↑/↓ select   enter read   c continue   r start over   esc back"
	case m.overlay == overlayLogSearch:
		legend = "↑/↓ select   enter read   t time span   r search again   esc back"
	case m.overlay == overlayLimit:
		legend = "enter continue anyway   esc go back"
	case m.overlay == overlayLogs:
		legend = "↑/↓ select   pgup/pgdn scroll   t time span   r reload   esc back"
		if m.search.active {
			legend = "enter open function   " + legend
		}
	case m.overlay != overlayNone:
		legend = "↑/↓ select   enter open   esc close"
	case m.filtering:
		legend = "type to filter   enter confirm   esc cancel"
	case m.detailOpen && m.focus == focusTable && !m.onSettings():
		legend = "↑/↓ relation   enter follow   a add relation   esc back   pgup/pgdn scroll   f search   q quit"
	case m.onLinksTab() && m.focus == focusTable && !m.onSettings():
		legend = "↑/↓ select   enter open   d remove relation   / filter   ←/→ panel   tab/0-9 category   r refresh   q quit"
	case m.onSettings() && m.focus == focusTable && m.settingsPage.tab == settingsUsage:
		legend = "↑/↓ select day   tab general settings   ← accounts   q quit"
	case m.onSettings() && m.focus == focusTable:
		legend = "tab API usage   ↑/↓ move   space toggle   0-9 edit limit   enter save   esc discard   ← accounts   q quit"
	case m.onSettings():
		legend = "↑/↓ select   enter/→ open settings   r refresh   q quit"
	}
	// An overlong line would be soft-wrapped and break the layout. When
	// space runs out the version goes first, then the end of the legend,
	// and the API counter only on very narrow terminals.
	right := m.usageCounter()
	if withVersion := right + footerDimStyle.Render("   cloudlume "+appVersion); lipgloss.Width(legend)+2+lipgloss.Width(withVersion) <= m.width {
		right = withVersion
	}
	rightW := lipgloss.Width(right)
	if rightW > m.width/2 {
		return padLine(footerDimStyle.Render(truncate(legend, m.width)), m.width, colBgPage)
	}
	left := footerDimStyle.Render(truncate(legend, m.width-rightW-2))
	leftW := lipgloss.Width(left)
	gap := m.width - leftW - rightW
	line := left + lipgloss.NewStyle().Background(colBgPage).Render(strings.Repeat(" ", gap)) + right
	return padLine(line, m.width, colBgPage)
}
