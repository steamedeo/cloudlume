package tui

import (
	"context"
	"fmt"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
	"github.com/steamedeo/cloudlume/internal/settings"
)

const appVersion = "v0.2.0"

// sidebarAll is the pseudo-account name for the aggregated "all accounts"
// view, which is always the first sidebar row and the default selection —
// per the product requirement that resources from every account show up
// together, not behind a switcher.
const sidebarAll = "All Accounts"

// focus tracks which pane arrow keys act on.
type focus int

const (
	focusSidebar focus = iota
	focusTable
)

// Model is cloudlume's root Bubble Tea model.
type Model struct {
	providers []provider.Provider

	settings     settings.Settings   // last saved settings
	settingsRepo settings.Repository // where settings are persisted
	settingsPage settingsPage        // the settings area's editable draft

	// scanGen is bumped whenever the scan scope changes (a settings save),
	// so results of fetches started under the old scope are dropped
	// instead of overwriting fresher ones.
	scanGen int

	// inFlight maps each account with a fetch running to the scan
	// generation it was started under (see refresh.go).
	inFlight     map[string]int
	spinning     bool // the spinner tick loop is running
	spinnerIndex int

	accounts  []model.Account
	statuses  map[string]*model.AccountStatus // key: account.Name
	byAccount map[string][]model.Resource     // key: account.Name

	accountsDiscovered bool // accountsMsg has arrived (possibly with zero accounts)
	loadDone           bool // every account's first fetch has settled (ok or error)

	sidebarIndex int // 0 = All Accounts, 1..N = accounts (sorted), N+1 = Settings
	tabIndex     int
	cursor       int
	focus        focus
	detailOpen   bool // whether the selected resource's detail view is showing

	filtering   bool   // currently typing into the fuzzy-filter input
	filterQuery string // active fuzzy-filter query for the current tab

	width, height int
	ready         bool
}

// settledCount returns how many accounts have completed their first fetch
// (successfully or not), for the startup loading bar.
func (m Model) settledCount() int {
	settled := 0
	for _, st := range m.statuses {
		if !st.LastRefresh.IsZero() {
			settled++
		}
	}
	return settled
}

// Options configures a new Model.
type Options struct {
	// Providers are the registered cloud backends to scan.
	Providers []provider.Provider
	// Settings are the saved settings the providers were configured with.
	Settings settings.Settings
	// SettingsRepo persists edits made on the settings page. If nil, the
	// page still renders but saving reports an error.
	SettingsRepo settings.Repository
}

// New builds the initial model. Providers should already be configured
// with opts.Settings (see provider.ApplyRegions), since the first scan
// starts as soon as the program runs.
func New(opts Options) Model {
	return Model{
		providers:    opts.Providers,
		settings:     opts.Settings,
		settingsRepo: opts.SettingsRepo,
		settingsPage: newSettingsPage(provider.AvailableRegions(opts.Providers), opts.Settings),
		statuses:     map[string]*model.AccountStatus{},
		byAccount:    map[string][]model.Resource{},
		inFlight:     map[string]int{},
	}
}

// Init discovers accounts, whose arrival triggers the one automatic scan.
// After that, resources are only refetched on demand: the r key, or a
// settings save that changes the scan scope.
func (m Model) Init() tea.Cmd {
	return discoverAccountsCmd(m.providers)
}

// settingsIndex is the sidebar index of the Settings row, pinned after
// the last account.
func (m Model) settingsIndex() int {
	return len(m.accounts) + 1
}

// onSettings reports whether the Settings row is selected, i.e. the main
// panel shows the settings area instead of resources.
func (m Model) onSettings() bool {
	return m.sidebarIndex == m.settingsIndex()
}

func discoverAccountsCmd(providers []provider.Provider) tea.Cmd {
	return func() tea.Msg {
		ctx := context.Background()
		var accounts []model.Account
		for _, p := range providers {
			found, err := p.Accounts(ctx)
			if err != nil {
				continue
			}
			accounts = append(accounts, found...)
		}
		return accountsMsg{accounts: accounts}
	}
}

func fetchAccountCmd(providers []provider.Provider, account model.Account, gen int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()

		for _, p := range providers {
			if p.Name() != account.Provider {
				continue
			}
			res, err := p.FetchResources(ctx, account)
			return resourcesMsg{account: account, resources: res, err: err, fetchedAt: time.Now(), gen: gen}
		}
		return resourcesMsg{account: account, fetchedAt: time.Now(), gen: gen}
	}
}

func (m Model) sortedAccountNames() []string {
	names := make([]string, 0, len(m.accounts))
	for _, a := range m.accounts {
		names = append(names, a.Name)
	}
	sort.Strings(names)
	return names
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.ready = true
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case accountsMsg:
		m.accounts = msg.accounts
		m.accountsDiscovered = true
		if len(m.accounts) == 0 {
			m.loadDone = true
		}
		for _, a := range m.accounts {
			m.statuses[a.Name] = &model.AccountStatus{Account: a, Health: model.HealthWarn}
		}
		cmd := m.startFetchAll()
		return m, cmd

	case resourcesMsg:
		m.finishFetch(msg.account.Name, msg.gen)
		if msg.gen != m.scanGen {
			return m, nil // started before the scan scope changed; a newer fetch is in flight
		}
		st := m.statuses[msg.account.Name]
		if st == nil {
			st = &model.AccountStatus{Account: msg.account}
			m.statuses[msg.account.Name] = st
		}
		st.LastRefresh = msg.fetchedAt
		if msg.err != nil {
			st.Health = model.HealthDown
			st.Error = msg.err.Error()
		} else {
			st.Health = model.HealthOK
			st.Error = ""
			st.ResourceCount = len(msg.resources)
			m.byAccount[msg.account.Name] = msg.resources
		}
		if !m.loadDone && m.settledCount() >= len(m.accounts) {
			m.loadDone = true
		}
		m.clampCursor()
		return m, nil

	case spinnerTickMsg:
		return m.advanceSpinner()

	case settingsSavedMsg:
		return m.applySavedSettings(msg)
	}
	return m, nil
}

// applySavedSettings handles the outcome of a settings save. On success
// the new regions go to the providers and every account is rescanned
// right away, rather than at the next tick.
func (m Model) applySavedSettings(msg settingsSavedMsg) (Model, tea.Cmd) {
	p := &m.settingsPage
	p.saving = false
	if msg.err != nil {
		p.notice, p.noticeKind = "save failed: "+msg.err.Error(), noticeErr
		return m, nil
	}

	m.settings = msg.settings
	p.reset(m.settings)
	provider.ApplyRegions(m.providers, m.settings.Regions)

	n := len(m.settings.Regions)
	p.notice, p.noticeKind = fmt.Sprintf("saved · rescanning %d %s", n, plural(n, "region", "regions")), noticeOK

	m.scanGen++
	cmd := m.startFetchAll()
	return m, cmd
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyCtrlC {
		return m, tea.Quit
	}
	if m.filtering {
		return m.handleFilterKey(msg)
	}
	if m.onSettings() && m.focus == focusTable {
		if next, cmd, handled := m.handleSettingsKey(msg); handled {
			return next, cmd
		}
	}

	switch msg.String() {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "up", "k":
		if m.focus == focusSidebar {
			if m.sidebarIndex > 0 {
				m.sidebarIndex--
				m.cursor = 0
				m.detailOpen = false
				m.filterQuery = ""
			}
		} else if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.focus == focusSidebar {
			if m.sidebarIndex < m.settingsIndex() {
				m.sidebarIndex++
				m.cursor = 0
				m.detailOpen = false
				m.filterQuery = ""
			}
		} else {
			m.cursor++
			m.clampCursor()
		}
	case "left", "h":
		m.focus = focusSidebar
	case "right", "l":
		m.focus = focusTable
	case "tab":
		m.tabIndex = (m.tabIndex + 1) % len(model.AllCategories)
		m.cursor = 0
		m.detailOpen = false
		m.filterQuery = ""
	case "shift+tab":
		m.tabIndex--
		if m.tabIndex < 0 {
			m.tabIndex = len(model.AllCategories) - 1
		}
		m.cursor = 0
		m.detailOpen = false
		m.filterQuery = ""
	case "1", "2", "3", "4", "5":
		idx := int(msg.String()[0] - '1')
		if idx < len(model.AllCategories) {
			m.tabIndex = idx
			m.cursor = 0
			m.detailOpen = false
			m.filterQuery = ""
		}
	case "enter":
		if m.focus == focusSidebar && m.onSettings() {
			m.focus = focusTable // open the settings area
		} else if m.detailOpen {
			m.detailOpen = false
		} else if m.focus == focusTable && len(m.visibleResources()) > 0 {
			m.detailOpen = true
		}
	case "esc":
		if m.filterQuery != "" {
			m.filterQuery = ""
			m.cursor = 0
		} else {
			m.detailOpen = false
		}
	case "/":
		if !m.detailOpen && m.focus == focusTable && !m.onSettings() {
			m.filtering = true
		}
	case "r":
		// startFetchAll mutates m, so it must run before m is returned.
		cmd := m.startFetchAll()
		return m, cmd
	}
	return m, nil
}

// handleFilterKey handles input while the fuzzy-filter box is being typed
// into — every keystroke here is text for the query, not a navigation
// shortcut, so it's routed separately from handleKey's normal switch.
func (m Model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.filtering = false
		m.filterQuery = ""
		m.cursor = 0
	case tea.KeyEnter:
		m.filtering = false
	case tea.KeyBackspace:
		if len(m.filterQuery) > 0 {
			runes := []rune(m.filterQuery)
			m.filterQuery = string(runes[:len(runes)-1])
			m.cursor = 0
		}
	case tea.KeyRunes, tea.KeySpace:
		m.filterQuery += msg.String()
		m.cursor = 0
	}
	return m, nil
}

// selectedAccountName returns "" for the aggregated view (and the
// Settings row, which shows no resources), else the chosen account's name.
func (m Model) selectedAccountName() string {
	if m.sidebarIndex == 0 {
		return ""
	}
	names := m.sortedAccountNames()
	idx := m.sidebarIndex - 1
	if idx < 0 || idx >= len(names) {
		return ""
	}
	return names[idx]
}

// visibleResources returns resources for the current account selection and
// active category tab, sorted for stable display.
func (m Model) visibleResources() []model.Resource {
	category := model.AllCategories[m.tabIndex]
	selected := m.selectedAccountName()

	var out []model.Resource
	if selected == "" {
		for _, name := range m.sortedAccountNames() {
			for _, r := range m.byAccount[name] {
				if r.Category == category {
					out = append(out, r)
				}
			}
		}
	} else {
		for _, r := range m.byAccount[selected] {
			if r.Category == category {
				out = append(out, r)
			}
		}
	}

	if m.filterQuery != "" {
		// Relevance order matters more than the stable alpha sort while
		// actively searching.
		return filterResources(out, m.filterQuery)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Account != out[j].Account {
			return out[i].Account < out[j].Account
		}
		if out[i].Region != out[j].Region {
			return out[i].Region < out[j].Region
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (m *Model) clampCursor() {
	rows := len(m.visibleResources())
	if m.cursor >= rows {
		m.cursor = rows - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}
