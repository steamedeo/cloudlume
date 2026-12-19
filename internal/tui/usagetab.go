package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/steamedeo/cloudlume/internal/usage"
)

// Tabs of the settings area.
const (
	settingsGeneral = iota
	settingsUsage
)

var settingsTabs = []string{"General", "API usage"}

// usageTab is the state of the settings tab listing API usage per day.
type usageTab struct {
	days    []usage.Summary // newest first
	loading bool
	err     error
	cursor  int
}

type usageHistoryMsg struct {
	days []usage.Summary
	err  error
}

// switchSettingsTab moves delta tabs on. Opening the usage tab reads the
// history from the local database.
func (m *Model) switchSettingsTab(delta int) tea.Cmd {
	p := &m.settingsPage
	p.tab = (p.tab + delta + len(settingsTabs)) % len(settingsTabs)
	if p.tab != settingsUsage {
		return nil
	}
	p.usage.loading, p.usage.cursor = true, 0
	meter := m.usage
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		days, err := meter.History(ctx, usage.KeepDays)
		return usageHistoryMsg{days: days, err: err}
	}
}

func (m *Model) applyUsageHistory(msg usageHistoryMsg) {
	u := &m.settingsPage.usage
	u.days, u.err, u.loading = msg.days, msg.err, false
	u.cursor = clampInt(u.cursor, 0, len(m.usageDays())-1)
}

// usageDays is the history with today's counts as they are right now.
func (m Model) usageDays() []usage.Summary {
	days := []usage.Summary{m.usage.Today()}
	for _, d := range m.settingsPage.usage.days {
		if d.Day != days[0].Day {
			days = append(days, d)
		}
	}
	return days
}

// handleUsageTabKey reports whether it used the key.
func (m *Model) handleUsageTabKey(key string) bool {
	u := &m.settingsPage.usage
	move := func(delta int) { u.cursor = clampInt(u.cursor+delta, 0, len(m.usageDays())-1) }
	switch key {
	case "up", "k":
		move(-1)
	case "down", "j":
		move(1)
	case "pgup":
		move(-10)
	case "pgdown":
		move(10)
	case "esc":
		m.settingsPage.tab = settingsGeneral
	case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9":
		// Would switch the resource tab hidden behind the settings.
	default:
		return false
	}
	return true
}

// usageTotal sums the last n calendar days, today included.
func usageTotal(days []usage.Summary, n int) (calls, metrics int) {
	today, err := time.Parse(time.DateOnly, days[0].Day)
	if err != nil {
		return 0, 0
	}
	first := today.AddDate(0, 0, 1-n).Format(time.DateOnly)
	for _, d := range days {
		if d.Day >= first {
			calls += d.Calls
			metrics += d.Metrics
		}
	}
	return calls, metrics
}

func usageAmounts(calls, metrics int) string {
	return fmt.Sprintf("%9s %s %7s %s   %-11s", thousands(calls), plural(calls, "call ", "calls"),
		thousands(metrics), plural(metrics, "metric ", "metrics"), metricCost(metrics))
}

func (m Model) renderUsageTab(width, height int) string {
	u := m.settingsPage.usage
	line := func(style lipgloss.Style, s string) string { return style.Render(ansi.Truncate(s, width, "…")) }
	days := m.usageDays()

	var head []string
	for _, n := range []int{7, 30} {
		calls, metrics := usageTotal(days, n)
		head = append(head, line(textStyle, fmt.Sprintf("Last %2d days ", n)+usageAmounts(calls, metrics)))
	}
	switch {
	case u.err != nil:
		head = append(head, line(lipgloss.NewStyle().Foreground(colRed).Background(colBgCard), "earlier days could not be read: "+u.err.Error()))
	case u.loading:
		head = append(head, line(dimStyle, "reading earlier days…"))
	default:
		head = append(head, line(dimStyle, fmt.Sprintf("Days are kept for %d days. Costs are estimates.", usage.KeepDays)))
	}
	head = append(head, "")

	// The selected day's details go below the list when there is room.
	day := days[clampInt(u.cursor, 0, len(days)-1)]
	details := usageDetails(day, width, minInt(8, height/3))
	room := height - len(head)
	if room-len(details) < 4 {
		details = nil
	}
	listHeight := maxInt(1, minInt(len(days), room-len(details)))
	offset := clampInt(u.cursor-listHeight+1, 0, len(days)-listHeight)

	most := 0
	for _, d := range days {
		most = maxInt(most, d.Calls)
	}
	out := head
	for i := offset; i < offset+listHeight; i++ {
		out = append(out, m.usageRow(days[i], i == 0, i == u.cursor && m.focus == focusTable, most, width))
	}
	return strings.Join(append(out, details...), "\n")
}

// usageRow is one day: a bar against the busiest day, then the numbers.
func (m Model) usageRow(d usage.Summary, today, atCursor bool, most, width int) string {
	bg, fg := colBgCard, colText
	if atCursor {
		bg, fg = colBgCardHi, colSky
	}
	base := lipgloss.NewStyle().Background(bg)

	label := d.Day
	if t, err := time.Parse(time.DateOnly, d.Day); err == nil {
		label = t.Format("Mon Jan _2")
	}
	if today {
		label = "Today"
	}
	label = fmt.Sprintf("%-12s", label)
	amounts := usageAmounts(d.Calls, d.Metrics)

	bar := ""
	if room := minInt(30, width-lipgloss.Width(label+amounts)-1); room >= 5 {
		n := 0
		if most > 0 && d.Calls > 0 {
			n = maxInt(1, d.Calls*room/most)
		}
		color := usageColor(d.Calls, m.settings.DailyCalls)
		if color == colDim {
			color = colSky
		}
		bar = base.Foreground(color).Render(strings.Repeat("█", n)) + base.Render(strings.Repeat(" ", room-n+1))
	}
	text := base.Foreground(fg).Bold(atCursor)
	return padLine(ansi.Truncate(text.Render(label)+bar+text.Render(amounts), width, "…"), width, bg)
}

// usageDetails lists who made a day's calls, accounts beside services, in
// at most rows lines plus headings.
func usageDetails(d usage.Summary, width, rows int) []string {
	if d.Calls == 0 || rows < 1 {
		return nil
	}
	column := func(title string, shares []usage.Share) []string {
		out := []string{title}
		for i, s := range shares {
			if i == rows-1 && len(shares) > rows {
				rest := 0
				for _, x := range shares[i:] {
					rest += x.Calls
				}
				out = append(out, fmt.Sprintf("%8s  %d others", thousands(rest), len(shares)-i))
				break
			}
			out = append(out, fmt.Sprintf("%8s  %s", thousands(s.Calls), s.Name))
		}
		return out
	}
	left, right := column("Calls by account", d.ByAccount), column("Calls by service", d.ByService)
	colWidth := maxInt(1, width/2)
	out := []string{""}
	for i := range maxInt(len(left), len(right)) {
		cell := func(c []string) string {
			s := ""
			if i < len(c) {
				s = ansi.Truncate(c[i], colWidth-1, "…")
			}
			return s + strings.Repeat(" ", maxInt(0, colWidth-lipgloss.Width(s)))
		}
		style := textStyle
		if i == 0 {
			style = boldStyle
		}
		out = append(out, style.Render(cell(left)+cell(right)))
	}
	return out
}
