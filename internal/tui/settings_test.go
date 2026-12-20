package tui

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
	"github.com/steamedeo/cloudlume/internal/settings"
)

// fakeProvider is a region-scoped provider that records SetRegions calls.
type fakeProvider struct {
	regions []string
}

func (f *fakeProvider) Name() string { return "fake" }
func (f *fakeProvider) Accounts(context.Context) ([]model.Account, error) {
	return nil, nil
}
func (f *fakeProvider) FetchResources(context.Context, model.Account) ([]model.Resource, error) {
	return nil, nil
}
func (f *fakeProvider) AvailableRegions() []model.Region {
	return []model.Region{
		{Code: "us-east-1", Name: "US East (N. Virginia)"},
		{Code: "eu-west-1", Name: "Europe (Ireland)"},
		{Code: "ap-southeast-2", Name: "Asia Pacific (Sydney)"},
	}
}
func (f *fakeProvider) SetRegions(codes []string) { f.regions = codes }

// memRepo is an in-memory settings.Repository.
type memRepo struct {
	saved settings.Settings
	saves int
}

func (r *memRepo) Load(context.Context) (settings.Settings, error) { return r.saved, nil }
func (r *memRepo) Save(_ context.Context, s settings.Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	r.saved = s.Normalized()
	r.saves++
	return nil
}

func newSettingsTestModel(t *testing.T) (Model, *fakeProvider, *memRepo) {
	t.Helper()
	fp := &fakeProvider{}
	repo := &memRepo{saved: settings.Default()}
	m := New(Options{
		Providers:    []provider.Provider{fp},
		Settings:     settings.Default(),
		SettingsRepo: repo,
	})
	m.accounts = []model.Account{{Provider: "fake", Name: "default", Region: "us-east-1"}}
	m.discovered = m.accounts
	m.statuses["default"] = &model.AccountStatus{
		Account: m.accounts[0], Health: model.HealthOK, LastRefresh: time.Now(),
	}
	m.accountsDiscovered = true
	m.loadDone = true
	m.width, m.height, m.ready = 100, 30, true
	return m, fp, repo
}

func press(t *testing.T, m Model, keys ...string) (Model, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "space":
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		res, c := m.Update(msg)
		m, cmd = res.(Model), c
	}
	return m, cmd
}

func TestSettingsRowIsLastInSidebar(t *testing.T) {
	m, _, _ := newSettingsTestModel(t)

	// All Accounts -> default -> Settings, and no further.
	m, _ = press(t, m, "down", "down", "down")
	if !m.onSettings() {
		t.Fatalf("expected Settings selected after moving past the last account, sidebarIndex=%d", m.sidebarIndex)
	}
	if m.selectedAccountName() != "" {
		t.Fatalf("Settings row must not resolve to an account, got %q", m.selectedAccountName())
	}

	m, _ = press(t, m, "enter")
	if m.focus != focusTable {
		t.Fatal("enter on the Settings row should open the settings area")
	}
}

func TestSettingsSaveAppliesRegionsAndRescans(t *testing.T) {
	m, fp, repo := newSettingsTestModel(t)
	m, _ = press(t, m, "down", "down", "enter")

	// Past four other settings and us-east-1 (selected); select eu-west-1 too.
	m, _ = press(t, m, "down", "down", "down", "down", "down", "space")
	if !m.settingsPage.dirty(m.settings) {
		t.Fatal("toggling a region should leave unsaved changes")
	}
	if fp.regions != nil || repo.saves != 0 {
		t.Fatal("toggling must not persist or apply anything before saving")
	}

	m, cmd := press(t, m, "enter")
	if cmd == nil {
		t.Fatal("enter should start saving")
	}
	saved, ok := cmd().(settingsSavedMsg)
	if !ok {
		t.Fatal("save command should produce a settingsSavedMsg")
	}

	gen := m.scanGen
	res, rescan := m.Update(saved)
	m = res.(Model)

	want := []string{"eu-west-1", "us-east-1"}
	if !reflect.DeepEqual(repo.saved.Regions, want) {
		t.Fatalf("persisted regions = %v, want %v", repo.saved.Regions, want)
	}
	if !reflect.DeepEqual(fp.regions, want) {
		t.Fatalf("provider regions = %v, want %v", fp.regions, want)
	}
	if m.scanGen != gen+1 || rescan == nil {
		t.Fatal("a successful save should bump the scan generation and rescan")
	}
	if m.settingsPage.dirty(m.settings) {
		t.Fatal("after saving there should be no unsaved changes")
	}
}

func TestSettingsRejectsEmptySelection(t *testing.T) {
	m, _, repo := newSettingsTestModel(t)
	m, _ = press(t, m, "down", "down", "enter")

	m, _ = press(t, m, "down", "down", "down", "down", "space") // deselect us-east-1, the only region
	m, cmd := press(t, m, "enter")
	if cmd != nil || repo.saves != 0 {
		t.Fatal("saving with no regions selected must be refused")
	}
	if m.settingsPage.noticeKind != noticeErr {
		t.Fatalf("expected an error notice, got %q", m.settingsPage.notice)
	}
}

func TestSettingsEscDiscardsDraft(t *testing.T) {
	m, _, _ := newSettingsTestModel(t)
	m, _ = press(t, m, "down", "down", "enter")

	m, _ = press(t, m, "5", "down", "down", "space")
	if !m.settingsPage.dirty(m.settings) {
		t.Fatal("expected unsaved changes")
	}
	m, _ = press(t, m, "esc")
	if m.settingsPage.dirty(m.settings) {
		t.Fatal("esc should discard unsaved changes")
	}
}

func TestResultsFromBeforeASettingsChangeAreDropped(t *testing.T) {
	m, _, _ := newSettingsTestModel(t)
	m.scanGen = 1

	stale := resourcesMsg{
		account:   m.accounts[0],
		resources: []model.Resource{{Account: "default", Region: "eu-west-1", Category: model.CategoryEC2}},
		fetchedAt: time.Now(),
		gen:       0,
	}
	res, _ := m.Update(stale)
	if got := res.(Model).byAccount["default"]; len(got) != 0 {
		t.Fatalf("stale results should be ignored, got %d resources", len(got))
	}
}

func TestSettingsViewFitsTerminalWidth(t *testing.T) {
	m, _, _ := newSettingsTestModel(t)
	m, _ = press(t, m, "down", "down", "enter")

	for _, size := range []struct{ w, h int }{{100, 30}, {80, 24}, {160, 45}, {28, 10}} {
		res, _ := m.Update(tea.WindowSizeMsg{Width: size.w, Height: size.h})
		out := res.(Model).View()
		for i, line := range strings.Split(out, "\n") {
			if w := lipgloss.Width(line); w > size.w {
				t.Fatalf("size %dx%d: line %d is %d cols wide, wider than %d: %q",
					size.w, size.h, i, w, size.w, line)
			}
		}
	}
}

// accountsTestModel has two scanned accounts and its settings area open,
// with the cursor on the first account.
func accountsTestModel(t *testing.T) (Model, *memRepo) {
	t.Helper()
	repo := &memRepo{saved: settings.Default()}
	m := New(Options{Providers: []provider.Provider{&fakeProvider{}}, Settings: settings.Default(), SettingsRepo: repo})
	update := func(msg tea.Msg) {
		res, _ := m.Update(msg)
		m = res.(Model)
	}
	accounts := []model.Account{{Provider: "fake", Name: "dead"}, {Provider: "fake", Name: "prod"}}
	update(tea.WindowSizeMsg{Width: 100, Height: 30})
	update(accountsMsg{accounts: accounts})
	for _, a := range accounts {
		update(resourcesMsg{account: a, fetchedAt: time.Now(), resources: []model.Resource{
			{Provider: "fake", Account: a.Name, ARN: "arn:" + a.Name, Name: a.Name + "-fn", Category: model.CategoryNetwork},
		}})
	}
	m, _ = press(t, m, "down", "down", "down", "enter")
	return m, repo
}

// saveAndApply presses enter and applies the save, returning what it fetches.
func saveAndApply(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	m, cmd := press(t, m, "enter")
	if cmd == nil {
		t.Fatalf("nothing was saved: %q", m.settingsPage.notice)
	}
	res, fetch := m.Update(cmd())
	return res.(Model), fetch
}

func TestHidingAndShowingAnAccount(t *testing.T) {
	m, repo := accountsTestModel(t)
	gen := m.scanGen

	m, _ = press(t, m, "space")
	m, fetch := saveAndApply(t, m)
	if !reflect.DeepEqual(repo.saved.HiddenAccounts, []string{"dead"}) {
		t.Fatalf("saved hidden accounts = %v", repo.saved.HiddenAccounts)
	}
	if fetch != nil || m.scanGen != gen {
		t.Fatal("hiding an account should not rescan the others")
	}
	if !m.onSettings() {
		t.Fatal("the settings area should stay open though the sidebar got shorter")
	}
	if got := m.sortedAccountNames(); !reflect.DeepEqual(got, []string{"prod"}) || len(m.all) != 1 {
		t.Fatalf("shown accounts = %v with %d resources", got, len(m.all))
	}

	// A fetch that was already running must not bring it back.
	res, _ := m.Update(resourcesMsg{account: model.Account{Provider: "fake", Name: "dead"}, fetchedAt: time.Now(), gen: m.scanGen})
	m = res.(Model)
	if m.statuses["dead"] != nil {
		t.Fatal("a late result brought the hidden account back")
	}

	m, _ = press(t, m, "space")
	m, fetch = saveAndApply(t, m)
	if len(repo.saved.HiddenAccounts) != 0 || len(m.accounts) != 2 {
		t.Fatalf("the account should be shown again, hidden = %v", repo.saved.HiddenAccounts)
	}
	if fetch == nil || !m.isFetching("dead") || m.isFetching("prod") {
		t.Fatal("only the account turned on should be scanned")
	}
}

func TestHiddenAccountsAreNotScannedAtStartup(t *testing.T) {
	m := New(Options{Providers: []provider.Provider{&fakeProvider{}},
		Settings: settings.Settings{Regions: []string{"us-east-1"}, HiddenAccounts: []string{"dead", "removed-profile"}}})
	res, _ := m.Update(accountsMsg{accounts: []model.Account{{Provider: "fake", Name: "dead"}, {Provider: "fake", Name: "prod"}}})
	m = res.(Model)
	if m.isFetching("dead") || !m.isFetching("prod") {
		t.Fatalf("in flight = %v, want only prod", m.inFlight)
	}
	if m.settingsPage.dirty(m.settings) {
		t.Fatal("a hidden profile that no longer exists is not an unsaved change")
	}
}

func TestCannotHideEveryAccount(t *testing.T) {
	m, repo := accountsTestModel(t)
	m, _ = press(t, m, "space", "down", "space")
	m, cmd := press(t, m, "enter")
	if cmd != nil || repo.saves != 0 || m.settingsPage.noticeKind != noticeErr {
		t.Fatal("hiding every account should be refused")
	}
}

func TestSettingsShowsCursorRowInShortTerminal(t *testing.T) {
	m, _ := accountsTestModel(t)
	res, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	m = res.(Model)
	if !strings.Contains(plainView(m), "[x] dead") {
		t.Fatalf("the first account should be visible:\n%s", plainView(m))
	}
	m, _ = press(t, m, "down", "down", "down", "down", "down", "down", "down", "down") // the last region
	if !strings.Contains(plainView(m), "ap-southeast-2") {
		t.Fatalf("the list should scroll to the cursor:\n%s", plainView(m))
	}
}
