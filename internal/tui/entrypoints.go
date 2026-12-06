package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/steamedeo/cloudlume/internal/model"
)

// entryGroups orders the entry points view from the outside in: the names
// people type, the edges that receive traffic, then what is exposed
// directly, then the firewall rules that allow it.
var entryGroups = []struct {
	title string
	types []string
}{
	{"Public DNS names", []string{"dns-record"}},
	{"CDN distributions", []string{"cloudfront-distribution"}},
	{"APIs", []string{"apigateway-rest", "apigateway-http", "apigateway-websocket"}},
	{"Load balancers", []string{"load-balancer"}},
	{"Lambda function URLs", []string{"lambda-function"}},
	{"Instances with public IPs", []string{"ec2-instance"}},
	{"Databases", []string{"rds-instance"}},
	{"Buckets", []string{"s3-bucket"}},
	{"Security groups open to the internet", []string{"security-group"}},
}

// entryPointItems lists every exposed resource in the selected account (or
// all accounts), grouped by kind. Each row says why it is exposed, which
// public DNS names lead to it and what it sends traffic to.
func (m Model) entryPointItems() []listItem {
	account := m.selectedAccountName()
	byType := map[string][]*model.Resource{}
	for i := range m.all {
		r := &m.all[i]
		if r.Exposure == "" || (account != "" && r.Account != account) {
			continue
		}
		byType[r.Type] = append(byType[r.Type], r)
	}

	grouped := map[string]bool{}
	var items []listItem
	addGroup := func(title string, rs []*model.Resource) {
		if len(rs) == 0 {
			return
		}
		sort.SliceStable(rs, func(i, j int) bool { return rs[i].Name < rs[j].Name })
		items = append(items, listItem{text: fmt.Sprintf("%s (%d)", title, len(rs)), header: true})
		for _, r := range rs {
			text, warn := m.entryPointRow(r, account == "")
			color := colText
			if warn {
				color = colAmber
			}
			items = append(items, listItem{text: text, color: color, key: r.Key()})
		}
	}
	for _, g := range entryGroups {
		var rs []*model.Resource
		for _, t := range g.types {
			rs = append(rs, byType[t]...)
			grouped[t] = true
		}
		addGroup(g.title, rs)
	}
	var other []*model.Resource
	for t, rs := range byType {
		if !grouped[t] {
			other = append(other, rs...)
		}
	}
	addGroup("Other", other)
	return items
}

// entryPointRow renders one exposed resource. warn is set when it is
// reachable without authentication or through a security group open to
// any address.
func (m Model) entryPointRow(r *model.Resource, showAccount bool) (string, bool) {
	key := r.Key()
	parts := []string{r.Exposure}
	warn := strings.Contains(r.Exposure, "auth NONE")

	var via, behind, openSGs []string
	usedBy := 0
	for _, l := range m.graph.Incoming(key) {
		switch {
		case l.Kind == model.RelRoutesTo && l.Resource != nil && l.Resource.Type == "dns-record":
			via = append(via, l.Resource.Name)
		case l.Kind == model.RelSecuredBy:
			usedBy++
		}
	}
	for _, l := range m.graph.Outgoing(key) {
		switch l.Kind {
		case model.RelRoutesTo, model.RelInvokes:
			behind = append(behind, linkLabel(l))
		case model.RelSecuredBy:
			if l.Resource != nil && l.Resource.Exposure != "" {
				openSGs = append(openSGs, l.Resource.Name)
			}
		}
	}

	if len(via) > 0 {
		parts = append(parts, "via "+listSome(via, 2))
	}
	if len(behind) > 0 {
		parts = append(parts, "→ "+listSome(behind, 3))
	}
	if r.Type == "security-group" {
		parts = append(parts, fmt.Sprintf("used by %d", usedBy))
	}
	if len(openSGs) > 0 && r.Type != "security-group" {
		parts = append(parts, "⚠ open SG "+listSome(openSGs, 2))
		warn = true
	}

	name := r.Name
	if showAccount {
		name += " · " + r.Account
	}
	return fmt.Sprintf("  %-36s %s", name, strings.Join(parts, " · ")), warn
}

func linkLabel(l model.Link) string {
	if l.Resource != nil {
		return l.Resource.Name
	}
	return l.Ref
}

// listSome joins up to n items and counts the rest: "a, b +3".
func listSome(items []string, n int) string {
	seen := map[string]bool{}
	var uniq []string
	for _, s := range items {
		if !seen[s] {
			seen[s] = true
			uniq = append(uniq, s)
		}
	}
	if len(uniq) <= n {
		return strings.Join(uniq, ", ")
	}
	return strings.Join(uniq[:n], ", ") + fmt.Sprintf(" +%d", len(uniq)-n)
}
