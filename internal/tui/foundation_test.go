package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/settings"
)

const (
	apiARN   = "arn:aws:apigateway:us-east-1::/restapis/abc"
	fnARN    = "arn:aws:lambda:us-east-1:111111111111:function:orders"
	tableARN = "arn:aws:dynamodb:us-east-1:111111111111:table/orders-table"
)

func appResources() []model.Resource {
	return []model.Resource{
		{
			Provider: "aws", Account: "prod", Region: "us-east-1", Category: model.CategoryNetwork,
			Type: "apigateway-rest", ID: "abc", ARN: apiARN, Name: "orders-api", Status: "available",
			Health: model.HealthOK, Aliases: []string{"abc.execute-api.us-east-1.amazonaws.com"},
			Relations: []model.Relation{{Kind: model.RelInvokes, Target: fnARN + ":live", Via: "POST /orders"}},
		},
		{
			Provider: "aws", Account: "prod", Region: "us-east-1", Category: model.CategoryLambda,
			Type: "lambda-function", ID: "orders", ARN: fnARN, Name: "orders", Status: "active",
			Health: model.HealthOK, Tags: map[string]string{"team": "checkout"},
			Relations: []model.Relation{{Kind: model.RelReadsWrites, Target: tableARN}},
		},
		{
			Provider: "aws", Account: "prod", Region: "us-east-1", Category: model.CategoryDatabase,
			Type: "dynamodb-table", ID: "orders-table", ARN: tableARN, Name: "orders-table", Status: "ACTIVE",
			Health: model.HealthOK,
		},
	}
}

// loadedModel is a ready model with one account whose resources arrived.
func loadedModel(t *testing.T, w, h int) Model {
	t.Helper()
	m := New(Options{Settings: settings.Default()})
	res, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	m = res.(Model)
	res, _ = m.Update(accountsMsg{accounts: []model.Account{{Provider: "aws", Name: "prod"}}})
	m = res.(Model)
	res, _ = m.Update(resourcesMsg{
		account: model.Account{Provider: "aws", Name: "prod"}, resources: appResources(),
		fetchedAt: time.Now(), gen: m.scanGen,
	})
	return res.(Model)
}

func send(t *testing.T, m Model, keys ...string) Model {
	t.Helper()
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "up":
			msg = tea.KeyMsg{Type: tea.KeyUp}
		case "right":
			msg = tea.KeyMsg{Type: tea.KeyRight}
		default:
			msg = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		}
		res, _ := m.Update(msg)
		m = res.(Model)
	}
	return m
}

func TestSearchRanksExactAndIdentifierMatches(t *testing.T) {
	all := appResources()
	hits := searchResources(all, "orders")
	if len(hits) == 0 || hits[0].r.Name != "orders" {
		t.Fatalf("an exact name match should rank first, got %+v", hits)
	}

	hits = searchResources(all, "abc.execute-api")
	if len(hits) != 1 || hits[0].r.Name != "orders-api" || !strings.HasPrefix(hits[0].field, "alias") {
		t.Fatalf("a hostname should find its API through an alias, got %+v", hits)
	}

	hits = searchResources(all, "checkout")
	if len(hits) != 1 || hits[0].field != "tag team=checkout" {
		t.Fatalf("a tag value should match, got %+v", hits)
	}

	hits = searchResources(all, tableARN)
	if len(hits) == 0 || hits[0].field != "arn" {
		t.Fatalf("a full ARN should match exactly, got %+v", hits)
	}
}

func TestSearchJumpsToResourceAndFollowsRelations(t *testing.T) {
	m := loadedModel(t, 120, 40)

	m = send(t, m, "f", "o", "r", "d", "e", "r", "s", "-", "a", "p", "i", "enter")
	if m.overlay != overlayNone || !m.detailOpen {
		t.Fatal("enter on a search hit should close search and open the resource")
	}
	if r := m.selectedResource(); r == nil || r.ARN != apiARN {
		t.Fatalf("selected %+v, want the API", r)
	}
	if !strings.Contains(plainView(m), "Depends on (1)") {
		t.Fatalf("the detail view should list the API's relations:\n%s", plainView(m))
	}

	// Follow API → function (resolved through its :live qualifier) → table.
	m = send(t, m, "enter")
	if r := m.selectedResource(); r == nil || r.ARN != fnARN {
		t.Fatalf("following the relation selected %+v, want the function", r)
	}
	if model.AllCategories[m.tabIndex] != model.CategoryLambda {
		t.Fatal("following a relation should switch to the target's category")
	}
	view := plainView(m)
	if !strings.Contains(view, "Used by (1)") || !strings.Contains(view, "Depends on (1)") {
		t.Fatalf("the function should show both directions:\n%s", view)
	}

	m = send(t, m, "enter")
	if r := m.selectedResource(); r == nil || r.ARN != tableARN {
		t.Fatalf("selected %+v, want the table", r)
	}

	// esc walks back the way we came, then closes.
	m = send(t, m, "esc")
	if r := m.selectedResource(); r == nil || r.ARN != fnARN || !m.detailOpen {
		t.Fatalf("esc should go back to the function, got %+v", r)
	}
	m = send(t, m, "esc", "esc")
	if m.detailOpen {
		t.Fatal("esc past the start of the history should close the detail view")
	}
}

func TestCachedSnapshotSkipsLoadingScreen(t *testing.T) {
	scanned := time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)
	m := New(Options{
		Settings: settings.Default(),
		Cached: []model.Snapshot{
			{Provider: "aws", Account: "prod", ScannedAt: scanned, Resources: appResources()},
			{Provider: "aws", Account: "removed-profile", ScannedAt: scanned, Resources: appResources()},
		},
	})
	res, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = res.(Model)
	res, _ = m.Update(accountsMsg{accounts: []model.Account{{Provider: "aws", Name: "prod"}}})
	m = res.(Model)

	if m.isLoading() {
		t.Fatal("with every account cached the dashboard should show right away")
	}
	if len(m.all) != len(appResources()) {
		t.Fatalf("only discovered accounts' snapshots should load, got %d resources", len(m.all))
	}
	if !strings.Contains(plainView(m), "cached ") {
		t.Fatal("the header should say the data is cached until the live scan lands")
	}

	res, _ = m.Update(resourcesMsg{
		account: model.Account{Provider: "aws", Name: "prod"}, resources: appResources(),
		fetchedAt: time.Now(), gen: m.scanGen,
	})
	m = res.(Model)
	if strings.Contains(plainView(m), "cached ") {
		t.Fatal("after the live scan the header should show the sync time")
	}
}

func TestPartialFailureKeepsResourcesAndWarns(t *testing.T) {
	m := loadedModel(t, 120, 40)
	res, _ := m.Update(resourcesMsg{
		account: model.Account{Provider: "aws", Name: "prod"}, resources: appResources(),
		err:       &model.PartialError{Failures: []string{"sqs (us-east-1): AccessDenied"}},
		fetchedAt: time.Now(), gen: m.scanGen,
	})
	m = res.(Model)

	if st := m.statuses["prod"]; st.Health != model.HealthWarn || st.ResourceCount != 3 {
		t.Fatalf("status = %+v, want a warning that keeps the resources", st)
	}
	if !strings.Contains(plainView(m), "1 service could not be read") {
		t.Fatalf("the main panel should warn about the failed service:\n%s", plainView(m))
	}
	m = send(t, m, "e")
	if !strings.Contains(plainView(m), "sqs (us-east-1): AccessDenied") {
		t.Fatal("e should list the failures")
	}
}

func TestDiffMarksChangedResources(t *testing.T) {
	m := loadedModel(t, 120, 40)
	rs := appResources()
	before := rs[1]
	before.Status = "updating"
	res, _ := m.Update(resourcesMsg{
		account: model.Account{Provider: "aws", Name: "prod"}, resources: rs,
		fetchedAt: time.Now(), gen: m.scanGen,
		diff: &model.Diff{
			Account: "prod", Since: time.Now().Add(-time.Hour),
			Added:   []model.Resource{rs[2]},
			Changed: []model.Change{{Before: before, After: rs[1], Fields: []string{"Status"}}},
		},
	})
	m = res.(Model)
	if m.marks[tableARN] != "+" || m.marks[fnARN] != "~" {
		t.Fatalf("marks = %v", m.marks)
	}
	if !strings.Contains(plainView(m), "Δ 2") {
		t.Fatal("the header should count the changes")
	}
	m = send(t, m, "c")
	view := plainView(m)
	if !strings.Contains(view, "updating → active") {
		t.Fatalf("the changes overlay should describe the status change:\n%s", view)
	}
}

// TestViewFitsTerminal checks every screen stays inside the terminal in
// both dimensions, now that there are more tabs than fit a narrow one.
func TestViewFitsTerminal(t *testing.T) {
	for _, size := range []struct{ w, h int }{{80, 24}, {100, 30}, {160, 45}, {60, 20}} {
		m := loadedModel(t, size.w, size.h)
		screens := map[string]Model{
			"table":   send(t, m, "right"),
			"last":    send(t, m, "right", "9"),
			"detail":  send(t, m, "right", "3", "enter"),
			"search":  send(t, m, "f", "o"),
			"changes": send(t, m, "c"),
		}
		for name, s := range screens {
			lines := strings.Split(s.View(), "\n")
			if len(lines) > size.h {
				t.Errorf("%dx%d %s: %d lines, taller than %d", size.w, size.h, name, len(lines), size.h)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w > size.w {
					t.Errorf("%dx%d %s: line %d is %d wide: %q", size.w, size.h, name, i, w, ansiRE.ReplaceAllString(line, ""))
					break
				}
			}
		}
	}
}

func TestFollowingRelationKeepsAccountView(t *testing.T) {
	m := New(Options{Settings: settings.Default()})
	res, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = res.(Model)
	accounts := []model.Account{{Provider: "aws", Name: "dev"}, {Provider: "aws", Name: "prod"}}
	res, _ = m.Update(accountsMsg{accounts: accounts})
	m = res.(Model)

	prod := appResources()
	// The table lives in dev: the function's link to it crosses accounts.
	dev := []model.Resource{prod[2]}
	dev[0].Account = "dev"
	prod = prod[:2]
	for _, a := range []struct {
		name string
		rs   []model.Resource
	}{{"dev", dev}, {"prod", prod}} {
		res, _ = m.Update(resourcesMsg{account: model.Account{Provider: "aws", Name: a.name},
			resources: a.rs, fetchedAt: time.Now(), gen: m.scanGen})
		m = res.(Model)
	}

	// Sidebar: All Accounts, dev, prod. Select prod, open the API.
	m = send(t, m, "j", "j", "right", "1", "enter")
	if m.selectedAccountName() != "prod" || m.selectedResource().ARN != apiARN {
		t.Fatalf("setup: account %q, resource %+v", m.selectedAccountName(), m.selectedResource())
	}

	m = send(t, m, "enter") // API → function, same account
	if m.selectedAccountName() != "prod" || m.selectedResource().ARN != fnARN {
		t.Fatalf("following a same-account relation moved to %q", m.selectedAccountName())
	}

	m = send(t, m, "enter") // function → table in dev
	if m.selectedAccountName() != "dev" || m.selectedResource().ARN != tableARN {
		t.Fatalf("a cross-account relation should open the target's account, got %q", m.selectedAccountName())
	}

	m = send(t, m, "esc")
	if m.selectedAccountName() != "prod" || m.selectedResource().ARN != fnARN {
		t.Fatalf("esc should return to the function in prod, got %q", m.selectedAccountName())
	}

	// From All Accounts, following stays in All Accounts.
	m = send(t, m, "esc", "esc", "left", "k", "k", "right", "1", "enter", "enter")
	if m.sidebarIndex != 0 || m.selectedResource().ARN != fnARN {
		t.Fatalf("from All Accounts the view should stay there, sidebar=%d", m.sidebarIndex)
	}
}

func TestEntryPointsView(t *testing.T) {
	const (
		lbARN = "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/web/1"
		sgARN = "arn:aws:ec2:us-east-1:111111111111:security-group/sg-open"
	)
	prod := []model.Resource{
		{Provider: "aws", Account: "prod", Category: model.CategoryNetwork, Type: "dns-record",
			ID: "Z/api.example.com/A", Name: "api.example.com", Exposure: "public DNS name",
			Relations: []model.Relation{{Kind: model.RelRoutesTo, Target: "dualstack.web-1.elb.amazonaws.com."}}},
		{Provider: "aws", Account: "prod", Category: model.CategoryNetwork, Type: "load-balancer",
			ID: "web", ARN: lbARN, Name: "web", Exposure: "internet-facing application load balancer",
			Aliases:   []string{"web-1.elb.amazonaws.com"},
			Relations: []model.Relation{{Kind: model.RelSecuredBy, Target: sgARN}}},
		{Provider: "aws", Account: "prod", Category: model.CategoryNetwork, Type: "security-group",
			ID: "sg-open", ARN: sgARN, Name: "web-sg", Exposure: "inbound open to the internet: tcp/443"},
		{Provider: "aws", Account: "prod", Category: model.CategoryLambda, Type: "lambda-function",
			ID: "hook", ARN: fnARN, Name: "hook", Exposure: "function URL, auth NONE"},
		{Provider: "aws", Account: "prod", Category: model.CategoryLambda, Type: "lambda-function",
			ID: "private", Name: "private"},
	}
	dev := []model.Resource{{Provider: "aws", Account: "dev", Category: model.CategoryEC2, Type: "ec2-instance",
		ID: "i-1", Name: "bastion", Exposure: "public IP 1.2.3.4"}}

	m := New(Options{Settings: settings.Default()})
	res, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	m = res.(Model)
	res, _ = m.Update(accountsMsg{accounts: []model.Account{{Provider: "aws", Name: "dev"}, {Provider: "aws", Name: "prod"}}})
	m = res.(Model)
	for name, rs := range map[string][]model.Resource{"dev": dev, "prod": prod} {
		res, _ = m.Update(resourcesMsg{account: model.Account{Provider: "aws", Name: name},
			resources: rs, fetchedAt: time.Now(), gen: m.scanGen})
		m = res.(Model)
	}

	all := send(t, m, "p")
	view := plainView(all)
	for _, want := range []string{
		"Internet-facing entry points  5 · all accounts",
		"Public DNS names (1)", "Load balancers (1)", "Lambda function URLs (1)",
		"Instances with public IPs (1)", "Security groups open to the internet (1)",
		"via api.example.com", "⚠ open SG web-sg", "→ web", "used by 1",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("entry points view is missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "private") {
		t.Error("a resource without exposure must not be listed")
	}
	for _, it := range all.overlayItems {
		if strings.Contains(it.text, "hook") && it.color != colAmber {
			t.Error("a function URL without auth should be flagged")
		}
	}

	// Scoped to the selected account; enter opens the resource there.
	prodView := send(t, m, "j", "j", "p")
	if v := plainView(prodView); strings.Contains(v, "bastion") || !strings.Contains(v, "4 · prod") {
		t.Fatalf("on prod only prod's entry points should be listed:\n%s", v)
	}
	prodView = send(t, prodView, "down", "enter") // first row under the DNS header
	if r := prodView.selectedResource(); r == nil || r.Name != "api.example.com" || prodView.selectedAccountName() != "prod" {
		t.Fatalf("enter should open the DNS record in prod, got %+v", r)
	}
}

func TestSkippedRegionsAreNotesNotWarnings(t *testing.T) {
	m := loadedModel(t, 120, 40)
	res, _ := m.Update(resourcesMsg{
		account: model.Account{Provider: "aws", Name: "prod"}, resources: appResources(),
		err:       &model.PartialError{Skipped: []string{"eu-south-1: region not enabled for this account"}},
		fetchedAt: time.Now(), gen: m.scanGen,
	})
	m = res.(Model)
	if st := m.statuses["prod"]; st.Health != model.HealthOK {
		t.Fatalf("a skipped opt-in region should not turn the account amber, got %s", st.Health)
	}
	if strings.Contains(plainView(m), "could not be read") {
		t.Fatal("skipped regions must not be reported as failures")
	}
	if v := plainView(send(t, m, "e")); !strings.Contains(v, "skipped eu-south-1: region not enabled") {
		t.Fatalf("e should still mention the skipped region:\n%s", v)
	}
}
