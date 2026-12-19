package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"

	"github.com/steamedeo/cloudlume/internal/model"
)

// listItem is one row of the changes or issues overlay. Rows with a key
// jump to that resource on enter.
type listItem struct {
	text   string
	color  lipgloss.Color
	key    string
	header bool
}

// searchHit is one global search result and why it matched.
type searchHit struct {
	r     *model.Resource
	field string // what matched, e.g. "name", "arn", "tag env=prod"
	score int
}

const searchLimit = 200

// searchResources matches query against every identifier of every
// resource — name, id, ARN, aliases (URLs, DNS names, IPs), tags and
// detail values — so an ARN from a log line, an IP or an endpoint finds
// its resource. Exact matches rank first, then substring matches by
// field, then fuzzy name matches.
func searchResources(all []model.Resource, query string) []searchHit {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var hits []searchHit
	matched := make([]bool, len(all))
	for i := range all {
		r := &all[i]
		if field, score := matchResource(r, q); score > 0 {
			hits = append(hits, searchHit{r: r, field: field, score: score})
			matched[i] = true
		}
	}

	names := make([]string, len(all))
	for i, r := range all {
		names[i] = r.Name
	}
	for _, fm := range fuzzy.Find(q, names) {
		if matched[fm.Index] {
			continue
		}
		score := 10 + fm.Score/10
		if score > 90 {
			score = 90
		}
		if score < 1 {
			score = 1
		}
		hits = append(hits, searchHit{r: &all[fm.Index], field: "name ~", score: score})
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].r.Name < hits[j].r.Name
	})
	if len(hits) > searchLimit {
		hits = hits[:searchLimit]
	}
	return hits
}

func matchResource(r *model.Resource, q string) (string, int) {
	lname, lid, larn := strings.ToLower(r.Name), strings.ToLower(r.ID), strings.ToLower(r.ARN)
	switch {
	case lname == q:
		return "name", 1000
	case lid == q:
		return "id", 990
	case larn == q:
		return "arn", 980
	}
	if i := strings.Index(lname, q); i >= 0 {
		return "name", 800 - minInt(i, 100)
	}
	if strings.Contains(lid, q) {
		return "id", 600
	}
	if strings.Contains(larn, q) {
		return "arn", 550
	}
	for _, a := range r.Aliases {
		if strings.Contains(strings.ToLower(a), q) {
			return "alias " + a, 500
		}
	}
	if strings.Contains(strings.ToLower(r.Exposure), q) {
		return "exposure", 450
	}
	for k, v := range r.Tags {
		if strings.Contains(strings.ToLower(k), q) || strings.Contains(strings.ToLower(v), q) {
			return "tag " + k + "=" + v, 400
		}
	}
	for _, d := range r.Details {
		if strings.Contains(strings.ToLower(d.Value), q) {
			return strings.ToLower(d.Label), 300
		}
	}
	return "", 0
}

func (m *Model) openOverlay(kind overlayKind) {
	m.overlay = kind
	m.overlayQuery = ""
	m.overlayCursor = 0
	m.focus = focusTable
	switch kind {
	case overlayChanges:
		m.overlayItems = m.changeItems()
	case overlayIssues:
		m.overlayItems = m.issueItems()
	case overlayEntryPoints:
		m.overlayItems = m.entryPointItems()
	default:
		m.overlayItems = nil
	}
}

func (m *Model) closeOverlay() {
	m.overlay = overlayNone
	m.overlayItems = nil
	m.overlayQuery = ""
	m.overlayCursor = 0
	m.linkEditor = linkEditor{}
	m.logs = logsView{}
	m.search = logSearch{}
}

// overlayRows is how many selectable rows the open overlay has.
func (m Model) overlayRows() int {
	if m.overlay == overlaySearch {
		return len(searchResources(m.all, m.overlayQuery))
	}
	return len(m.overlayItems)
}

func (m Model) handleOverlayKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.overlay == overlayLink {
		return m.handleLinkEditorKey(msg)
	}
	if m.overlay == overlayLogs {
		return m.handleLogsKey(msg)
	}
	if m.overlay == overlayLogSearch {
		return m.handleLogSearchKey(msg)
	}
	if m.overlay == overlayLimit {
		return m.handleLimitKey(msg)
	}
	switch msg.Type {
	case tea.KeyEsc:
		m.closeOverlay()
		return m, nil
	case tea.KeyUp:
		m.overlayCursor = maxInt(0, m.overlayCursor-1)
		return m, nil
	case tea.KeyDown:
		m.overlayCursor = clampInt(m.overlayCursor+1, 0, maxInt(0, m.overlayRows()-1))
		return m, nil
	case tea.KeyEnter:
		key := ""
		if m.overlay == overlaySearch {
			hits := searchResources(m.all, m.overlayQuery)
			if m.overlayCursor < len(hits) {
				key = hits[m.overlayCursor].r.Key()
			}
		} else if m.overlayCursor < len(m.overlayItems) {
			key = m.overlayItems[m.overlayCursor].key
		}
		if key != "" && m.jumpTo(key) {
			m.history = nil
			m.closeOverlay()
		}
		return m, nil
	}

	if m.overlay == overlaySearch {
		switch msg.Type {
		case tea.KeyBackspace:
			if r := []rune(m.overlayQuery); len(r) > 0 {
				m.overlayQuery = string(r[:len(r)-1])
				m.overlayCursor = 0
			}
		case tea.KeyRunes, tea.KeySpace:
			m.overlayQuery += msg.String()
			m.overlayCursor = 0
		}
		return m, nil
	}

	// List overlays: vim keys move, q closes.
	switch msg.String() {
	case "k":
		m.overlayCursor = maxInt(0, m.overlayCursor-1)
	case "j":
		m.overlayCursor = clampInt(m.overlayCursor+1, 0, maxInt(0, len(m.overlayItems)-1))
	case "r":
		if m.overlay == overlayProblems {
			cmd := m.startDiagnosis(true)
			return m, cmd
		}
	case "t":
		if m.overlay == overlayProblems {
			cmd := m.nextDiagnosisWindow()
			return m, cmd
		}
	case "o":
		if m.overlay == overlayProblems {
			cmd := m.guard(false, func(m *Model, over bool) tea.Cmd { return m.startLogSearch(over) })
			return m, cmd
		}
	case "e":
		// The problems view points here for what it could not check.
		wasProblems := m.overlay == overlayProblems
		m.closeOverlay()
		if wasProblems {
			m.openOverlay(overlayIssues)
		}
	case "q", "c", "p", "w":
		m.closeOverlay()
	}
	return m, nil
}

// changeItems lists every account's changes since its previous scan.
func (m Model) changeItems() []listItem {
	var items []listItem
	names := make([]string, 0, len(m.diffs))
	for n := range m.diffs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		d := m.diffs[name]
		if d.Empty() {
			continue
		}
		items = append(items, listItem{
			text:   fmt.Sprintf("%s · since %s", name, d.Since.Local().Format("Jan 2 15:04")),
			header: true,
		})
		for _, r := range d.Added {
			items = append(items, listItem{text: changeRow("+", r, "new"), color: colGreen, key: r.Key()})
		}
		for _, c := range d.Changed {
			items = append(items, listItem{
				text: changeRow("~", c.After, describeChange(c)), color: colAmber, key: c.After.Key(),
			})
		}
		for _, r := range d.Removed {
			items = append(items, listItem{text: changeRow("-", r, "gone"), color: colRed})
		}
	}
	return items
}

func changeRow(mark string, r model.Resource, what string) string {
	return fmt.Sprintf(" %s %-24s %-28s %s  %s", mark, r.Type, r.Name, r.Region, what)
}

func describeChange(c model.Change) string {
	if len(c.Fields) == 1 && c.Fields[0] == "Status" {
		return statusLabel(c.Before) + " → " + statusLabel(c.After)
	}
	s := strings.Join(c.Fields, ", ")
	if c.Before.Status != c.After.Status {
		s += " (" + statusLabel(c.Before) + " → " + statusLabel(c.After) + ")"
	}
	return s
}

// issueItems lists the services each account could not read.
func (m Model) issueItems() []listItem {
	var items []listItem
	for _, name := range m.sortedAccountNames() {
		is, notes := m.issues[name], m.notes[name]
		if len(is) == 0 && len(notes) == 0 {
			continue
		}
		items = append(items, listItem{text: name, header: true})
		for _, s := range is {
			items = append(items, listItem{text: "  " + strings.TrimPrefix(s, name+": "), color: colAmber})
		}
		for _, s := range notes {
			items = append(items, listItem{text: "  skipped " + s, color: colDim})
		}
	}
	return items
}

// overlayContentSize is the room an overlay has below its title and
// divider, given the main panel's size.
func overlayContentSize(width, height int) (int, int) {
	return width - cardPaddingX, maxInt(3, height-2)
}

// overlaySize is overlayContentSize for the current terminal.
func (m Model) overlaySize() (int, int) {
	return overlayContentSize(m.mainSize())
}

// renderOverlayMain draws the open overlay in the main panel.
func (m Model) renderOverlayMain(width, height int) string {
	innerWidth, contentHeight := overlayContentSize(width, height)

	var title, body string
	switch m.overlay {
	case overlaySearch:
		title = lipgloss.NewStyle().Background(colSky).Foreground(colBgPage).Bold(true).Width(innerWidth).
			Render(truncate(fmt.Sprintf(" Search all accounts: %s▏", m.overlayQuery), innerWidth))
		body = m.renderSearchResults(innerWidth, contentHeight)
	case overlayLimit:
		title, body = m.renderLimitPrompt(innerWidth)
	case overlayLogSearch:
		const label = "Errors in Lambda logs"
		title = boldStyle.Render(label) + dimStyle.Render(truncate(m.logSearchStatus(), maxInt(0, innerWidth-len(label))))
		body = m.renderListItems(innerWidth, contentHeight, m.logSearchEmpty())
	case overlayLogs:
		title, body = m.logsTitle(innerWidth), m.renderLogs(innerWidth, contentHeight)
	case overlayProblems:
		title = boldStyle.Render("Problems") +
			dimStyle.Render(truncate(m.problemsStatus(), maxInt(0, innerWidth-len("Problems"))))
		body = m.renderListItems(innerWidth, contentHeight, m.problemsEmpty())
	case overlayLink:
		title, body = m.renderLinkEditor(innerWidth, contentHeight)
	case overlayChanges:
		title = boldStyle.Render("Changes since previous scan") + dimStyle.Render(fmt.Sprintf("  %d", m.changeCount()))
		body = m.renderListItems(innerWidth, contentHeight, "no changes: every account matches its previous scan (or has none yet)")
	case overlayIssues:
		title = boldStyle.Render("Services that could not be read") + dimStyle.Render(fmt.Sprintf("  %d", m.issueCount("")))
		body = m.renderListItems(innerWidth, contentHeight, "no issues: every service was read")
	case overlayEntryPoints:
		scope := "all accounts"
		if a := m.selectedAccountName(); a != "" {
			scope = a
		}
		n := 0
		for _, it := range m.overlayItems {
			if !it.header {
				n++
			}
		}
		title = boldStyle.Render("Internet-facing entry points") + dimStyle.Render(fmt.Sprintf("  %d · %s", n, scope))
		body = m.renderListItems(innerWidth, contentHeight,
			"nothing internet-facing found (a scan saved by an older cloudlume has no exposure data: press r)")
	}

	out := title + "\n" + dimStyle.Render(strings.Repeat("─", innerWidth)) + "\n" + body
	return m.mainCard(clampLines(out, height), width, height)
}

func (m Model) renderSearchResults(width, height int) string {
	if strings.TrimSpace(m.overlayQuery) == "" {
		return dimStyle.Render(truncate("  name, id, ARN, URL, DNS name, IP, tag or detail value — across every account", width))
	}
	hits := searchResources(m.all, m.overlayQuery)
	if len(hits) == 0 {
		return dimStyle.Render(truncate(fmt.Sprintf("  nothing matches %q", m.overlayQuery), width))
	}

	return renderHits(hits, m.overlayCursor, width, height, nil)
}

// renderHits draws search results as a table. With marked set, rows are
// checkable and it reports which ones are.
func renderHits(hits []searchHit, cursor, width, height int, marked func(key string) bool) string {
	cols := []col{{"ACCOUNT", 14}, {"TYPE", 22}, {"NAME", 0}, {"MATCHED", 22}}
	fixed := 14 + 22 + 22 + len(cols)
	cols[2].width = maxInt(8, width-fixed)

	var b strings.Builder
	b.WriteString(renderRow(cols, []string{"ACCOUNT", "TYPE", "NAME", "MATCHED"}, boldStyle, false))
	rows := height - 1
	offset := 0
	if cursor >= rows {
		offset = cursor - rows + 1
	}
	for i := offset; i < len(hits) && i < offset+rows; i++ {
		h := hits[i]
		name := h.r.Name
		if marked != nil {
			box := "[ ] "
			if marked(h.r.Key()) {
				box = "[x] "
			}
			name = box + name
		}
		style := textStyle
		if i == cursor {
			style = lipgloss.NewStyle().Foreground(colText).Background(colBgCardHi).Bold(true)
		}
		b.WriteString("\n")
		b.WriteString(renderRow(cols, []string{h.r.Account, h.r.Type, name, h.field}, style, i == cursor))
	}
	return b.String()
}

func (m Model) renderListItems(width, height int, empty string) string {
	if len(m.overlayItems) == 0 {
		return dimStyle.Render(truncate("  "+empty, width))
	}
	offset := 0
	if m.overlayCursor >= height {
		offset = m.overlayCursor - height + 1
	}
	var lines []string
	for i := offset; i < len(m.overlayItems) && i < offset+height; i++ {
		it := m.overlayItems[i]
		text := ansi.Truncate(it.text, width, "…")
		switch {
		case i == m.overlayCursor:
			lines = append(lines, lipgloss.NewStyle().Foreground(colSky).Background(colBgCardHi).Bold(true).
				Width(width).Render(text))
		case it.header:
			lines = append(lines, boldStyle.Render(text))
		default:
			lines = append(lines, lipgloss.NewStyle().Foreground(it.color).Render(text))
		}
	}
	return strings.Join(lines, "\n")
}
