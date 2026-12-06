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
// several regions triggers one rescan instead of one per keypress.
type settingsPage struct {
	regions []model.Region  // every selectable region, in display order
	draft   map[string]bool // region code -> selected

	cursor int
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
}

// draftSettings returns the draft as a Settings value.
func (p settingsPage) draftSettings() settings.Settings {
	var codes []string
	for _, r := range p.regions {
		if p.draft[r.Code] {
			codes = append(codes, r.Code)
		}
	}
	return settings.Settings{Regions: codes}.Normalized()
}

func (p settingsPage) dirty(saved settings.Settings) bool {
	return !p.draftSettings().Equal(saved)
}

func (p *settingsPage) moveCursor(delta int) {
	p.cursor += delta
	if p.cursor < 0 {
		p.cursor = 0
	}
	if p.cursor > len(p.regions)-1 {
		p.cursor = len(p.regions) - 1
	}
}

func (p *settingsPage) toggle() {
	if p.cursor < 0 || p.cursor >= len(p.regions) {
		return
	}
	code := p.regions[p.cursor].Code
	p.draft[code] = !p.draft[code]
	p.notice, p.noticeKind = "", noticeNone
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

	n := len(m.settingsPage.draftSettings().Regions)
	right := dimStyle.Render(fmt.Sprintf("%d of %d regions selected", n, len(m.settingsPage.regions)))

	gap := width - lipgloss.Width(title) - lipgloss.Width(right)
	if gap < 1 {
		return title
	}
	return title + textStyle.Render(strings.Repeat(" ", gap)) + right
}

// renderSettingsBody renders the settings sections below the header.
func (m Model) renderSettingsBody(width, height int) string {
	lines := []string{
		boldStyle.Render("Regions to scan"),
		dimStyle.Render(truncate("Resources are scanned only in the selected regions, for every account.", width)),
		dimStyle.Render(truncate("A per-profile regions override in cloudlume.yaml still takes precedence.", width)),
		"",
	}

	// Reserve one blank line and the status line under the list.
	listHeight := height - len(lines) - 2
	if listHeight < 1 {
		listHeight = 1
	}
	lines = append(lines, m.renderRegionList(width, listHeight)...)
	lines = append(lines, "", m.renderSettingsStatus(width))

	return strings.Join(lines, "\n")
}

// renderRegionList renders the checkbox list, scrolled so the cursor
// stays visible (same windowing as the resource table).
func (m Model) renderRegionList(width, height int) []string {
	p := m.settingsPage
	if len(p.regions) == 0 {
		return []string{dimStyle.Render("  no region-scoped providers registered")}
	}

	offset := 0
	if len(p.regions) > height && p.cursor >= height {
		offset = p.cursor - height + 1
	}
	end := offset + height
	if end > len(p.regions) {
		end = len(p.regions)
	}

	const codeWidth = 16
	focused := m.focus == focusTable
	var out []string
	for i := offset; i < end; i++ {
		r := p.regions[i]
		selected := p.draft[r.Code]
		atCursor := focused && i == p.cursor

		bg := colBgCard
		if atCursor {
			bg = colBgCardHi
		}
		base := lipgloss.NewStyle().Background(bg)

		box := base.Foreground(colDim).Render("[ ]")
		if selected {
			box = base.Foreground(colDim).Render("[") +
				base.Foreground(colSky).Bold(true).Render("x") +
				base.Foreground(colDim).Render("]")
		}

		codeColor := colDim
		if selected || atCursor {
			codeColor = colText
		}
		code := base.Foreground(codeColor).Bold(atCursor).Width(codeWidth).
			Render(truncate(r.Code, codeWidth))

		nameWidth := width - lipgloss.Width(box) - 1 - codeWidth
		name := base.Foreground(colDim).Render(truncate(r.Name, max(nameWidth, 0)))

		line := box + base.Render(" ") + code + name
		out = append(out, padLine(line, width, bg))
	}
	return out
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
			Render(truncate("unsaved changes · enter to save and rescan · esc to discard", width))
	case p.notice != "":
		return dimStyle.Render(truncate(p.notice, width))
	default:
		return dimStyle.Render(truncate("space to toggle a region · enter to save", width))
	}
}
