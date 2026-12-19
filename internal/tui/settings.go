package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/settings"
)

// settingsPage is the state of the settings area: an editable draft of
// the saved settings. Edits stay in the draft until saved, so toggling
// several entries triggers one rescan instead of one per keypress.
type settingsPage struct {
	accounts []model.Account // every discovered account, hidden ones included
	regions  []model.Region  // every selectable region, in display order
	draft    map[string]bool // region code -> selected
	hidden   map[string]bool // account name -> hidden; may name ones not discovered

	cursor int // index over accounts, then regions
	saving bool

	notice     string // last save outcome, shown on the status line
	noticeKind noticeKind
}

type noticeKind int

const (
	noticeNone noticeKind = iota
	noticeOK
	noticeErr
)

// newSettingsPage builds the page from the providers' region catalog and
// the currently saved settings. A saved region missing from the catalog
// (e.g. one AWS added after this build) is still listed, so it can be
// seen and deselected.
func newSettingsPage(catalog []model.Region, saved settings.Settings) settingsPage {
	regions := append([]model.Region(nil), catalog...)
	known := make(map[string]bool, len(regions))
	for _, r := range regions {
		known[r.Code] = true
	}
	for _, code := range saved.Regions {
		if !known[code] {
			regions = append(regions, model.Region{Code: code})
		}
	}

	p := settingsPage{regions: regions}
	p.reset(saved)
	return p
}

// reset discards draft edits, reloading the selection from saved.
func (p *settingsPage) reset(saved settings.Settings) {
	p.draft = make(map[string]bool, len(saved.Regions))
	for _, code := range saved.Regions {
		p.draft[code] = true
	}
	p.hidden = make(map[string]bool, len(saved.HiddenAccounts))
	for _, name := range saved.HiddenAccounts {
		p.hidden[name] = true
	}
}

// draftSettings returns the draft as a Settings value.
func (p settingsPage) draftSettings() settings.Settings {
	var codes []string
	for _, r := range p.regions {
		if p.draft[r.Code] {
			codes = append(codes, r.Code)
		}
	}
	var hidden []string
	for name, h := range p.hidden {
		if h {
			hidden = append(hidden, name)
		}
	}
	return settings.Settings{Regions: codes, HiddenAccounts: hidden}.Normalized()
}

func (p settingsPage) dirty(saved settings.Settings) bool {
	return !p.draftSettings().Equal(saved)
}

func (p *settingsPage) moveCursor(delta int) {
	p.cursor += delta
	p.cursor = clampInt(p.cursor, 0, maxInt(0, len(p.accounts)+len(p.regions)-1))
}

func (p *settingsPage) toggle() {
	if p.cursor < len(p.accounts) {
		name := p.accounts[p.cursor].Name
		p.hidden[name] = !p.hidden[name]
	} else if i := p.cursor - len(p.accounts); i < len(p.regions) {
		code := p.regions[i].Code
		p.draft[code] = !p.draft[code]
	}
	p.notice, p.noticeKind = "", noticeNone
}

// shownCount is how many discovered accounts the draft shows.
func (p settingsPage) shownCount() int {
	n := 0
	for _, a := range p.accounts {
		if !p.hidden[a.Name] {
			n++
		}
	}
	return n
}

// handleSettingsKey handles keys while the settings area has focus. It
// reports whether the key was consumed. Unconsumed keys (q, p, r, ←)
// fall through to the global bindings.
func (m Model) handleSettingsKey(msg tea.KeyMsg) (Model, tea.Cmd, bool) {
	p := &m.settingsPage
	switch msg.String() {
	case "up", "k":
		p.moveCursor(-1)
	case "down", "j":
		p.moveCursor(1)
	case "pgup":
		p.moveCursor(-10)
	case "pgdown":
		p.moveCursor(10)
	case " ", "x":
		if !p.saving {
			p.toggle()
		}
	case "esc":
		p.reset(m.settings)
		p.notice, p.noticeKind = "", noticeNone
	case "enter", "s":
		cmd := m.saveSettings() // mutates m; must run before m is returned
		return m, cmd, true
	default:
		return m, nil, false
	}
	return m, nil, true
}

// saveSettings validates the draft and starts persisting it. Applying the
// new regions and rescanning happen when settingsSavedMsg comes back, so
// the dashboard never scans with settings that failed to save.
func (m *Model) saveSettings() tea.Cmd {
	p := &m.settingsPage
	if p.saving {
		return nil
	}
	draft := p.draftSettings()
	if !p.dirty(m.settings) {
		p.notice, p.noticeKind = "no changes to save", noticeNone
		return nil
	}
	if err := draft.Validate(); err != nil {
		p.notice, p.noticeKind = err.Error(), noticeErr
		return nil
	}
	if len(p.accounts) > 0 && p.shownCount() == 0 {
		p.notice, p.noticeKind = "select at least one account to show", noticeErr
		return nil
	}
	p.saving = true
	p.notice, p.noticeKind = "saving...", noticeNone
	return saveSettingsCmd(m.settingsRepo, draft)
}

func saveSettingsCmd(repo settings.Repository, s settings.Settings) tea.Cmd {
	return func() tea.Msg {
		if repo == nil {
			return settingsSavedMsg{settings: s, err: errors.New("no settings database available")}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return settingsSavedMsg{settings: s, err: repo.Save(ctx, s)}
	}
}

// renderSettingsHeader replaces the category tabs while settings are open.
func (m Model) renderSettingsHeader(width int) string {
	title := pill("Settings", colSky, true)

	p := m.settingsPage
	right := dimStyle.Render(fmt.Sprintf("%d of %d accounts · %d of %d regions",
		p.shownCount(), len(p.accounts), len(p.draftSettings().Regions), len(p.regions)))

	gap := width - lipgloss.Width(title) - lipgloss.Width(right)
	if gap < 1 {
		return title
	}
	return title + textStyle.Render(strings.Repeat(" ", gap)) + right
}

// renderSettingsBody renders the settings sections below the header as one
// list, scrolled so the cursor stays visible.
func (m Model) renderSettingsBody(width, height int) string {
	p := m.settingsPage
	var lines []string
	cursorLine := 0
	section := func(title string, help ...string) {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, boldStyle.Render(title))
		for _, h := range help {
			lines = append(lines, dimStyle.Render(truncate(h, width)))
		}
		lines = append(lines, "")
	}
	row := func(index int, checked bool, name, note string, noteColor lipgloss.Color) {
		atCursor := m.focus == focusTable && index == p.cursor
		if index == p.cursor {
			cursorLine = len(lines)
		}
		lines = append(lines, checkboxRow(width, atCursor, checked, name, note, noteColor))
	}

	if len(p.accounts) > 0 {
		section("Accounts", "Accounts left out are neither shown nor scanned.")
		for i, a := range p.accounts {
			note, color := "", colDim
			if st := m.statuses[a.Name]; st != nil && st.Health == model.HealthDown {
				note, color = "could not be scanned", colRed
			} else if st != nil && !st.LastRefresh.IsZero() {
				note = fmt.Sprintf("%d %s", st.ResourceCount, plural(st.ResourceCount, "resource", "resources"))
			}
			row(i, !p.hidden[a.Name], a.Name, note, color)
		}
	}
	section("Regions to scan",
		"Resources are scanned only in the selected regions, for every account.",
		"A per-profile regions override in cloudlume.yaml still takes precedence.")
	for i, r := range p.regions {
		row(len(p.accounts)+i, p.draft[r.Code], r.Code, r.Name, colDim)
	}
	if len(p.regions) == 0 {
		lines = append(lines, dimStyle.Render("  no region-scoped providers registered"))
	}

	// Reserve one blank line and the status line under the list.
	listHeight := maxInt(1, height-2)
	offset := maxInt(0, cursorLine-listHeight+1)
	lines = lines[offset:minInt(len(lines), offset+listHeight)]
	return strings.Join(append(lines, "", m.renderSettingsStatus(width)), "\n")
}

// checkboxRow renders "[x] name  note", highlighted at the cursor.
func checkboxRow(width int, atCursor, checked bool, name, note string, noteColor lipgloss.Color) string {
	const nameWidth = 26
	bg := colBgCard
	if atCursor {
		bg = colBgCardHi
	}
	base := lipgloss.NewStyle().Background(bg)

	box := base.Foreground(colDim).Render("[ ]")
	if checked {
		box = base.Foreground(colDim).Render("[") +
			base.Foreground(colSky).Bold(true).Render("x") +
			base.Foreground(colDim).Render("]")
	}
	nameColor := colDim
	if checked || atCursor {
		nameColor = colText
	}
	w := minInt(nameWidth, maxInt(1, width-lipgloss.Width(box)-1))
	label := base.Foreground(nameColor).Bold(atCursor).Width(w).Render(truncate(name, w-1))
	noteWidth := width - lipgloss.Width(box) - 1 - w
	line := box + base.Render(" ") + label +
		base.Foreground(noteColor).Render(truncate(note, maxInt(0, noteWidth)))
	return padLine(line, width, bg)
}

func (m Model) renderSettingsStatus(width int) string {
	p := m.settingsPage
	switch {
	case p.notice != "" && p.noticeKind == noticeErr:
		return lipgloss.NewStyle().Foreground(colRed).Background(colBgCard).Render(truncate(p.notice, width))
	case p.notice != "" && p.noticeKind == noticeOK:
		return lipgloss.NewStyle().Foreground(colGreen).Background(colBgCard).Render(truncate(p.notice, width))
	case p.dirty(m.settings):
		return lipgloss.NewStyle().Foreground(colAmber).Background(colBgCard).
			Render(truncate("unsaved changes · enter to save · esc to discard", width))
	case p.notice != "":
		return dimStyle.Render(truncate(p.notice, width))
	default:
		return dimStyle.Render(truncate("space to toggle · enter to save", width))
	}
}
