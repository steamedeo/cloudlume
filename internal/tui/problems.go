package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

const (
	// diagnosisTTL is how long an account's live checks are reused.
	// Reopening the view within it costs nothing; r checks again.
	diagnosisTTL = 10 * time.Minute
	// metricsPerCheck caps what one check can cost, across accounts.
	metricsPerCheck  = 5000
	diagnosisTimeout = time.Minute
)

// diagnosis is the state of one account's live checks.
type diagnosis struct {
	running bool
	window  time.Duration // what the result covers, or will
	gen     int           // which check is running; older results are dropped
	at      time.Time     // when the result arrived; zero if never
	result  provider.Diagnosis
}

func (d diagnosis) fresh(now time.Time, window time.Duration) bool {
	// A check that failed is tried again next time, not remembered.
	return !d.at.IsZero() && d.window == window && len(d.result.Failures) == 0 && now.Sub(d.at) < diagnosisTTL
}

type diagnosisMsg struct {
	account string
	gen     int
	result  provider.Diagnosis
}

func diagnoseCmd(d provider.Diagnoser, account model.Account, resources []model.Resource, window time.Duration, budget *provider.Budget, gen int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), diagnosisTimeout)
		defer cancel()
		return diagnosisMsg{account: account.Name, gen: gen, result: d.Diagnose(ctx, account, resources, window, budget)}
	}
}

// problemAccounts are the accounts the problems view covers: the selected
// one, or all of them.
func (m Model) problemAccounts() []model.Account {
	selected := m.selectedAccountName()
	var out []model.Account
	for _, a := range m.accounts {
		if selected == "" || a.Name == selected {
			out = append(out, a)
		}
	}
	return out
}

// openProblems shows the problems view and starts the live checks whose
// last result is missing or old. This and r inside the view are the only
// things that ever start them.
func (m *Model) openProblems() tea.Cmd {
	m.openOverlay(overlayProblems)
	return m.startDiagnosis(false)
}

func (m *Model) startDiagnosis(force bool) tea.Cmd {
	defer m.refreshProblems()
	if len(m.diagnosisDue(force)) == 0 {
		return nil
	}
	return m.guard(true, func(m *Model, overLimit bool) tea.Cmd { return m.diagnose(force, overLimit) })
}

// diagnosisDue lists the accounts to check: unless forced, those without a
// recent result for the current window.
func (m Model) diagnosisDue(force bool) []model.Account {
	var accounts []model.Account
	for _, a := range m.problemAccounts() {
		d := m.diagnoses[a.Name]
		if provider.DiagnoserFor(m.providers, a.Provider) == nil || (d.running && d.window == m.window) ||
			len(m.byAccount[a.Name]) == 0 || (!force && d.fresh(time.Now(), m.window)) {
			continue
		}
		accounts = append(accounts, a)
	}
	return accounts
}

// nextDiagnosisWindow switches the problems view to the next time span.
func (m *Model) nextDiagnosisWindow() tea.Cmd {
	return m.guard(true, func(m *Model, overLimit bool) tea.Cmd {
		m.window = nextWindow(m.window)
		return m.diagnose(false, overLimit)
	})
}

// diagnose starts the checks that are due, reading no more metrics than the
// daily limit has left unless the user chose to go over it.
func (m *Model) diagnose(force, overLimit bool) tea.Cmd {
	defer m.refreshProblems()
	metrics := metricsPerCheck
	if limit := m.settings.DailyMetrics; limit > 0 && !overLimit {
		metrics = clampInt(limit-m.usage.Today().Metrics, 0, metricsPerCheck)
	}
	budget := provider.NewBudget(metrics)
	var cmds []tea.Cmd
	for _, a := range m.diagnosisDue(force) {
		d := m.diagnoses[a.Name]
		if d.window != m.window {
			d = diagnosis{window: m.window} // the old result covers another time span
		}
		diagnoser := provider.DiagnoserFor(m.providers, a.Provider)
		m.diagnosisGen++
		d.running, d.gen = true, m.diagnosisGen
		m.diagnoses[a.Name] = d
		cmds = append(cmds, m.metered(diagnoseCmd(diagnoser, a, m.byAccount[a.Name], m.window, budget, d.gen)))
	}
	return tea.Batch(cmds...)
}

func (m *Model) applyDiagnosis(msg diagnosisMsg) {
	d := m.diagnoses[msg.account]
	if !d.running || d.gen != msg.gen {
		return // the regions changed since it started
	}
	m.diagnoses[msg.account] = diagnosis{at: time.Now(), window: d.window, result: msg.result}
	m.refreshProblems()
}

// accountProblems are one account's problems from its last scan and its
// last live check.
func (m Model) accountProblems(account string) []model.Problem {
	return append(append([]model.Problem(nil), m.known[account]...), m.diagnoses[account].result.Problems...)
}

// refreshProblems rebuilds the open problems view after new results. The
// cursor stays on its row if the user moved it, and otherwise on the first
// problem, so that worse ones arriving late are not missed.
func (m *Model) refreshProblems() {
	if m.openView() == overlayProblems {
		m.replaceItems(m.problemItems())
	}
}

// replaceItems swaps the rows of an open list for newer ones, keeping the
// cursor on its row if the user moved it and on the first one otherwise.
func (m *Model) replaceItems(items []listItem) {
	moved := m.overlayCursor != firstRow(m.overlayItems)
	var current listItem
	if m.overlayCursor < len(m.overlayItems) {
		current = m.overlayItems[m.overlayCursor]
	}
	m.overlayItems = items
	m.overlayCursor = firstRow(m.overlayItems)
	if !moved {
		return
	}
	for i, it := range m.overlayItems {
		if !it.header && it.text == current.text {
			m.overlayCursor = i
			return
		}
	}
}

// firstRow is the index of the first item that is not a heading.
func firstRow(items []listItem) int {
	for i, it := range items {
		if !it.header {
			return i
		}
	}
	return 0
}

func (m Model) problemItems() []listItem {
	var all []model.Problem
	var notes []listItem
	for _, a := range m.problemAccounts() {
		all = append(all, m.accountProblems(a.Name)...)
		if st := m.statuses[a.Name]; st != nil && st.Health == model.HealthDown {
			notes = append(notes, listItem{color: colRed, text: fmt.Sprintf("  %s: account could not be scanned: %s",
				a.Name, strings.TrimPrefix(st.Error, a.Name+": "))})
		} else if n := m.issueCount(a.Name); n > 0 {
			notes = append(notes, listItem{color: colAmber, text: fmt.Sprintf(
				"  %s: the scan reported %d %s (press e)", a.Name, n, plural(n, "issue", "issues"))})
		}
		d := m.diagnoses[a.Name]
		for _, f := range d.result.Failures {
			notes = append(notes, listItem{color: colAmber, text: "  " + a.Name + ": " + f})
		}
		for _, n := range d.result.Notes {
			notes = append(notes, listItem{color: colDim, text: "  " + a.Name + ": " + n})
		}
	}
	model.SortProblems(all)

	var items []listItem
	for _, group := range []struct {
		title, mark string
		severity    model.Severity
	}{
		{"Broken", "✗", model.SeverityCritical},
		{"Worth a look", "!", model.SeverityWarn},
	} {
		var rows []listItem
		for _, p := range all {
			if p.Severity != group.severity {
				continue
			}
			color := colAmber
			if p.Severity == model.SeverityCritical {
				color = colRed
			}
			rows = append(rows, listItem{
				text: fmt.Sprintf("  %s %-32s %s  (%s · %s · %s)", group.mark, truncate(p.Subject, 32),
					p.Text, p.Type, p.Account, p.Region),
				color: color, key: p.Key,
			})
		}
		if len(rows) > 0 {
			items = append(items, listItem{text: fmt.Sprintf("%s (%d)", group.title, len(rows)), header: true})
			items = append(items, rows...)
		}
	}
	if len(notes) > 0 {
		items = append(items, listItem{text: "Not checked", header: true})
		items = append(items, notes...)
	}
	return items
}

// problemsStatus says what the list is based on: how many problems, which
// accounts, and how recent the live checks are.
func (m Model) problemsStatus() string {
	scope := "all accounts"
	if a := m.selectedAccountName(); a != "" {
		scope = a
	}
	problems, metrics := 0, 0
	running := false
	var oldest time.Time
	for _, a := range m.problemAccounts() {
		problems += len(m.accountProblems(a.Name))
		d := m.diagnoses[a.Name]
		running = running || d.running
		metrics += d.result.Metrics
		if !d.at.IsZero() && (oldest.IsZero() || d.at.Before(oldest)) {
			oldest = d.at
		}
	}
	parts := []string{fmt.Sprintf("%d", problems), scope, model.LastSpan(m.window)}
	switch {
	case running:
		parts = append(parts, "checking alarms and metrics…")
	case !oldest.IsZero():
		parts = append(parts, "checked "+oldest.Local().Format("15:04"),
			fmt.Sprintf("%d %s read", metrics, plural(metrics, "metric", "metrics")))
	}
	return "  " + strings.Join(parts, " · ")
}

// problemsEmpty is shown when there is nothing to list.
func (m Model) problemsEmpty() string {
	for _, a := range m.problemAccounts() {
		if m.diagnoses[a.Name].running {
			return "nothing in the last scan, still checking alarms and metrics…"
		}
	}
	return "no problems found"
}

// problemsPill is the header badge: how many things are broken or, if
// nothing is, worth a look, across every account. It counts what is already
// known and never starts a check.
func (m Model) problemsPill() string {
	broken, minor := 0, 0
	for _, a := range m.accounts {
		for _, p := range m.accountProblems(a.Name) {
			if p.Severity == model.SeverityCritical {
				broken++
			} else {
				minor++
			}
		}
	}
	switch {
	case broken > 0:
		return pill(fmt.Sprintf("✗ %d %s", broken, plural(broken, "PROBLEM", "PROBLEMS")), colRed, true)
	case minor > 0:
		return pill(fmt.Sprintf("! %d TO CHECK", minor), colAmber, true)
	}
	return ""
}
