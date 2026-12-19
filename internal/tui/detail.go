package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

// detailLink is one relation shown in the detail view.
type detailLink struct {
	model.Link
	incoming bool // the other resource points at this one
}

// detailLinks lists r's relations: what it depends on, then what uses it.
func (m Model) detailLinks(r model.Resource) []detailLink {
	key := r.Key()
	var out []detailLink
	for _, l := range m.graph.Outgoing(key) {
		out = append(out, detailLink{Link: l})
	}
	for _, l := range m.graph.Incoming(key) {
		out = append(out, detailLink{Link: l, incoming: true})
	}
	return out
}

// detailLine is one rendered line of the detail view; link is the index
// of the relation it shows, or -1.
type detailLine struct {
	text string
	link int
}

const detailLabelWidth = 18

func (m Model) detailLines(r model.Resource, links []detailLink, width int) []detailLine {
	valueWidth := width - detailLabelWidth
	if valueWidth < 4 {
		valueWidth = 4
	}
	var lines []detailLine
	add := func(s string) { lines = append(lines, detailLine{text: s, link: -1}) }
	field := func(label, value string) {
		if value == "" {
			return
		}
		add(dimStyle.Width(detailLabelWidth).Render(truncate(label, detailLabelWidth)) +
			textStyle.Render(truncate(value, valueWidth)))
	}
	section := func(title string) {
		add("")
		add(boldStyle.Render(title))
	}

	nameWidth := width - 24 // leave room for the status pill and change marker
	if nameWidth < 4 {
		nameWidth = 4
	}
	title := boldStyle.Render(truncate(r.Name, nameWidth)) + "  " + healthPill(statusLabel(r), r.Health)
	switch m.marks[r.Key()] {
	case "+":
		title += "  " + lipgloss.NewStyle().Foreground(colGreen).Render("new since last scan")
	case "~":
		title += "  " + lipgloss.NewStyle().Foreground(colAmber).Render("changed since last scan")
	}
	add(title)
	add("")

	account := r.Account
	if r.AccountID != "" {
		account += " · " + r.AccountID
	}
	field("Type", r.Type)
	field("Account", account)
	field("Region", r.Region)
	if r.ID != r.Name {
		field("ID", r.ID)
	}
	field("ARN", r.ARN)
	if r.Exposure != "" {
		add(dimStyle.Width(detailLabelWidth).Render("Internet") +
			lipgloss.NewStyle().Foreground(colAmber).Render(truncate(r.Exposure, valueWidth)))
	}
	for _, d := range r.Details {
		field(d.Label, d.Value)
	}

	if len(r.Tags) > 0 {
		section(fmt.Sprintf("Tags (%d)", len(r.Tags)))
		keys := make([]string, 0, len(r.Tags))
		for k := range r.Tags {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			field(k, r.Tags[k])
		}
	}

	// Live problems only show once the
	// problems view has checked for them.
	var problems []model.Problem
	for _, p := range m.accountProblems(r.Account) {
		if p.Key == r.Key() {
			problems = append(problems, p)
		}
	}
	if len(problems) > 0 {
		model.SortProblems(problems)
		section(fmt.Sprintf("Problems (%d)", len(problems)))
		for _, p := range problems {
			mark, color := "! ", colAmber
			if p.Severity == model.SeverityCritical {
				mark, color = "✗ ", colRed
			}
			add(lipgloss.NewStyle().Foreground(color).Render(truncate(mark+p.Text, width)))
		}
	}

	var outN, inN int
	for _, l := range links {
		if l.incoming {
			inN++
		} else {
			outN++
		}
	}
	// Both headings always show, so every resource type reads the same.
	relations := func(title string, n int, incoming bool) {
		section(fmt.Sprintf("%s (%d)", title, n))
		if n == 0 {
			add(dimStyle.Render("none found"))
		}
		for i, l := range links {
			if l.incoming == incoming {
				lines = append(lines, detailLine{text: renderLink(l, width), link: i})
			}
		}
	}
	relations("Depends on", outN, false)
	relations("Used by", inN, true)
	return lines
}

// renderLink renders one relation as plain text; the caller styles the
// selected one.
func renderLink(l detailLink, width int) string {
	arrow := "→"
	if l.incoming {
		arrow = "←"
	}
	kind := fmt.Sprintf("%-15s", string(l.Kind))
	var target, where string
	if l.Resource != nil {
		target = l.Resource.Name
		where = l.Resource.Type + " · " + l.Resource.Account + " · " + l.Resource.Region
	} else {
		target = l.Ref
		where = "not scanned"
	}
	s := fmt.Sprintf(" %s %s %s  (%s)", arrow, kind, target, where)
	if l.Manual != nil {
		s += "  manual"
	}
	if l.Via != "" {
		s += "  via " + l.Via
	}
	return truncate(s, width)
}

// renderDetailView renders the full-height detail card for the selected
// resource, shown in place of the table. Relations are selectable: j/k
// moves between them and enter follows one, scrolling as needed.
func (m Model) renderDetailView(resources []model.Resource, width, height int) string {
	if m.cursor < 0 || m.cursor >= len(resources) {
		return dimStyle.Render(truncate("  no resource selected", width))
	}
	r := resources[m.cursor]
	links := m.detailLinks(r)
	lines := m.detailLines(r, links, width)

	hint := "esc back"
	if len(m.history) > 0 {
		hint = fmt.Sprintf("esc back (%d)", len(m.history))
	}
	hint = "a add relation   " + hint
	if m.selectedManualLink() != nil {
		hint = "d remove relation   " + hint
	}
	if provider.LogReaderFor(m.providers, r) != nil {
		hint = "o error logs   " + hint
	}
	if len(links) > 0 {
		hint = "↑/↓ relation   enter follow   " + hint
	} else {
		hint = "↑/↓ scroll   " + hint
	}
	bodyHeight := height - 2 // blank line + hint
	if bodyHeight < 1 {
		bodyHeight = 1
	}

	selected := -1
	if len(links) > 0 {
		cur := clampInt(m.linkCursor, 0, len(links)-1)
		for i, l := range lines {
			if l.link == cur {
				selected = i
			}
		}
	}

	offset := clampInt(m.detailScroll, 0, maxInt(0, len(lines)-bodyHeight))
	if selected >= 0 {
		if selected >= offset+bodyHeight {
			offset = selected - bodyHeight + 1
		}
		if selected < offset {
			offset = selected
		}
		// Show the title while the selection fits on the first page.
		if selected < bodyHeight {
			offset = 0
		}
	}

	end := minInt(len(lines), offset+bodyHeight)
	out := make([]string, 0, bodyHeight+2)
	for i := offset; i < end; i++ {
		l := lines[i]
		if i == selected {
			out = append(out, lipgloss.NewStyle().Foreground(colSky).Background(colBgCardHi).Bold(true).
				Width(width).Render(l.text))
			continue
		}
		if l.link >= 0 {
			out = append(out, linkStyle(links[l.link]).Render(l.text))
			continue
		}
		out = append(out, l.text)
	}
	if len(lines) > end {
		out = append(out, dimStyle.Render(fmt.Sprintf("  … %d more lines", len(lines)-end)))
	} else {
		out = append(out, "")
	}
	out = append(out, m.renderHint(hint, width))
	return strings.Join(out, "\n")
}

func linkStyle(l detailLink) lipgloss.Style {
	if l.Resource == nil {
		return dimStyle
	}
	return textStyle
}

// handleDetailKey handles navigation inside the detail view. It reports
// whether it consumed the key.
func (m Model) handleDetailKey(key string) (Model, bool) {
	r := m.selectedResource()
	if r == nil {
		return m, false
	}
	links := m.detailLinks(*r)
	switch key {
	case "up", "k":
		if len(links) > 0 {
			m.linkCursor = clampInt(m.linkCursor-1, 0, len(links)-1)
		} else if m.detailScroll > 0 {
			m.detailScroll--
		}
	case "down", "j":
		if len(links) > 0 {
			m.linkCursor = clampInt(m.linkCursor+1, 0, len(links)-1)
		} else {
			m.detailScroll++
		}
	case "pgdown", "ctrl+d":
		m.detailScroll += 10
	case "pgup", "ctrl+u":
		m.detailScroll = maxInt(0, m.detailScroll-10)
	case "enter":
		if len(links) == 0 {
			m.closeDetail()
			return m, true
		}
		l := links[clampInt(m.linkCursor, 0, len(links)-1)]
		if l.Resource == nil {
			return m, true // nothing scanned to go to
		}
		from := r.Key()
		history := append(append([]string(nil), m.history...), from)
		if m.jumpTo(l.Resource.Key()) {
			m.history = history
		}
	case "esc", "backspace":
		if n := len(m.history); n > 0 {
			prev := m.history[n-1]
			if prev == linksReturnKey {
				m.returnToLinksTab()
				return m, true
			}
			rest := m.history[:n-1]
			if m.jumpTo(prev) {
				m.history = rest
				return m, true
			}
		}
		m.closeDetail()
	default:
		return m, false
	}
	return m, true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
