package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func (m Model) View() string {
	if !m.ready {
		return "starting cloudlume...\n"
	}

	if m.isLoading() {
		return m.renderLoading()
	}

	header := m.renderHeader()
	footer := m.renderFooter()

	mainWidth, contentHeight := m.mainSize()
	sidebar := m.renderSidebar(contentHeight)
	main := m.renderMain(mainWidth, contentHeight)

	body := lipgloss.JoinHorizontal(lipgloss.Top, sidebar, " ", main)

	return pageStyle.Width(m.width).Render(strings.Join([]string{header, body, footer}, "\n"))
}

// mainSize is the content size of the main panel. The sidebar has the same
// height.
func (m Model) mainSize() (width, height int) {
	// Sidebar/main are cardStyle boxes: Width()/Height() set the content
	// box, and the border adds cardBorderSize on top of that in each
	// dimension. Both cards render at the same requested height, so the
	// on-screen row they occupy is (height + cardBorderSize) tall —
	// subtract that here so the two cards plus header/footer fit exactly
	// inside m.height, or the outer page wraps and corrupts the layout.
	height = m.height - lipgloss.Height(m.renderHeader()) - lipgloss.Height(m.renderFooter()) - cardBorderSize

	// Likewise for width: the sidebar renders at sidebarWidth+cardBorderSize
	// on screen, then a 1-column gap, then the main card at
	// width+cardBorderSize — all three must sum to m.width.
	width = m.width - (sidebarWidth + cardBorderSize) - 1 - cardBorderSize
	return maxInt(20, width), maxInt(5, height)
}
