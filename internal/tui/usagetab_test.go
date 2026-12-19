package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/usage"
)

// oldUsage is a usage.Repository with fixed history.
type oldUsage struct {
	rows []usage.Record
	err  error
}

func (o *oldUsage) Add(_ context.Context, rs []usage.Record) error {
	o.rows = append(o.rows, rs...)
	return nil
}
func (o *oldUsage) Since(context.Context, string) ([]usage.Record, error) { return o.rows, o.err }

func usageTabModel(t *testing.T, days int) (Model, *oldUsage) {
	t.Helper()
	m, _ := accountsTestModel(t)
	repo := &oldUsage{}
	for i := 1; i <= days; i++ {
		day := time.Now().AddDate(0, 0, -i).Format(time.DateOnly)
		repo.rows = append(repo.rows,
			usage.Record{Day: day, Provider: "aws", Account: "prod", Service: "Lambda", Calls: 1000 * i, Metrics: 400},
			usage.Record{Day: day, Provider: "aws", Account: "dead", Service: "S3", Calls: 5})
	}
	m.usage = usage.NewMeter(repo)
	m.usage.RecordCalls("aws", "prod", "SQS", 42, 0)
	return m, repo
}

func TestUsageTabListsDays(t *testing.T) {
	m, _ := usageTabModel(t, 8)
	category := m.tabIndex
	m, cmd := press(t, m, "tab")
	m = runAll(m, cmd)
	view := plainView(m)
	for _, want := range []string{"Last  7 days    21,072 calls", "Last 30 days    36,082 calls", "3,200 metrics   about $0.03", "Today", "SQS"} {
		if !strings.Contains(view, want) {
			t.Errorf("missing %q", want)
		}
	}

	// Today keeps counting, and other days show who made their calls.
	m.usage.RecordCalls("aws", "prod", "SQS", 1, 0)
	if !strings.Contains(plainView(m), "43 calls") {
		t.Error("today should be live")
	}
	m, _ = press(t, m, "down", "3")
	if view := plainView(m); !strings.Contains(view, "1,000  Lambda") || !strings.Contains(view, "5  dead") {
		t.Errorf("missing yesterday's details:\n%s", view)
	}

	m, _ = press(t, m, "tab")
	if m.settingsPage.tab != settingsGeneral || m.tabIndex != category || !strings.Contains(plainView(m), "[x] prod") {
		t.Error("tab should return to the general settings and not touch the resource tabs")
	}
}

func TestUsageTabShowsFailure(t *testing.T) {
	m, repo := usageTabModel(t, 2)
	repo.err = errors.New("disk unplugged")
	m, cmd := press(t, m, "tab")
	m = runAll(m, cmd)
	if view := plainView(m); !strings.Contains(view, "could not be read: disk unplugged") || !strings.Contains(view, "Today") {
		t.Fatalf("should say so and still show today:\n%s", view)
	}
}

func TestUsageTabFitsTerminal(t *testing.T) {
	for _, size := range []struct{ w, h int }{{28, 10}, {70, 14}, {100, 24}, {160, 45}} {
		m, _ := usageTabModel(t, 60)
		res, _ := m.Update(tea.WindowSizeMsg{Width: size.w, Height: size.h})
		m, cmd := press(t, res.(Model), "tab")
		m = runAll(m, cmd)
		height := lipgloss.Height(m.View())
		for range 70 {
			m, _ = press(t, m, "down")
		}
		if lipgloss.Height(m.View()) != height {
			t.Errorf("%dx%d: height changes while scrolling", size.w, size.h)
		}
		if size.w >= 100 && !strings.Contains(plainView(m), "60,005") {
			t.Errorf("%dx%d: the oldest day should be reachable", size.w, size.h)
		}
		for i, line := range strings.Split(m.View(), "\n") {
			if got := lipgloss.Width(line); got > size.w {
				t.Errorf("%dx%d: line %d is %d wide", size.w, size.h, i, got)
			}
		}
	}
}
