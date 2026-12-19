package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
)

// memLinks is an in-memory links.Repository: the TUI must work with any.
type memLinks struct {
	edges []model.Edge
	err   error
}

func (r *memLinks) List(context.Context) ([]model.Edge, error) { return r.edges, r.err }

func (r *memLinks) Add(_ context.Context, es ...model.Edge) error {
	if r.err == nil {
		r.edges = append(r.edges, es...)
	}
	return r.err
}

func (r *memLinks) Delete(_ context.Context, e model.Edge) error {
	if r.err != nil {
		return r.err
	}
	var kept []model.Edge
	for _, x := range r.edges {
		if x != e {
			kept = append(kept, x)
		}
	}
	r.edges = kept
	return nil
}

// pressRun sends one key and runs the command it returns.
func pressRun(t *testing.T, m Model, msg tea.KeyMsg) Model {
	t.Helper()
	res, cmd := m.Update(msg)
	if cmd != nil {
		res, _ = res.Update(cmd())
	}
	return res.(Model)
}

var (
	keyEnter = tea.KeyMsg{Type: tea.KeyEnter}
	keyTab   = tea.KeyMsg{Type: tea.KeyTab}
	keySpace = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")}
)

func typeText(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func linkModel(t *testing.T, repo *memLinks) Model {
	t.Helper()
	m := loadedModel(t, 130, 40)
	m.linksRepo = repo
	if !m.jumpTo(apiARN) {
		t.Fatal("could not open the API")
	}
	return m
}

func TestAddAndRemoveManualRelation(t *testing.T) {
	repo := &memLinks{}
	m := linkModel(t, repo)

	m = pressRun(t, m, typeText("a"))
	m = pressRun(t, m, typeText("orders-table"))
	m = pressRun(t, m, keyEnter)
	if !strings.Contains(plainView(m), "orders-api reads/writes orders-table") {
		t.Fatalf("the kind step should read as a sentence:\n%s", plainView(m))
	}
	m = pressRun(t, m, keyEnter)

	want := model.Edge{From: apiARN, Kind: model.RelReadsWrites, To: tableARN}
	if len(repo.edges) != 1 || repo.edges[0] != want {
		t.Fatalf("saved %+v, want %+v (reads/writes is the default for a database)", repo.edges, want)
	}
	view := plainView(m)
	if !m.detailOpen || !strings.Contains(view, "manual") || !strings.Contains(view, "added 1 relation") {
		t.Fatalf("the new relation should show in the detail view:\n%s", view)
	}
	if e := m.selectedManualLink(); e == nil || *e != want {
		t.Fatalf("the new relation should be selected, got %+v", e)
	}
	if in := m.graph.Incoming(tableARN); len(in) != 2 {
		t.Fatalf("the table should list it under used by, got %+v", in)
	}

	// A rescan keeps it.
	m.rebuildIndex()
	if len(m.graph.Outgoing(apiARN)) != 2 {
		t.Fatal("the relation should survive a rescan")
	}

	m = pressRun(t, m, typeText("d"))
	if len(repo.edges) != 0 || len(m.graph.Outgoing(apiARN)) != 1 {
		t.Fatalf("d should remove the manual relation, left %+v", repo.edges)
	}
	// Only the detected relation is left: d must not touch it.
	m = pressRun(t, m, typeText("d"))
	if len(m.graph.Outgoing(apiARN)) != 1 {
		t.Fatal("a detected relation cannot be removed")
	}
}

func TestLinkSeveralInReverse(t *testing.T) {
	repo := &memLinks{}
	m := linkModel(t, repo)

	m = pressRun(t, m, typeText("a"))
	m = pressRun(t, m, keyTab)
	m = pressRun(t, m, typeText("orders"))
	m = pressRun(t, m, keySpace)
	m = pressRun(t, m, tea.KeyMsg{Type: tea.KeyDown})
	m = pressRun(t, m, keySpace)
	if n := strings.Count(plainView(m), "[x]"); n != 2 {
		t.Fatalf("want 2 marked rows, got %d:\n%s", n, plainView(m))
	}
	if strings.Contains(plainView(m), "] orders-api") {
		t.Fatal("a resource should not be offered as its own target")
	}
	m = pressRun(t, m, keyEnter)
	pressRun(t, m, keyEnter)

	if len(repo.edges) != 2 {
		t.Fatalf("saved %+v, want 2", repo.edges)
	}
	for _, e := range repo.edges {
		if e.To != apiARN || e.Kind != model.RelInvokes {
			t.Errorf("reversed edge = %+v, want something invoking the API", e)
		}
	}
}

func TestLinkSaveFailureIsShown(t *testing.T) {
	m := linkModel(t, &memLinks{err: errors.New("disk full")})
	m = pressRun(t, m, typeText("a"))
	m = pressRun(t, m, typeText("orders-table"))
	m = pressRun(t, m, keyEnter)
	m = pressRun(t, m, keyEnter)
	if len(m.manual) != 0 || !strings.Contains(plainView(m), "disk full") {
		t.Fatalf("a failed save should say so and add nothing:\n%s", plainView(m))
	}
}

func TestLinkEditorFitsTerminal(t *testing.T) {
	for _, w := range []int{70, 100, 160} {
		m := loadedModel(t, w, 24)
		m.jumpTo(apiARN)
		check := func(step string) {
			for i, line := range strings.Split(m.View(), "\n") {
				if got := lipgloss.Width(line); got > w {
					t.Errorf("%s at width %d: line %d is %d wide", step, w, i, got)
				}
			}
		}
		check("detail")
		m = pressRun(t, m, typeText("a"))
		check("empty")
		m = pressRun(t, m, typeText("orders"))
		check("results")
		m = pressRun(t, m, keyEnter)
		check("kind")
	}
}

func TestAddingDetectedRelationSaysSo(t *testing.T) {
	m := linkModel(t, &memLinks{})
	m = pressRun(t, m, typeText("a"))
	m = pressRun(t, m, typeText(fnARN))
	m = pressRun(t, m, keyEnter) // a function defaults to invokes, which the API already does
	m = pressRun(t, m, keyEnter)
	if !strings.Contains(plainView(m), "already found") || len(m.graph.Outgoing(apiARN)) != 1 {
		t.Fatalf("a relation the scan found should not be listed twice:\n%s", plainView(m))
	}
}
