package tui

import (
	"fmt"
	"io"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

// loginMsg reports that the login program for a group of accounts ended.
type loginMsg struct {
	group string
	err   error
}

// expiredLogins are the accounts in view that need a new login, leaving out
// those being scanned again.
func (m Model) expiredLogins() []model.Account {
	selected := m.selectedAccountName()
	var out []model.Account
	for _, name := range m.sortedAccountNames() {
		if m.needsLogin[name] && !m.isFetching(name) && (selected == "" || name == selected) {
			out = append(out, m.statuses[name].Account)
		}
	}
	return out
}

func (m Model) loginGroup(a model.Account) string {
	if l := provider.LoginerFor(m.providers, a); l != nil {
		return l.LoginGroup(a)
	}
	return ""
}

// oneLogin reports whether a single login covers all of accounts.
func (m Model) oneLogin(accounts []model.Account) bool {
	for _, a := range accounts {
		if m.loginGroup(a) != m.loginGroup(accounts[0]) {
			return false
		}
	}
	return len(accounts) > 0
}

// startLogin hands the terminal to the login program for the expired
// accounts in view. When they need different logins, the user has to
// select an account first: the warning line says so.
func (m *Model) startLogin() tea.Cmd {
	accounts := m.expiredLogins()
	if !m.oneLogin(accounts) {
		return nil
	}
	m.loginErr = ""
	l := provider.LoginerFor(m.providers, accounts[0])
	if l == nil {
		return nil
	}
	cmd, err := l.LoginCommand(accounts[0])
	if err != nil {
		m.loginErr = err.Error()
		return nil
	}
	// What the program says disappears with its screen, so keep the reason
	// of a failure.
	var stderr strings.Builder
	cmd.Stderr = io.MultiWriter(os.Stderr, &stderr)
	group := l.LoginGroup(accounts[0])
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			if lines := strings.Fields(stderr.String()); len(lines) > 0 {
				err = fmt.Errorf("%s", strings.Join(lines, " "))
			}
		}
		return loginMsg{group: group, err: err}
	})
}

// applyLogin scans every account the new login gives access to. The user
// asked for it, so it also happens with manual scanning.
func (m *Model) applyLogin(msg loginMsg) tea.Cmd {
	if msg.err != nil {
		m.loginErr = msg.err.Error()
		return nil
	}
	var accounts []model.Account
	for _, a := range m.accounts {
		if m.needsLogin[a.Name] && m.loginGroup(a) == msg.group {
			accounts = append(accounts, a)
		}
	}
	return m.scan(accounts)
}

// loginWarning says which accounts in view need a login and how to do it,
// or is "".
func (m Model) loginWarning() string {
	accounts := m.expiredLogins()
	switch {
	case len(accounts) == 0:
		return ""
	case m.loginErr != "":
		return "login failed: " + m.loginErr + " — press s to try again"
	case m.selectedAccountName() != "":
		return "login expired — press s to sign in"
	}
	names := make([]string, len(accounts))
	for i, a := range accounts {
		names[i] = a.Name
	}
	if !m.oneLogin(accounts) {
		return fmt.Sprintf("login expired for %s — select one and press s", strings.Join(names, ", "))
	}
	return fmt.Sprintf("login expired for %s — press s to sign in", strings.Join(names, ", "))
}
