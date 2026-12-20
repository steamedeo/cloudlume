package tui

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
	"github.com/steamedeo/cloudlume/internal/settings"
)

// loginProvider has accounts named "<login>-<account>"; "keys" has none.
type loginProvider struct {
	fakeProvider
	err error
}

func (p *loginProvider) LoginGroup(a model.Account) string {
	group, _, _ := strings.Cut(a.Name, "-")
	if group == "keys" {
		return ""
	}
	return group
}

func (p *loginProvider) LoginCommand(model.Account) (*exec.Cmd, error) {
	return exec.Command("never-run"), p.err
}

// loginModel has one account per name, all scanned with an expired login
// except keys.
func loginModel(t *testing.T, p *loginProvider, names ...string) Model {
	t.Helper()
	var accounts []model.Account
	for _, n := range names {
		accounts = append(accounts, model.Account{Provider: "fake", Name: n})
	}
	s := settings.Default()
	s.ManualScan = true // logging in scans nevertheless
	var m tea.Model = New(Options{Providers: []provider.Provider{p}, Settings: s})
	m, _ = m.Update(tea.WindowSizeMsg{Width: 170, Height: 30})
	m, _ = m.Update(accountsMsg{accounts: accounts})
	for _, a := range accounts {
		msg := resourcesMsg{account: a, fetchedAt: time.Now()}
		if a.Name != "keys" {
			msg.err = fmt.Errorf("%s: %w", a.Name, provider.ErrLoginExpired)
		}
		m, _ = m.Update(msg)
	}
	return m.(Model)
}

func TestLoginRescansAccountsSharingIt(t *testing.T) {
	m := loginModel(t, &loginProvider{}, "corp-dev", "corp-prod", "keys")
	view := plainView(m)
	for _, want := range []string{"2 LOGIN EXPIRED", "login expired for corp-dev, corp-prod — press s to sign in", "s sign in"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view should contain %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "could not be read") || strings.Contains(view, "ERROR") {
		t.Fatalf("an expired login is not a failed service:\n%s", view)
	}

	m, cmd := press(t, m, "down", "s") // corp-dev
	if cmd == nil {
		t.Fatal("s should start the login")
	}
	res, cmd := m.Update(loginMsg{group: "corp"})
	m = res.(Model)
	if cmd == nil || !m.isFetching("corp-dev") || !m.isFetching("corp-prod") || m.isFetching("keys") {
		t.Fatalf("want only the accounts of this login scanned, in flight: %v", m.inFlight)
	}
	for _, a := range m.accounts {
		res, _ = m.Update(resourcesMsg{account: a, fetchedAt: time.Now()})
		m = res.(Model)
	}
	if view := plainView(m); strings.Contains(view, "login expired") || strings.Contains(view, "LOGIN EXPIRED") {
		t.Fatalf("the warning should go after a good scan:\n%s", view)
	}
	if _, cmd := press(t, m, "s"); cmd != nil {
		t.Fatal("s must do nothing while the login is valid")
	}
}

func TestDifferentLoginsNeedASelection(t *testing.T) {
	m := loginModel(t, &loginProvider{}, "acme-dev", "corp-dev")
	if view := plainView(m); !strings.Contains(view, "select one and press s") {
		t.Fatalf("want a hint to select an account:\n%s", view)
	}
	if _, cmd := press(t, m, "s"); cmd != nil {
		t.Fatal("it is unclear which login is meant")
	}
	if _, cmd := press(t, m, "down", "s"); cmd == nil {
		t.Fatal("s should start the selected account's login")
	}
}

func TestFailedLoginIsShown(t *testing.T) {
	p := &loginProvider{err: errors.New("no AWS CLI")}
	m := loginModel(t, p, "corp-dev")
	m, cmd := press(t, m, "s")
	if cmd != nil || !strings.Contains(plainView(m), "login failed: no AWS CLI") {
		t.Fatalf("want the reason shown:\n%s", plainView(m))
	}
	p.err = nil
	m, _ = press(t, m, "s")
	res, cmd := m.Update(loginMsg{group: "corp", err: errors.New("denied")})
	m = res.(Model)
	if cmd != nil || m.refreshing() || !strings.Contains(plainView(m), "login failed: denied") {
		t.Fatalf("a failed login must not scan, and say why:\n%s", plainView(m))
	}
}

func TestRefreshScansOnlyTheSelectedAccount(t *testing.T) {
	m, _ := startManual(t) // dev and prod, prod with a saved scan
	all, _ := press(t, m, "r")
	if !all.isFetching("dev") || !all.isFetching("prod") {
		t.Fatal("r on All Accounts should scan every account")
	}

	m, _ = startManual(t)
	m, _ = press(t, m, "down", "r")
	if !m.isFetching("dev") || m.isFetching("prod") {
		t.Fatalf("r should scan only dev, in flight: %v", m.inFlight)
	}
	res, _ := m.Update(resourcesMsg{account: m.accounts[0], fetchedAt: time.Now()})
	m = res.(Model)
	if got := m.syncedLabel(); !strings.HasPrefix(got, "synced ") || strings.Contains(got, "cached") {
		t.Errorf("dev: %q", got)
	}
	m, _ = press(t, m, "k")
	if got := m.syncedLabel(); !strings.HasSuffix(got, "· 1 of 2 cached") {
		t.Errorf("all accounts: %q", got)
	}
	m, _ = press(t, m, "down", "down")
	if got := m.syncedLabel(); !strings.HasPrefix(got, "cached ") {
		t.Errorf("prod: %q", got)
	}

	// A failed scan leaves the saved data, and its date, in place.
	before := m.syncedLabel()
	res, _ = m.Update(resourcesMsg{account: m.accounts[1], err: errors.New("offline"), fetchedAt: time.Now()})
	if got := res.(Model).syncedLabel(); got != before {
		t.Errorf("after a failed scan: %q, want %q", got, before)
	}
}
