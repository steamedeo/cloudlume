package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

// loggingProvider is a provider.LogReader for Lambda functions.
type loggingProvider struct {
	sickProvider
	report  model.LogReport
	err     error
	windows []time.Duration
}

func (p *loggingProvider) HasLogs(r model.Resource) bool { return r.Type == "lambda-function" }

func (p *loggingProvider) ErrorLogs(_ context.Context, _ model.Account, _ model.Resource, w time.Duration) (model.LogReport, error) {
	p.windows = append(p.windows, w)
	return p.report, p.err
}

func logsModel(t *testing.T, w, h int) (Model, *loggingProvider) {
	t.Helper()
	m := loadedModel(t, w, h)
	long := strings.Repeat("日本語 wide stack frame\n\tat handler 🚀 ", 40)
	p := &loggingProvider{report: model.LogReport{Errors: 41, Groups: []model.LogGroup{
		{Title: "Task timed out after 3.00 seconds", Sample: "Task timed out after 3.00 seconds", Count: 38, Last: time.Now()},
		{Title: "TypeError: x is undefined 日本語", Sample: "TypeError: x is undefined\n" + long + "\nlast line", Count: 3, Last: time.Now()},
	}}}
	m.providers = []provider.Provider{p}
	if !m.jumpTo(fnARN) {
		t.Fatal("could not open the function")
	}
	return m, p
}

func TestLogsOpenFromFunctionAndAreNotKept(t *testing.T) {
	m, p := logsModel(t, 140, 30)
	if !strings.Contains(plainView(m), "o error logs") {
		t.Fatal("the function's page should mention the key")
	}
	m, cmd := press(t, m, "o")
	if !strings.Contains(plainView(m), "reading logs") {
		t.Fatal("should say it is loading")
	}
	m = runAll(m, cmd)
	view := plainView(m)
	if !strings.Contains(view, "38×") || !strings.Contains(view, "41 errors, 2 different") {
		t.Fatalf("missing the grouped errors:\n%s", view)
	}

	m, _ = press(t, m, "down")
	if view = plainView(m); !strings.Contains(view, "wide stack frame") || strings.Contains(view, "last line") {
		t.Fatalf("should show the start of the selected message:\n%s", view)
	}
	for range 30 {
		m = pressRun(t, m, tea.KeyMsg{Type: tea.KeyPgDown})
	}
	if view = plainView(m); !strings.Contains(view, "last line") {
		t.Fatalf("should scroll to the end:\n%s", view)
	}
	m = pressRun(t, m, tea.KeyMsg{Type: tea.KeyPgUp})
	if strings.Contains(plainView(m), "last line") {
		t.Fatal("one page up from the end should move right away")
	}

	m, cmd = press(t, m, "t")
	m = runAll(m, cmd)
	if len(p.windows) != 2 || p.windows[0] != time.Hour || p.windows[1] != 24*time.Hour {
		t.Fatalf("windows read = %v", p.windows)
	}

	m, _ = press(t, m, "esc")
	if !m.detailOpen || len(m.logs.report.Groups) != 0 {
		t.Fatal("esc should return to the function and drop the logs")
	}
}

func TestLogsIgnoresLateResults(t *testing.T) {
	m, _ := logsModel(t, 140, 30)
	m, first := press(t, m, "o")
	m, _ = press(t, m, "esc")
	m = runAll(m, first)
	if len(m.logs.report.Groups) != 0 {
		t.Fatal("logs that arrive after closing should be dropped")
	}
	m, _ = press(t, m, "o")
	m = runAll(m, first)
	if !m.logs.loading {
		t.Fatal("an older read should not stand in for the current one")
	}
}

func TestLogsOnlyForResourcesThatHaveThem(t *testing.T) {
	m, p := logsModel(t, 140, 30)
	m.jumpTo(tableARN)
	m, _ = press(t, m, "o")
	if m.overlay != overlayNone || len(p.windows) != 0 || strings.Contains(plainView(m), "error logs") {
		t.Fatal("a table has no logs to open")
	}
}

func TestLogsShowsFailure(t *testing.T) {
	m, p := logsModel(t, 140, 30)
	p.report, p.err = model.LogReport{}, errors.New("AccessDenied")
	m, cmd := press(t, m, "o")
	m = runAll(m, cmd)
	if view := plainView(m); !strings.Contains(view, "AccessDenied") || strings.Contains(view, "no errors") {
		t.Fatalf("a failed read must not look like no errors:\n%s", view)
	}
}

func TestLogsFitTerminal(t *testing.T) {
	for _, size := range []struct{ w, h int }{{70, 14}, {100, 24}, {160, 45}} {
		m, _ := logsModel(t, size.w, size.h)
		m, cmd := press(t, m, "o")
		m = runAll(m, cmd)
		m, _ = press(t, m, "down")
		if h := lipgloss.Height(m.View()); h > size.h {
			t.Errorf("%dx%d: view is %d lines tall", size.w, size.h, h)
		}
		for i, line := range strings.Split(m.View(), "\n") {
			if got := lipgloss.Width(line); got > size.w {
				t.Errorf("%dx%d: line %d is %d wide", size.w, size.h, i, got)
			}
		}
		if size.w == 100 {
			t.Log("\n" + plainView(m))
		}
	}
}

func TestProblemsBadge(t *testing.T) {
	m, p := problemsModel(t, 140)
	if !strings.Contains(plainView(m), "! 1 TO CHECK") {
		t.Fatalf("a minor problem should show as one to check:\n%s", plainView(m))
	}
	if p.calls != 0 {
		t.Fatal("the badge must not start a check")
	}
	m, cmd := press(t, m, "w")
	m = runAll(m, cmd)
	m, _ = press(t, m, "esc")
	if !strings.Contains(plainView(m), "✗ 1 PROBLEM ") {
		t.Fatalf("something broken should take over the badge:\n%s", plainView(m))
	}
	res, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	if !strings.Contains(plainView(res.(Model)), "✗ 1 PROBLEM") {
		t.Fatal("the badge should be the last thing to go on a narrow terminal")
	}
}

func TestVimKeysStillMoveOnFunctionPage(t *testing.T) {
	m, p := logsModel(t, 140, 30)
	m, _ = press(t, m, "h", "l", "l")
	if m.focus != focusTable || m.overlay != overlayNone || len(p.windows) != 0 {
		t.Fatal("l should move right, not open the logs")
	}
}
