package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steamedeo/cloudlume/internal/model"
)

// spinnerFrames animate in-flight fetches. Braille cells are one column
// wide in every terminal, so swapping them never shifts the layout.
var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const spinnerInterval = 100 * time.Millisecond

// spinnerTickMsg advances the refresh spinner by one frame.
type spinnerTickMsg struct{}

func spinnerTick() tea.Cmd {
	return tea.Tick(spinnerInterval, func(time.Time) tea.Msg { return spinnerTickMsg{} })
}

// refreshing reports whether any account has a fetch in flight.
func (m Model) refreshing() bool {
	return len(m.inFlight) > 0
}

// isFetching reports whether one account has a fetch in flight.
func (m Model) isFetching(account string) bool {
	_, ok := m.inFlight[account]
	return ok
}

// spinnerFrame is the current spinner glyph.
func (m Model) spinnerFrame() string {
	return spinnerFrames[m.spinnerIndex%len(spinnerFrames)]
}

// scan fetches accounts, asking first if the daily limit is used up.
func (m *Model) scan(accounts []model.Account) tea.Cmd {
	if len(accounts) == 0 {
		return nil
	}
	cmd := m.guard(false, func(m *Model, _ bool) tea.Cmd { return m.startFetch(accounts) })
	if m.blocked != nil {
		m.markNotScanned()
	}
	return cmd
}

// autoScan scans accounts because something changed, not because the user
// asked to. It does nothing when scanning is left to the refresh key.
func (m *Model) autoScan(accounts []model.Account) tea.Cmd {
	if m.settings.ManualScan {
		m.markNotScanned()
		return nil
	}
	return m.scan(accounts)
}

// startFetch starts a fetch for every one of accounts that doesn't already
// have one in flight under the current scan generation. Skipping those
// keeps `r` mashing from stacking duplicate API calls. Fetches from an
// older generation (a settings change) don't count: their results will be
// dropped, so those accounts are fetched again.
func (m *Model) startFetch(accounts []model.Account) tea.Cmd {
	var cmds []tea.Cmd
	for _, a := range accounts {
		if gen, ok := m.inFlight[a.Name]; ok && gen == m.scanGen {
			continue
		}
		m.inFlight[a.Name] = m.scanGen
		cmds = append(cmds, m.metered(fetchAccountCmd(m.providers, m.snapshots, a, m.scanGen)))
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(append(cmds, m.ensureSpinner())...)
}

// finishFetch records that a fetch from generation gen returned. Only the
// fetch the account is currently waiting on clears it.
func (m *Model) finishFetch(account string, gen int) {
	if m.inFlight[account] == gen {
		delete(m.inFlight, account)
	}
}

// ensureSpinner starts the spinner loop unless it is already running, so
// overlapping refreshes never run two loops at double speed.
func (m *Model) ensureSpinner() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return spinnerTick()
}

// advanceSpinner handles a spinner tick: next frame while anything is in
// flight, otherwise the loop stops until the next refresh starts it.
func (m Model) advanceSpinner() (Model, tea.Cmd) {
	if !m.refreshing() {
		m.spinning = false
		return m, nil
	}
	m.spinnerIndex++
	return m, spinnerTick()
}

// lastSynced is the most recent time any account's fetch completed.
func (m Model) lastSynced() time.Time {
	var latest time.Time
	for _, st := range m.statuses {
		if st.LastRefresh.After(latest) {
			latest = st.LastRefresh
		}
	}
	return latest
}

// neverScanned reports whether nothing is known about the selected account
// (or any account), and no scan is running that would change that.
func (m Model) neverScanned() bool {
	selected := m.selectedAccountName()
	for name, st := range m.statuses {
		if (selected == "" || name == selected) && (!st.LastRefresh.IsZero() || m.isFetching(name)) {
			return false
		}
	}
	return len(m.accounts) > 0
}
