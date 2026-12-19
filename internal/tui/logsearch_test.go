package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
	"github.com/steamedeo/cloudlume/internal/settings"
)

// searchProvider answers log reads per function name.
type searchProvider struct {
	sickProvider
	logs map[string]func() (model.LogReport, error)
	read []string
}

func (p *searchProvider) HasLogs(r model.Resource) bool { return r.Type == "lambda-function" }

func (p *searchProvider) ErrorLogs(_ context.Context, _ model.Account, r model.Resource, _ time.Duration) (model.LogReport, error) {
	p.read = append(p.read, r.Name)
	if f := p.logs[r.Name]; f != nil {
		return f()
	}
	return model.LogReport{}, nil
}

func searchModel(t *testing.T, w, h int) (Model, *searchProvider) {
	t.Helper()
	logged := func(title string, n int) func() (model.LogReport, error) {
		return func() (model.LogReport, error) {
			return model.LogReport{Errors: n, Groups: []model.LogGroup{{Title: title, Sample: title + " in full", Count: n, Last: time.Now()}}}, nil
		}
	}
	denied := func() (model.LogReport, error) { return model.LogReport{}, errors.New("AccessDenied") }
	p := &searchProvider{logs: map[string]func() (model.LogReport, error){
		"f1": logged("rare 日本語 problem", 2),
		"f2": logged("common problem", 40),
		"f3": denied, "f4": denied,
		"f5": func() (model.LogReport, error) { return model.LogReport{}, provider.ErrNoLogs },
		"f6": func() (model.LogReport, error) {
			return model.LogReport{Partial: true, ReadBackTo: time.Date(2026, 12, 16, 9, 30, 0, 0, time.Local)}, nil
		},
	}}
	m := New(Options{Providers: []provider.Provider{p}, Settings: settings.Default()})
	account := model.Account{Provider: "aws", Name: "prod"}
	var rs []model.Resource
	for i := range 8 {
		n := fmt.Sprintf("f%d", i)
		rs = append(rs, model.Resource{Provider: "aws", Account: "prod", Region: "eu-west-1", ARN: "arn:" + n, ID: n, Name: n,
			Type: "lambda-function", Category: model.CategoryLambda})
	}
	for _, msg := range []tea.Msg{tea.WindowSizeMsg{Width: w, Height: h}, accountsMsg{accounts: []model.Account{account}},
		resourcesMsg{account: account, resources: rs, fetchedAt: time.Now()}} {
		res, _ := m.Update(msg)
		m = res.(Model)
	}
	m, _ = press(t, m, "w")
	return m, p
}

// drain runs cmd and everything the results start.
func drain(m Model, cmd tea.Cmd) Model {
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		res, next := m.Update(msg)
		m = res.(Model)
		queue = append(queue, next)
	}
	return m
}

func TestSearchAllLogs(t *testing.T) {
	m, p := searchModel(t, 170, 30)
	if len(p.read) != 0 {
		t.Fatal("opening the problems view must not search logs")
	}
	m, cmd := press(t, m, "o")
	if m.search.running != searchWorkers || !strings.Contains(plainView(m), "0 of 8 functions…") {
		t.Fatalf("should read a few at a time:\n%s", plainView(m))
	}
	m = drain(m, cmd)
	view := plainView(m)
	for _, want := range []string{"8 of 8 functions", "Functions that logged errors (2)", "common problem",
		"prod: AccessDenied (2 functions)", "f6: no errors, but only read back to Dec 16 09:30"} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Index(view, "common problem") > strings.Index(view, "rare") || strings.Contains(view, "no log group") || len(p.read) != 8 {
		t.Errorf("read %v:\n%s", p.read, view)
	}

	// The errors already read show without asking AWS again.
	m, _ = press(t, m, "down", "enter")
	if view := plainView(m); !strings.Contains(view, "problem in full") || !strings.Contains(view, "rare") || len(p.read) != 8 {
		t.Fatalf("should show the logs of the selected function:\n%s", view)
	}
	m, _ = press(t, m, "esc")
	if m.overlay != overlayLogSearch || m.overlayItems[m.overlayCursor].key != "arn:f1" {
		t.Fatal("esc should return to the same row of the search")
	}
	m, _ = press(t, m, "enter", "enter")
	if r := m.selectedResource(); !m.detailOpen || r == nil || r.Name != "f1" || m.search.active {
		t.Fatal("enter on the logs should open the function and drop the search")
	}
}

func TestClosingSearchStopsIt(t *testing.T) {
	m, p := searchModel(t, 170, 30)
	m, cmd := press(t, m, "o")
	m, _ = press(t, m, "esc")
	if m.overlay != overlayProblems {
		t.Fatal("esc should return to the problems")
	}
	m = drain(m, cmd)
	if len(p.read) != searchWorkers || len(m.search.hits) != 0 {
		t.Fatalf("read %v after closing", p.read)
	}
}

func TestSearchPausesAtDailyLimit(t *testing.T) {
	m, p := searchModel(t, 170, 30)
	m.settings.DailyCalls = 10
	m.usage.RecordCalls("aws", "prod", "x", 9, 0)
	m, cmd := press(t, m, "o")
	m.usage.RecordCalls("aws", "prod", "x", 1, 0)
	m = drain(m, cmd)
	if len(p.read) != searchWorkers || !strings.Contains(plainView(m), "3 of 8 functions · stopped: 10 of 10 API calls") {
		t.Fatalf("read %v:\n%s", p.read, plainView(m))
	}
	m, _ = press(t, m, "c")
	m, cmd = press(t, m, "enter")
	m = drain(m, cmd)
	if len(p.read) != 8 || m.overlay != overlayLogSearch || m.search.stopped != "" {
		t.Fatalf("continuing should read the rest once, read %v", p.read)
	}
}

func TestTimeSpanIsSharedAndChecksAgain(t *testing.T) {
	m, p := searchModel(t, 170, 30)
	m, cmd := press(t, m, "r")
	_ = cmd // still running for the last hour
	m, cmd = press(t, m, "t")
	m = drain(m, cmd)
	if got := p.spans[len(p.spans)-1]; got != 6*time.Hour || !strings.Contains(plainView(m), "last 6 hours") {
		t.Fatalf("checked %v:\n%s", got, plainView(m))
	}
	m, _ = press(t, m, "esc")
	n := p.calls
	m, cmd = press(t, m, "w")
	m = drain(m, cmd)
	if p.calls != n {
		t.Fatal("the result for this time span is still fresh")
	}
	m, _ = press(t, m, "o")
	if m.search.window != 6*time.Hour || m.settings.Normalized().LookBack != time.Hour {
		t.Fatal("the search should use the same span, without changing the setting")
	}
}

func TestLookBackSetting(t *testing.T) {
	m, _, repo := newSettingsTestModel(t)
	m, _ = press(t, m, "down", "down", "enter", "down", "down", "space", "space")
	if view := plainView(m); !strings.Contains(view, "Look back             [   24 hours]") {
		t.Fatalf("missing the choice:\n%s", view)
	}
	m, _ = press(t, m, "space", "space")
	if !strings.Contains(plainView(m), "[     7 days]") {
		t.Fatal("7 days should be the longest")
	}
	m, cmd := press(t, m, "enter")
	res, rescan := m.Update(cmd())
	m = res.(Model)
	if repo.saved.LookBack != 7*24*time.Hour || m.window != 7*24*time.Hour || rescan != nil {
		t.Fatalf("saved %v, using %v", repo.saved.LookBack, m.window)
	}
	m, _ = press(t, m, "space")
	if !strings.Contains(plainView(m), "[     1 hour]") {
		t.Fatal("after the longest it should start over")
	}
}

func TestSearchFitsTerminal(t *testing.T) {
	for _, size := range []struct{ w, h int }{{70, 14}, {100, 24}, {160, 45}} {
		m, _ := searchModel(t, size.w, size.h)
		m, cmd := press(t, m, "o")
		m = drain(m, cmd)
		if h := lipgloss.Height(m.View()); h > size.h {
			t.Errorf("%dx%d: view is %d lines tall", size.w, size.h, h)
		}
		for i, line := range strings.Split(m.View(), "\n") {
			if got := lipgloss.Width(line); got > size.w {
				t.Errorf("%dx%d: line %d is %d wide", size.w, size.h, i, got)
			}
		}
		if size.w == 160 {
			t.Log("\n" + plainView(m))
		}
	}
}
