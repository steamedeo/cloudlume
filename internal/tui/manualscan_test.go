package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
	"github.com/steamedeo/cloudlume/internal/settings"
)

// startManual starts cloudlume with startup scans off and two accounts, of
// which only prod was scanned by an earlier run.
func startManual(t *testing.T) (Model, tea.Cmd) {
	t.Helper()
	s := settings.Default()
	s.ManualScan = true
	m := New(Options{
		Providers:    []provider.Provider{&fakeProvider{}},
		Settings:     s,
		SettingsRepo: &memRepo{saved: s},
		Cached: []model.Snapshot{{Provider: "fake", Account: "prod", ScannedAt: time.Now().Add(-time.Hour),
			Resources: []model.Resource{{Account: "prod", ID: "vpc-1", Name: "main-vpc", Type: "vpc", Category: model.AllCategories[0]}}}},
	})
	res, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	res, cmd := res.Update(accountsMsg{accounts: []model.Account{{Provider: "fake", Name: "dev"}, {Provider: "fake", Name: "prod"}}})
	return res.(Model), cmd
}

func TestManualScanStartsFromSavedData(t *testing.T) {
	m, cmd := startManual(t)
	if cmd != nil || m.refreshing() {
		t.Fatal("nothing may be scanned at startup")
	}
	view := plainView(m)
	if !strings.Contains(view, "main-vpc") || !strings.Contains(view, "cached ") {
		t.Fatalf("startup should show the saved scan and its date:\n%s", view)
	}
	if strings.Contains(view, "SYNCING") {
		t.Fatalf("no account is syncing:\n%s", view)
	}

	m, _ = press(t, m, "down") // dev has no saved scan
	if view := plainView(m); !strings.Contains(view, "not scanned yet · press r to scan") {
		t.Fatalf("an account without data should say how to get it:\n%s", view)
	}

	m, cmd = press(t, m, "k", "r") // from All Accounts
	if cmd == nil || !m.isFetching("dev") || !m.isFetching("prod") {
		t.Fatal("r should still scan every account")
	}
	if strings.Contains(plainView(m), "not scanned yet") {
		t.Fatal("the hint should go once a scan is running")
	}
}

func TestManualScanWaitsAfterSettingsChange(t *testing.T) {
	m, _ := startManual(t)

	next := m.settings
	next.Regions = []string{"eu-west-1"}
	res, cmd := m.Update(settingsSavedMsg{settings: next})
	m = res.(Model)
	if cmd != nil || m.refreshing() {
		t.Fatal("changing regions must not scan")
	}
	if got := m.providers[0].(*fakeProvider).regions; len(got) != 1 || got[0] != "eu-west-1" {
		t.Fatalf("the next refresh should use the new regions, got %v", got)
	}
	if !strings.Contains(m.settingsPage.notice, "press r") {
		t.Fatalf("notice = %q, want it to point to r", m.settingsPage.notice)
	}

	next.HiddenAccounts = []string{"dev"}
	res, _ = m.Update(settingsSavedMsg{settings: next})
	next.HiddenAccounts = nil
	res, cmd = res.Update(settingsSavedMsg{settings: next})
	m = res.(Model)
	if cmd != nil || m.refreshing() || !strings.Contains(m.settingsPage.notice, "press r") {
		t.Fatalf("showing an account must wait for r, notice = %q", m.settingsPage.notice)
	}
}

// A scan whose result no longer counts must not leave its account syncing.
func TestManualScanDropsOutdatedResult(t *testing.T) {
	m, _ := startManual(t)
	m, _ = press(t, m, "r")
	m.statuses["dev"].Health = model.HealthWarn
	gen := m.scanGen
	next := m.settings
	next.Regions = []string{"eu-west-1"}
	res, _ := m.Update(settingsSavedMsg{settings: next})
	res, _ = res.Update(resourcesMsg{account: model.Account{Provider: "fake", Name: "dev"}, fetchedAt: time.Now(), gen: gen})
	if got := res.(Model).statuses["dev"].Health; got != model.HealthUnknown {
		t.Fatalf("health = %v, want unknown", got)
	}
}

func TestStartupScanSettingIsSaved(t *testing.T) {
	m, _, repo := newSettingsTestModel(t)
	m.settingsPage.accounts = m.accounts
	m, _ = press(t, m, "down", "down", "enter")
	m.settingsPage.cursor = m.settingsPage.startupRow()
	m.height = 60
	if !strings.Contains(plainView(m), "[x] Scan at startup") {
		t.Fatalf("scanning at startup should be on by default:\n%s", plainView(m))
	}
	m, cmd := press(t, m, "space", "enter")
	if cmd == nil {
		t.Fatal("enter should save")
	}
	m.Update(cmd())
	if !repo.saved.ManualScan {
		t.Fatal("the choice was not saved")
	}
}
