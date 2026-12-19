package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
)

const goneARN = "arn:aws:dynamodb:eu-west-1:111111111111:table/elsewhere"

var keyEsc = tea.KeyMsg{Type: tea.KeyEsc}

func linksTabModel(t *testing.T, w int) (Model, *memLinks) {
	t.Helper()
	repo := &memLinks{edges: []model.Edge{
		{From: apiARN, Kind: model.RelReads, To: tableARN},
		{From: fnARN, Kind: model.RelWrites, To: goneARN},
		{From: goneARN, Kind: model.RelUnclassified, To: goneARN + "-2"},
	}}
	m := loadedModel(t, w, 30)
	m.linksRepo, m.manual = repo, repo.edges
	m.rebuildIndex()
	m = send(t, m, "right", "0")
	return m, repo
}

func TestLinksTabListsOpensAndReturns(t *testing.T) {
	m, _ := linksTabModel(t, 160)
	view := plainView(m)
	for _, want := range []string{"orders-api", "orders-table", "table/elsewhere", "not scanned", "1/3"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q:\n%s", want, view)
		}
	}

	// Rows sort by source: orders, orders-api, table/elsewhere.
	m = send(t, m, "down", "enter")
	if r := m.selectedResource(); r == nil || r.ARN != apiARN || !m.detailOpen {
		t.Fatalf("enter should open the source, got %+v", r)
	}
	if e := m.selectedManualLink(); e == nil || e.To != tableARN {
		t.Fatalf("the relation should be selected, got %+v", e)
	}
	m = send(t, m, "enter", "esc", "esc") // follow it, back, back to the tab
	if !m.onLinksTab() || m.cursor != 1 || m.detailOpen {
		t.Fatalf("esc should return to the same row, got tab %d row %d", m.tabIndex, m.cursor)
	}

	m = send(t, m, "down", "enter")
	if !m.onLinksTab() || !strings.Contains(plainView(m), "neither resource is scanned") {
		t.Fatalf("a relation with no scanned end cannot open:\n%s", plainView(m))
	}
}

func TestLinksTabRemovesAndFilters(t *testing.T) {
	m, repo := linksTabModel(t, 160)
	m = send(t, m, "down", "down")
	m = pressRun(t, m, typeText("d"))
	if len(repo.edges) != 2 || m.cursor != 1 || !strings.Contains(plainView(m), "removed 1 relation") {
		t.Fatalf("after d: %+v, cursor %d\n%s", repo.edges, m.cursor, plainView(m))
	}

	m = send(t, m, "/", "elsewhere", "enter")
	if rows := m.visibleLinks(); len(rows) != 1 || rows[0].edge.To != goneARN {
		t.Fatalf("filtered rows = %+v", rows)
	}
	m = pressRun(t, m, keyEsc)
	if len(m.visibleLinks()) != 2 {
		t.Fatal("esc should clear the filter")
	}
}

func TestLinksTabScopesToAccount(t *testing.T) {
	m, _ := linksTabModel(t, 160)
	m.sidebarIndex = 1 // prod
	if n := len(m.visibleLinks()); n != 2 {
		t.Fatalf("want the 2 relations touching prod, got %d", n)
	}
}

func TestLinksTabFitsTerminal(t *testing.T) {
	for _, w := range []int{70, 100, 130, 200} {
		m, _ := linksTabModel(t, w)
		for i, line := range strings.Split(m.View(), "\n") {
			if got := lipgloss.Width(line); got > w {
				t.Errorf("width %d: line %d is %d wide", w, i, got)
			}
		}
		if h := lipgloss.Height(m.View()); h > 30 {
			t.Errorf("width %d: view is %d lines tall", w, h)
		}
		if w == 130 {
			t.Log("\n" + plainView(m))
		}
	}
}
