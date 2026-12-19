package tui

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func plainView(m Model) string {
	return ansiRE.ReplaceAllString(m.View(), "")
}

func TestRefreshKeyShowsProgressUntilResultsLand(t *testing.T) {
	m, _, _ := newSettingsTestModel(t)
	if strings.Contains(plainView(m), "REFRESHING") {
		t.Fatal("no refresh should be shown before r is pressed")
	}

	m, cmd := press(t, m, "r")
	if cmd == nil {
		t.Fatal("r should start a fetch")
	}
	if !m.refreshing() || !m.isFetching("default") {
		t.Fatal("r should mark the account as being fetched")
	}
	if !strings.Contains(plainView(m), "REFRESHING") {
		t.Fatal("the header should show a REFRESHING indicator while fetching")
	}

	res, _ := m.Update(resourcesMsg{account: m.accounts[0], fetchedAt: time.Now(), gen: m.scanGen})
	m = res.(Model)
	if m.refreshing() {
		t.Fatal("refresh should clear once the account's results arrive")
	}
	view := plainView(m)
	if strings.Contains(view, "REFRESHING") || !strings.Contains(view, "synced ") {
		t.Fatalf("after the refresh the header should show the sync time, not REFRESHING:\n%s", view)
	}
}

func TestRefreshKeyDoesNotStackDuplicateFetches(t *testing.T) {
	m, _, _ := newSettingsTestModel(t)
	m, first := press(t, m, "r")
	_, second := press(t, m, "r")
	if first == nil {
		t.Fatal("first r should start a fetch")
	}
	if second != nil {
		t.Fatal("r while the account is already being fetched should not start another fetch")
	}
}

func TestStaleResultDoesNotClearNewerFetch(t *testing.T) {
	m, _, _ := newSettingsTestModel(t)
	m, _ = press(t, m, "r") // gen 0 in flight
	m.scanGen++             // scope changed (settings save)
	cmd := m.scan(m.accounts)
	if cmd == nil {
		t.Fatal("a scope change must refetch even though an old fetch is in flight")
	}

	res, _ := m.Update(resourcesMsg{account: m.accounts[0], fetchedAt: time.Now(), gen: 0})
	m = res.(Model)
	if !m.isFetching("default") {
		t.Fatal("a stale result must not clear the in-flight marker of the newer fetch")
	}
}

func TestSpinnerLoopStopsWhenIdle(t *testing.T) {
	m, _, _ := newSettingsTestModel(t)
	m, _ = press(t, m, "r")
	if !m.spinning {
		t.Fatal("starting a fetch should start the spinner")
	}

	res, next := m.Update(spinnerTickMsg{})
	m = res.(Model)
	if next == nil || m.spinnerIndex != 1 {
		t.Fatal("spinner should advance and reschedule while fetching")
	}

	res, _ = m.Update(resourcesMsg{account: m.accounts[0], fetchedAt: time.Now(), gen: m.scanGen})
	m = res.(Model)
	res, next = m.Update(spinnerTickMsg{})
	m = res.(Model)
	if next != nil || m.spinning {
		t.Fatal("spinner loop should stop once nothing is in flight")
	}
}
