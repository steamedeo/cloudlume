package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

const (
	// searchWorkers stays under the few log searches per second that AWS
	// allows an account in one region.
	searchWorkers = 3
	// searchMax bounds one search over many functions.
	searchMax = 500
)

// logSearch is the state of the search through every function's logs. Like
// a single function's logs it is dropped when the view closes.
type logSearch struct {
	active  bool
	gen     int
	window  time.Duration
	targets []model.Resource
	skipped int // functions over searchMax

	next, running, done int // targets started, in progress and finished

	overLimit bool   // the user chose to go over the daily limit
	stopped   string // the daily limit that paused the search

	hits     []logHit
	failures map[string]int // "account: reason" → functions
	cursor   int            // to return to from one function's logs
}

// logHit is a function that logged errors, or whose logs were not read
// completely.
type logHit struct {
	resource model.Resource
	report   model.LogReport
}

type logSearchMsg struct {
	gen    int
	hit    logHit
	failed error
}

// startLogSearch searches every function in the selected account, or all
// accounts. It is only ever started by the user.
func (m *Model) startLogSearch(overLimit bool) tea.Cmd {
	m.openOverlay(overlayLogSearch)
	m.logsGen++
	s := logSearch{active: true, gen: m.logsGen, window: m.window, failures: map[string]int{}}
	for _, a := range m.problemAccounts() {
		for _, r := range m.byAccount[a.Name] {
			if provider.LogReaderFor(m.providers, r) == nil {
				continue
			}
			if len(s.targets) == searchMax {
				s.skipped++
				continue
			}
			s.targets = append(s.targets, r)
		}
	}
	m.search = s
	return m.continueLogSearch(overLimit)
}

// continueLogSearch starts as many reads as may run at once. Each result
// calls it again, so closing the view or reaching the daily limit stops the
// search after the reads in progress.
func (m *Model) continueLogSearch(overLimit bool) tea.Cmd {
	s := &m.search
	s.overLimit = s.overLimit || overLimit
	s.stopped = ""
	var cmds []tea.Cmd
	for s.running < searchWorkers && s.next < len(s.targets) {
		if !s.overLimit {
			if s.stopped = m.limitReached(false); s.stopped != "" {
				break
			}
		}
		r, gen := s.targets[s.next], s.gen
		s.next++
		s.running++
		cmds = append(cmds, m.metered(readLogsCmd(m.providers, r, s.window, func(report model.LogReport, err error) tea.Msg {
			return logSearchMsg{gen: gen, hit: logHit{r, report}, failed: err}
		})))
	}
	m.refreshLogSearch()
	return tea.Batch(cmds...)
}

func (m *Model) applyLogSearch(msg logSearchMsg) tea.Cmd {
	s := &m.search
	if !s.active || msg.gen != s.gen {
		return nil // closed or started over
	}
	s.running--
	s.done++
	switch {
	case errors.Is(msg.failed, provider.ErrNoLogs):
		// It has nothing to read, so it has no errors either.
	case msg.failed != nil:
		s.failures[msg.hit.resource.Account+": "+msg.failed.Error()]++
	case msg.hit.report.Errors > 0 || msg.hit.report.Partial:
		s.hits = append(s.hits, msg.hit)
		slices.SortStableFunc(s.hits, func(a, b logHit) int {
			if d := b.report.Errors - a.report.Errors; d != 0 {
				return d
			}
			return strings.Compare(a.resource.Name, b.resource.Name)
		})
	}
	return m.continueLogSearch(false)
}

// refreshLogSearch rebuilds the rows after new results.
func (m *Model) refreshLogSearch() {
	if m.openView() == overlayLogSearch {
		m.replaceItems(m.logSearchItems())
	}
}

func (m Model) logSearchItems() []listItem {
	s := m.search
	var found, notes []listItem
	for _, h := range s.hits {
		r, rep := h.resource, h.report
		where := fmt.Sprintf("(%s · %s)", r.Account, r.Region)
		if rep.Errors == 0 {
			notes = append(notes, listItem{color: colAmber, key: r.Key(),
				text: fmt.Sprintf("  %s: no errors, but %s  %s", r.Name, readBack(rep), where)})
			continue
		}
		g := rep.Groups[0]
		text := fmt.Sprintf(" %4d×  %s  %-32s %s", rep.Errors, g.Last.Local().Format("Jan 2 15:04"), truncate(r.Name, 32), g.Title)
		if n := len(rep.Groups) - 1; n > 0 {
			text += fmt.Sprintf("  +%d other %s", n, plural(n, "error", "errors"))
		}
		if rep.Partial {
			text += "  (" + readBack(rep) + ")"
		}
		found = append(found, listItem{text: text + "  " + where, color: colText, key: r.Key()})
	}

	reasons := make([]string, 0, len(s.failures))
	for f := range s.failures {
		reasons = append(reasons, f)
	}
	slices.Sort(reasons)
	for _, f := range reasons {
		n := s.failures[f]
		notes = append(notes, listItem{color: colAmber, text: fmt.Sprintf("  %s (%d %s)", f, n, plural(n, "function", "functions"))})
	}
	if s.skipped > 0 {
		notes = append(notes, listItem{color: colAmber, text: fmt.Sprintf(
			"  %s more functions were left out: select one account to search fewer", thousands(s.skipped))})
	}

	var items []listItem
	if len(found) > 0 {
		items = append(items, listItem{text: fmt.Sprintf("Functions that logged errors (%d)", len(found)), header: true})
		items = append(items, found...)
	}
	if len(notes) > 0 {
		items = append(items, listItem{text: "Not fully read", header: true})
		items = append(items, notes...)
	}
	return items
}

// logSearchStatus says what is being searched and how far it is.
func (m Model) logSearchStatus() string {
	s := m.search
	scope := "all accounts"
	if a := m.selectedAccountName(); a != "" {
		scope = a
	}
	progress := fmt.Sprintf("%d of %d functions", s.done, len(s.targets))
	switch {
	case s.stopped != "":
		progress += " · stopped: " + s.stopped + " (c to continue)"
	case s.running > 0:
		progress += "…"
	}
	return "  " + strings.Join([]string{scope, model.LastSpan(s.window), progress}, " · ")
}

func (m Model) logSearchEmpty() string {
	s := m.search
	switch {
	case len(s.targets) == 0:
		return "no Lambda functions to search"
	case s.stopped != "":
		return "nothing found before the search stopped"
	case s.done < len(s.targets):
		return "no errors so far, still searching…"
	}
	return "no errors logged in the " + model.LastSpan(s.window)
}

func (m Model) handleLogSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	last := maxInt(0, len(m.overlayItems)-1)
	switch msg.String() {
	case "up", "k":
		m.overlayCursor = maxInt(0, m.overlayCursor-1)
	case "down", "j":
		m.overlayCursor = minInt(m.overlayCursor+1, last)
	case "pgup", "ctrl+u":
		m.overlayCursor = maxInt(0, m.overlayCursor-10)
	case "pgdown", "ctrl+d":
		m.overlayCursor = minInt(m.overlayCursor+10, last)
	case "enter":
		if m.overlayCursor < len(m.overlayItems) {
			m.openHit(m.overlayItems[m.overlayCursor].key)
		}
	case "c":
		if m.search.stopped != "" {
			cmd := m.guard(false, func(m *Model, over bool) tea.Cmd { return m.continueLogSearch(over) })
			return m, cmd
		}
	case "r", "t":
		next := msg.String() == "t"
		cmd := m.guard(false, func(m *Model, over bool) tea.Cmd {
			if next {
				m.window = nextWindow(m.window)
			}
			return m.startLogSearch(over)
		})
		return m, cmd
	case "esc", "q", "o":
		m.closeOverlay()
		m.openOverlay(overlayProblems)
		m.refreshProblems()
	}
	return m, nil
}

// openHit shows the logs the search already read for one function.
func (m *Model) openHit(key string) {
	for _, h := range m.search.hits {
		if key != "" && h.resource.Key() == key {
			m.search.cursor = m.overlayCursor
			m.logsGen++ // drops a read still running for another function
			m.overlay, m.overlayItems, m.overlayCursor = overlayLogs, nil, 0
			m.logs = logsView{resource: h.resource, report: h.report, window: m.search.window}
			return
		}
	}
}

// closeLogs goes back to the search the logs were opened from, or to the
// function's page.
func (m *Model) closeLogs() {
	if !m.search.active {
		m.closeOverlay()
		return
	}
	m.logs = logsView{}
	m.overlay = overlayLogSearch
	m.overlayItems = m.logSearchItems()
	m.overlayCursor = clampInt(m.search.cursor, 0, maxInt(0, len(m.overlayItems)-1))
}
