package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
	"github.com/steamedeo/cloudlume/internal/settings"
)

func limited(m Model, calls, metrics, usedCalls, usedMetrics int) Model {
	m.settings.DailyCalls, m.settings.DailyMetrics = calls, metrics
	m.settingsPage.reset(m.settings)
	m.usage.RecordCalls("aws", "prod", "Lambda", usedCalls, usedMetrics)
	return m
}

func TestFooterCountsCalls(t *testing.T) {
	m := limited(loadedModel(t, 200, 30), 10_000, 100, 1234, 5)
	if view := plainView(m); !strings.Contains(view, "API 1,234 today   cloudlume v") {
		t.Fatalf("missing the counter:\n%s", view)
	}
	m.usage.RecordCalls("aws", "prod", "Lambda", 7000, 90)
	if view := plainView(m); !strings.Contains(view, "API 8,234/10,000 · metrics 95/100 today") {
		t.Fatalf("should show the limits when they are close:\n%s", view)
	}
	for _, w := range []int{28, 40, 60, 80, 120, 150, 170} {
		res, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		footer := res.(Model).renderFooter()
		if lipgloss.Width(footer) != w || strings.Contains(footer, "\n") {
			t.Errorf("footer is %d wide in a %d wide terminal", lipgloss.Width(footer), w)
		}
		if w >= 100 && !strings.Contains(footer, "8,234") {
			t.Errorf("the counter should stay visible at width %d", w)
		}
	}
}

func TestRefreshAsksAtLimit(t *testing.T) {
	m := limited(loadedModel(t, 140, 30), 100, 0, 99, 0)
	m, cmd := press(t, m, "r")
	if cmd == nil || m.blocked != nil {
		t.Fatal("below the limit nothing should be asked")
	}
	m.inFlight = map[string]int{}
	m.usage.RecordCalls("aws", "prod", "Lambda", 1, 0)

	m, cmd = press(t, m, "r")
	if cmd != nil || m.refreshing() {
		t.Fatal("at the limit no scan may start")
	}
	if view := plainView(m); !strings.Contains(view, "Daily limit reached") || !strings.Contains(view, "100 of 100 API calls") {
		t.Fatalf("missing the prompt:\n%s", view)
	}
	m, cmd = press(t, m, "esc")
	if cmd != nil || m.overlay != overlayNone || m.refreshing() {
		t.Fatal("esc should go back without scanning")
	}
	m, _ = press(t, m, "r")
	m, cmd = press(t, m, "enter")
	if cmd == nil || !m.isFetching("prod") || m.overlay != overlayNone {
		t.Fatal("enter should scan anyway")
	}
	m.inFlight = map[string]int{}
	m, _ = press(t, m, "r")
	if m.blocked == nil {
		t.Fatal("continuing once must not switch the limit off")
	}
}

func TestStartupAtLimitShowsDashboard(t *testing.T) {
	m := New(Options{Providers: []provider.Provider{&fakeProvider{}}, Settings: settings.Settings{Regions: []string{"us-east-1"}, DailyCalls: 10}})
	m.usage.RecordCalls("fake", "prod", "x", 10, 0)
	res, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	res, cmd := res.Update(accountsMsg{accounts: []model.Account{{Provider: "fake", Name: "prod"}}})
	m = res.(Model)
	if view := plainView(m); cmd != nil || !strings.Contains(view, "Daily limit reached") || strings.Contains(view, "SYNCING") {
		t.Fatalf("should ask instead of loading forever:\n%s", view)
	}
	m, _ = press(t, m, "enter")
	if !m.isFetching("prod") {
		t.Fatal("enter should start the first scan")
	}
}

func TestProblemsAtLimitKeepsWhatIsKnown(t *testing.T) {
	m, p := problemsModel(t, 140)
	m = limited(m, 0, 50, 1, 50)
	m, cmd := press(t, m, "w")
	if cmd != nil || !strings.Contains(plainView(m), "50 of 50 paid metrics") {
		t.Fatalf("the metrics limit should hold back the check:\n%s", plainView(m))
	}
	m, _ = press(t, m, "esc")
	if view := plainView(m); p.calls != 0 || m.overlay != overlayProblems || !strings.Contains(view, "looks odd") {
		t.Fatalf("problems from the scan should still show:\n%s", view)
	}
	m, _ = press(t, m, "r")
	m, cmd = press(t, m, "enter")
	m = runAll(m, cmd)
	if p.calls != 1 || !strings.Contains(plainView(m), "38 errors") {
		t.Fatalf("enter should run the check:\n%s", plainView(m))
	}
	// Scans read no metrics, so that limit does not concern them.
	m, _ = press(t, m, "esc")
	m, _ = press(t, m, "r")
	if m.blocked != nil {
		t.Fatal("the metrics limit should not hold back a scan")
	}
}

func TestLogsAtLimit(t *testing.T) {
	m, p := logsModel(t, 140, 30)
	m, cmd := press(t, m, "o")
	pending := cmd
	m = limited(m, 10, 0, 10, 0)
	m, _ = press(t, m, "t")
	if m.blocked == nil || len(p.windows) != 0 {
		t.Fatal("a wider search should ask first")
	}
	// The search that was already running arrives behind the prompt.
	m = runAll(m, pending)
	m, _ = press(t, m, "esc")
	if view := plainView(m); !strings.Contains(view, "38×") || !strings.Contains(view, "last hour") {
		t.Fatalf("its result should be there after going back:\n%s", view)
	}
}

func TestEditLimits(t *testing.T) {
	m, _, repo := newSettingsTestModel(t)
	m, _ = press(t, m, "down", "down", "enter")
	if view := plainView(m); !strings.Contains(view, "[     20,000]") || !strings.Contains(view, "[      5,000]") {
		t.Fatalf("should show the default limits:\n%s", view)
	}
	tab := m.tabIndex
	m, _ = press(t, m, "3", "5", "0", "0", "down", "0")
	res, _ := m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	m = res.(Model)
	if view := plainView(m); !strings.Contains(view, "[      3,500]") || !strings.Contains(view, "[   no limit]") {
		t.Fatalf("typing should replace the limit, and 0 remove it:\n%s", view)
	}
	m, cmd := press(t, m, "enter")
	res, rescan := m.Update(cmd())
	m = res.(Model)
	if repo.saved.DailyCalls != 3500 || repo.saved.DailyMetrics != 0 || m.settings.DailyCalls != 3500 {
		t.Fatalf("saved %+v", repo.saved)
	}
	if rescan != nil || m.tabIndex != tab {
		t.Fatal("changing a limit should neither rescan nor switch tabs")
	}
}

func TestSettingsShowsUsage(t *testing.T) {
	m, _ := accountsTestModel(t)
	m.usage.RecordCalls("aws", "florencecare", "Lambda", 262, 1500)
	m.usage.RecordCalls("aws", "network", "S3", 82, 0)
	view := plainView(m)
	for _, want := range []string{"344 today", "1,500 today · about $0.02", "florencecare 262, network 82", "Lambda 262, S3 82"} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q", want)
		}
	}
}
