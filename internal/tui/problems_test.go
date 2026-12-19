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

// sickProvider is a provider.Diagnoser with one known problem and a
// scripted live result.
type sickProvider struct {
	live  provider.Diagnosis
	calls int
	spans []time.Duration
}

func (p *sickProvider) Name() string                                      { return "aws" }
func (p *sickProvider) Accounts(context.Context) ([]model.Account, error) { return nil, nil }
func (p *sickProvider) FetchResources(context.Context, model.Account) ([]model.Resource, error) {
	return nil, nil
}

func (p *sickProvider) KnownProblems(rs []model.Resource, _ bool) []model.Problem {
	for _, r := range rs {
		if r.ARN == tableARN {
			return []model.Problem{model.NewProblem(r, model.SeverityWarn, "looks odd")}
		}
	}
	return nil
}

func (p *sickProvider) Diagnose(_ context.Context, _ model.Account, _ []model.Resource, w time.Duration, _ *provider.Budget) provider.Diagnosis {
	p.calls++
	p.spans = append(p.spans, w)
	return p.live
}

// runAll runs cmd, including batches, and feeds the results back.
func runAll(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			m = runAll(m, c)
		}
		return m
	}
	res, _ := m.Update(msg)
	return res.(Model)
}

func problemsModel(t *testing.T, w int) (Model, *sickProvider) {
	t.Helper()
	m := loadedModel(t, w, 30)
	p := &sickProvider{live: provider.Diagnosis{Metrics: 6, Problems: []model.Problem{
		{Severity: model.SeverityCritical, Key: fnARN, Subject: "orders", Type: "lambda-function", Account: "prod", Text: "38 errors"},
	}}}
	m.providers = []provider.Provider{p}
	m.rebuildIndex()
	return m, p
}

func TestProblemsViewChecksOnDemandAndCaches(t *testing.T) {
	m, p := problemsModel(t, 140)
	if p.calls != 0 {
		t.Fatal("nothing may be checked before the view is opened")
	}

	m, cmd := press(t, m, "w")
	if view := plainView(m); !strings.Contains(view, "looks odd") || !strings.Contains(view, "checking alarms") {
		t.Fatalf("problems from the scan should show while the checks run:\n%s", view)
	}
	m = runAll(m, cmd)
	view := plainView(m)
	if !strings.Contains(view, "Broken (1)") || !strings.Contains(view, "Worth a look (1)") || !strings.Contains(view, "6 metrics read") {
		t.Fatalf("missing live results:\n%s", view)
	}
	if strings.Index(view, "38 errors") > strings.Index(view, "looks odd") {
		t.Fatal("broken should come first")
	}

	m, _ = press(t, m, "esc")
	m, cmd = press(t, m, "w")
	m = runAll(m, cmd)
	if p.calls != 1 {
		t.Fatalf("reopening within the cache time checked again: %d calls", p.calls)
	}
	m, cmd = press(t, m, "r")
	m = runAll(m, cmd)
	if p.calls != 2 {
		t.Fatalf("r should check again, got %d calls", p.calls)
	}

	d := m.diagnoses["prod"]
	d.at = time.Now().Add(-diagnosisTTL)
	m.diagnoses["prod"] = d
	m, _ = press(t, m, "esc")
	_, cmd = press(t, m, "w")
	if cmd == nil {
		t.Fatal("an old result should be checked again")
	}
}

func TestProblemsViewOpensResource(t *testing.T) {
	m, _ := problemsModel(t, 140)
	m, cmd := press(t, m, "w")
	m = runAll(m, cmd)
	m, _ = press(t, m, "enter") // the worst problem, though it arrived last
	if r := m.selectedResource(); r == nil || r.ARN != fnARN || !m.detailOpen {
		t.Fatalf("enter should open the function, got %+v", r)
	}
	if view := plainView(m); !strings.Contains(view, "Problems (1)") || !strings.Contains(view, "38 errors") {
		t.Fatalf("the detail view should repeat the problem:\n%s", view)
	}
}

func TestProblemsViewKeepsCursorTheUserMoved(t *testing.T) {
	m, _ := problemsModel(t, 140)
	m, cmd := press(t, m, "w")
	m = runAll(m, cmd)
	m, _ = press(t, m, "down", "down")
	if !strings.Contains(m.overlayItems[m.overlayCursor].text, "looks odd") {
		t.Fatalf("cursor is on %q", m.overlayItems[m.overlayCursor].text)
	}
	m.refreshProblems()
	if !strings.Contains(m.overlayItems[m.overlayCursor].text, "looks odd") {
		t.Fatal("new results should not move the cursor off the user's row")
	}
}

func TestProblemsViewNeverHidesFailedChecks(t *testing.T) {
	m, p := problemsModel(t, 140)
	p.live = provider.Diagnosis{Failures: []string{"alarms (us-east-1): AccessDenied"}}
	m.byAccount["prod"] = m.byAccount["prod"][:1] // no known problems either
	m.rebuildIndex()
	m, cmd := press(t, m, "w")
	m = runAll(m, cmd)
	view := plainView(m)
	if !strings.Contains(view, "AccessDenied") || strings.Contains(view, "no problems found") {
		t.Fatalf("a failed check must not look like good news:\n%s", view)
	}
	m, _ = press(t, m, "esc")
	_, cmd = press(t, m, "w")
	runAll(m, cmd)
	if p.calls != 2 {
		t.Fatal("a failed check should be retried, not cached")
	}
}

func TestProblemsViewDropsResultsFromOldRegions(t *testing.T) {
	m, _ := problemsModel(t, 140)
	m, cmd := press(t, m, "w")
	m.diagnoses = map[string]diagnosis{} // what a settings save does
	m = runAll(m, cmd)
	if len(m.diagnoses["prod"].result.Problems) != 0 {
		t.Fatal("a result for the old regions should be dropped")
	}
}

func TestProblemsViewFitsTerminal(t *testing.T) {
	for _, w := range []int{70, 100, 140} {
		m, _ := problemsModel(t, w)
		m, cmd := press(t, m, "w")
		m = runAll(m, cmd)
		for i, line := range strings.Split(m.View(), "\n") {
			if got := lipgloss.Width(line); got > w {
				t.Errorf("width %d: line %d is %d wide", w, i, got)
			}
		}
		if w == 140 {
			t.Log("\n" + plainView(m))
		}
	}
}

func TestProblemsViewSaysWhenAnAccountWasNotScanned(t *testing.T) {
	m, _ := problemsModel(t, 140)
	res, _ := m.Update(resourcesMsg{
		account: m.accounts[0], err: errors.New("prod: resolve identity: InvalidClientTokenId"),
		fetchedAt: time.Now(), gen: m.scanGen,
	})
	m, _ = press(t, res.(Model), "w")
	if view := plainView(m); !strings.Contains(view, "prod: account could not be scanned: resolve identity: InvalidClientTokenId") {
		t.Fatalf("a failed account should say so, with the reason:\n%s", view)
	}
}
