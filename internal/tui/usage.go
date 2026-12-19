package tui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/usage"
)

const (
	// limitWarning is the share of a limit from which it is pointed out.
	limitWarning = 0.8
	// metricPrice is what AWS bills per metric read, in dollars.
	metricPrice = 0.01 / 1000
)

// blockedAction is something that would call the provider but was held
// back by a daily limit, until the user decides.
type blockedAction struct {
	reason string
	run    func(m *Model, overLimit bool) tea.Cmd
	back   overlayKind // what was open when it was held back
}

// limitReached says which daily limit is used up, or returns "".
// The limit on metrics only matters to actions that read them.
func (m Model) limitReached(metrics bool) string {
	used := m.usage.Today()
	if limit := m.settings.DailyCalls; limit > 0 && used.Calls >= limit {
		return fmt.Sprintf("%s of %s API calls used today", thousands(used.Calls), thousands(limit))
	}
	if limit := m.settings.DailyMetrics; metrics && limit > 0 && used.Metrics >= limit {
		return fmt.Sprintf("%s of %s paid metrics used today", thousands(used.Metrics), thousands(limit))
	}
	return ""
}

// guard runs an action that calls the provider, or asks first when a daily
// limit is used up. What is already running is never stopped: half a scan
// would look like resources were deleted.
func (m *Model) guard(metrics bool, run func(m *Model, overLimit bool) tea.Cmd) tea.Cmd {
	reason := m.limitReached(metrics)
	if reason == "" {
		return run(m, false)
	}
	m.blocked = &blockedAction{reason: reason, run: run, back: m.openView()}
	m.overlay = overlayLimit
	return nil
}

// openView is the open overlay, looking behind the limit prompt.
func (m Model) openView() overlayKind {
	if m.overlay == overlayLimit && m.blocked != nil {
		return m.blocked.back
	}
	return m.overlay
}

func (m Model) handleLimitKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	b := m.blocked
	switch msg.String() {
	case "enter":
		m.overlay, m.blocked = b.back, nil
		cmd := b.run(&m, true)
		return m, cmd
	case "esc", "q", "n":
		m.overlay, m.blocked = b.back, nil
	}
	return m, nil
}

func (m Model) renderLimitPrompt(width int) (title, body string) {
	lines := []string{
		textStyle.Render(truncate(m.blocked.reason+". Nothing new was started.", width)),
		"",
		dimStyle.Render(truncate("enter  continue anyway, this time only", width)),
		dimStyle.Render(truncate("esc    go back", width)),
		"",
		dimStyle.Render(truncate("The count starts over at midnight. Limits can be changed in Settings.", width)),
	}
	return lipgloss.NewStyle().Foreground(colRed).Background(colBgCard).Bold(true).Render("Daily limit reached"),
		strings.Join(lines, "\n")
}

// metered saves the API calls cmd made once it is done.
func (m Model) metered(cmd tea.Cmd) tea.Cmd {
	meter := m.usage
	return func() tea.Msg {
		msg := cmd()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = meter.Flush(ctx) // a failure is shown on the settings page
		return msg
	}
}

// markNotScanned stops accounts whose scan was held back from looking like
// they are still syncing.
func (m *Model) markNotScanned() {
	for name, st := range m.statuses {
		if st.Health == model.HealthWarn && st.Error == "" && !m.isFetching(name) {
			st.Health = model.HealthUnknown
		}
	}
}

// usageColor is dim, amber close to the limit and red once it is reached.
func usageColor(used, limit int) lipgloss.Color {
	switch {
	case limit > 0 && used >= limit:
		return colRed
	case limit > 0 && float64(used) >= limitWarning*float64(limit):
		return colAmber
	}
	return colDim
}

// usageCounter is the footer's count of today's API calls. The limits only
// show once they are close.
func (m Model) usageCounter() string {
	used := m.usage.Today()
	part := func(label string, n, limit int) string {
		color := usageColor(n, limit)
		text := label + " " + thousands(n)
		if color != colDim {
			text += "/" + thousands(limit)
		}
		return lipgloss.NewStyle().Foreground(color).Background(colBgPage).Render(text)
	}
	out := part("API", used.Calls, m.settings.DailyCalls)
	if limit := m.settings.DailyMetrics; usageColor(used.Metrics, limit) != colDim {
		out += footerDimStyle.Render(" · ") + part("metrics", used.Metrics, limit)
	}
	return out + footerDimStyle.Render(" today")
}

// usageBreakdown says who made the most calls today.
func usageBreakdown(s usage.Summary) string {
	top := func(shares []usage.Share) string {
		var parts []string
		for _, x := range shares[:minInt(3, len(shares))] {
			parts = append(parts, x.Name+" "+thousands(x.Calls))
		}
		return strings.Join(parts, ", ")
	}
	if s.Calls == 0 {
		return "No calls yet today."
	}
	return "Most calls: " + top(s.ByAccount) + "  ·  " + top(s.ByService)
}

// metricCost is roughly what n metrics cost.
func metricCost(n int) string {
	cost := float64(n) * metricPrice
	switch {
	case n == 0:
		return "$0"
	case cost < 0.01:
		return "under $0.01"
	}
	return fmt.Sprintf("about $%.2f", cost)
}

func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
