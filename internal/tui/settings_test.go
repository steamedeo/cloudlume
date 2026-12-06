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

	// Cursor starts on us-east-1 (selected); select eu-west-1 too.
	m, _ = press(t, m, "down", "space")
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

	m, _ = press(t, m, "space") // deselect us-east-1, the only region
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

	m, _ = press(t, m, "down", "space", "esc")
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
