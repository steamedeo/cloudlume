package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

const logsTimeout = 45 * time.Second

// logWindows are the time spans t switches between.
var logWindows = []struct {
	span  time.Duration
	label string
}{
	{time.Hour, "last hour"},
	{24 * time.Hour, "last 24 hours"},
}

// logsView is the state of the error logs overlay. It is dropped when the
// overlay closes: logs may hold sensitive data, so they are never kept.
type logsView struct {
	resource model.Resource
	window   int // index into logWindows
	loading  bool
	report   model.LogReport
	err      error
	scroll   int // first visible line of the selected message
}

type logsMsg struct {
	gen    int
	report model.LogReport
	err    error
}

// openLogs shows r's error logs and starts reading them.
func (m *Model) openLogs(r model.Resource) tea.Cmd {
	m.openOverlay(overlayLogs)
	m.logs = logsView{resource: r}
	return m.loadLogs()
}

func (m *Model) loadLogs() tea.Cmd {
	r := m.logs.resource
	reader := provider.LogReaderFor(m.providers, r)
	if reader == nil {
		return nil
	}
	m.logsGen++ // results of an earlier read are dropped
	m.logs.loading, m.logs.err, m.logs.report, m.logs.scroll = true, nil, model.LogReport{}, 0
	m.overlayCursor = 0

	gen, window := m.logsGen, logWindows[m.logs.window].span
	account := model.Account{Provider: r.Provider, Name: r.Account, ID: r.AccountID}
	return m.metered(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), logsTimeout)
		defer cancel()
		report, err := reader.ErrorLogs(ctx, account, r, window)
		return logsMsg{gen: gen, report: report, err: err}
	})
}

func (m *Model) applyLogs(msg logsMsg) {
	if m.openView() != overlayLogs || msg.gen != m.logsGen {
		return
	}
	m.logs.loading, m.logs.report, m.logs.err = false, msg.report, msg.err
}

func (m Model) handleLogsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	move := func(delta int) {
		next := clampInt(m.overlayCursor+delta, 0, maxInt(0, len(m.logs.report.Groups)-1))
		if next != m.overlayCursor {
			m.overlayCursor, m.logs.scroll = next, 0
		}
	}
	switch msg.String() {
	case "esc", "q", "o":
		m.closeOverlay()
	case "up", "k":
		move(-1)
	case "down", "j":
		move(1)
	case "pgdown", "ctrl+d":
		m.logs.scroll = minInt(m.logs.scroll+10, m.logsMaxScroll())
	case "pgup", "ctrl+u":
		m.logs.scroll = maxInt(0, m.logs.scroll-10)
	case "r":
		if !m.logs.loading {
			cmd := m.guard(false, func(m *Model, _ bool) tea.Cmd { return m.loadLogs() })
			return m, cmd
		}
	case "t":
		cmd := m.guard(false, func(m *Model, _ bool) tea.Cmd {
			m.logs.window = (m.logs.window + 1) % len(logWindows)
			return m.loadLogs()
		})
		return m, cmd
	}
	return m, nil
}

// logsTitle says whose logs these are and what was found.
func (m Model) logsTitle(width int) string {
	const label = "Error logs"
	parts := []string{m.logs.resource.Name, logWindows[m.logs.window].label}
	if rep := m.logs.report; rep.Errors > 0 {
		parts = append(parts, fmt.Sprintf("%d %s, %d different", rep.Errors, plural(rep.Errors, "error", "errors"), len(rep.Groups)))
		if rep.Partial {
			parts = append(parts, "newest only")
		}
	}
	return boldStyle.Render(label) + dimStyle.Render(ansi.Truncate("  "+strings.Join(parts, " · "), maxInt(0, width-len(label)), "…"))
}

// logsLayout splits the height between the list of errors and the
// selected message.
func (m Model) logsLayout(height int) (list, message int) {
	list = minInt(len(m.logs.report.Groups), maxInt(1, height/3))
	return list, maxInt(1, height-list-2) // blank line and heading between
}

func (m Model) logsMessage(width int) []string {
	groups := m.logs.report.Groups
	if m.overlayCursor >= len(groups) {
		return nil
	}
	text := strings.ReplaceAll(groups[m.overlayCursor].Sample, "\t", "    ")
	return strings.Split(ansi.Hardwrap(text, maxInt(1, width), true), "\n")
}

func (m Model) logsMaxScroll() int {
	width, height := m.overlaySize()
	_, room := m.logsLayout(height)
	return maxInt(0, len(m.logsMessage(width))-room)
}

func (m Model) renderLogs(width, height int) string {
	line := func(style lipgloss.Style, s string) string {
		return style.Render(ansi.Truncate(s, width, "…"))
	}
	window := logWindows[m.logs.window].label
	switch {
	case m.logs.loading:
		return line(dimStyle, "  reading logs…")
	case m.logs.err != nil:
		return line(lipgloss.NewStyle().Foreground(colRed), "  could not read the logs: "+m.logs.err.Error())
	case len(m.logs.report.Groups) == 0:
		text := "  no errors logged in the " + window
		if m.logs.report.Partial {
			text = "  no errors in the newest messages of the " + window + ", older ones were not read"
		}
		if m.logs.window == 0 {
			text += " (t looks back 24 hours)"
		}
		return line(dimStyle, text)
	}

	listRows, room := m.logsLayout(height)
	var out []string
	offset := maxInt(0, m.overlayCursor-listRows+1)
	groups := m.logs.report.Groups
	for i := offset; i < minInt(len(groups), offset+listRows); i++ {
		g := groups[i]
		text := ansi.Truncate(fmt.Sprintf(" %4d×  %s  %s", g.Count, g.Last.Local().Format("Jan 2 15:04"), g.Title), width, "…")
		if i == m.overlayCursor {
			out = append(out, lipgloss.NewStyle().Foreground(colSky).Background(colBgCardHi).Bold(true).Width(width).Render(text))
		} else {
			out = append(out, textStyle.Render(text))
		}
	}

	message := m.logsMessage(width)
	heading := "Latest message"
	start := clampInt(m.logs.scroll, 0, maxInt(0, len(message)-room))
	end := minInt(len(message), start+room)
	if len(message) > room {
		heading += fmt.Sprintf("  lines %d-%d of %d, pgup/pgdn to scroll", start+1, end, len(message))
	}
	out = append(out, "", line(dimStyle, heading))
	for _, l := range message[start:end] {
		out = append(out, textStyle.Render(l))
	}
	return strings.Join(out, "\n")
}
