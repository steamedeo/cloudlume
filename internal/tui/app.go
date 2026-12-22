package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/steamedeo/cloudlume/internal/links"
	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
	"github.com/steamedeo/cloudlume/internal/settings"
	"github.com/steamedeo/cloudlume/internal/usage"
)

// Version is the release shown in the footer and by `cloudlume version`.
const Version = "v0.11.1"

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

// overlayKind is a view drawn over the main panel that takes the keyboard
// until closed.
type overlayKind int

const (
	overlayNone        overlayKind = iota
	overlaySearch                  // global search across every account and category
	overlayChanges                 // what changed since each account's previous scan
	overlayIssues                  // services that could not be read
	overlayEntryPoints             // what can be reached from the internet
	overlayProblems                // what is wrong right now (see problems.go)
	overlayLogs                    // one resource's recent errors (see logs.go)
	overlayLogSearch               // errors in every function's logs (see logsearch.go)
	overlayLimit                   // asks before going over a daily limit (see usage.go)
	overlayLink                    // adding manual relations (see linkeditor.go)
)

// SnapshotStore persists each account scan and reports what changed
// since the previous one. store.SnapshotRepo implements it.
type SnapshotStore interface {
	Save(ctx context.Context, snap model.Snapshot) (*model.Diff, error)
}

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

	discovered []model.Account                 // every account found, hidden ones included
	accounts   []model.Account                 // the ones shown and scanned
	statuses   map[string]*model.AccountStatus // key: account.Name
	byAccount  map[string][]model.Resource     // key: account.Name
	issues     map[string][]string             // key: account.Name; services that failed in the last fetch
	notes      map[string][]string             // key: account.Name; parts of the scope skipped on purpose

	needsLogin map[string]bool // key: account.Name; its last fetch found the login expired
	loginErr   string          // why the last login attempt failed

	snapshots SnapshotStore             // nil: scans are not persisted
	cached    map[string]bool           // accounts whose data is still the startup snapshot
	pending   map[string]model.Snapshot // startup snapshots awaiting account discovery
	diffs     map[string]*model.Diff    // key: account.Name; changes in its latest scan
	marks     map[string]string         // resource key → "+" (new) or "~" (changed)

	known        map[string][]model.Problem // key: account.Name; problems seen in its latest scan
	diagnoses    map[string]diagnosis       // key: account.Name; its live checks
	diagnosisGen int

	linksRepo links.Repository // where manual relations are persisted
	manual    []model.Edge     // the saved manual relations

	// all is every account's resources in one slice and graph indexes it;
	// both are rebuilt whenever any account's resources or the manual
	// relations change.
	all   []model.Resource
	graph *model.Graph

	accountsDiscovered bool // accountsMsg has arrived (possibly with zero accounts)
	loadDone           bool // every account's first fetch has settled (ok or error)

	sidebarIndex int // 0 = All Accounts, 1..N = accounts (sorted), N+1 = Settings
	tabIndex     int
	cursor       int
	focus        focus
	detailOpen   bool     // whether the selected resource's detail view is showing
	detailScroll int      // first visible line of the detail view
	linkCursor   int      // selected relation in the detail view
	history      []string // resource keys to return to after following relations

	overlay       overlayKind
	overlayQuery  string
	overlayCursor int
	overlayItems  []listItem // rows of the changes/issues overlays
	linkEditor    linkEditor // state of overlayLink
	notice        notice     // outcome of the last relation change
	linksReturn   linksReturn
	logs          logsView       // state of overlayLogs
	logsGen       int            // which log read is current
	blocked       *blockedAction // what overlayLimit is asking about

	window time.Duration // how far back problems and logs go right now
	search logSearch     // state of overlayLogSearch

	usage *usage.Meter // counts the API calls the providers make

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
	// Snapshots persists every scan and diffs it against the previous
	// one. If nil, nothing is saved and no changes are reported.
	Snapshots SnapshotStore
	// Cached are the last saved snapshots, shown until live scans land.
	Cached []model.Snapshot
	// LinksRepo persists relations added by hand. If nil, adding or
	// deleting one reports an error.
	LinksRepo links.Repository
	// Links are the manual relations already saved in LinksRepo.
	Links []model.Edge
	// Usage counts the API calls the providers make. If nil, the counter
	// stays at zero and no limit is ever reached.
	Usage *usage.Meter
}

// New builds the initial model. Providers should already be configured
// with opts.Settings (see provider.ApplyRegions), since the first scan
// starts as soon as the program runs.
func New(opts Options) Model {
	m := Model{
		providers:    opts.Providers,
		settings:     opts.Settings,
		settingsRepo: opts.SettingsRepo,
		settingsPage: newSettingsPage(provider.AvailableRegions(opts.Providers), opts.Settings),
		statuses:     map[string]*model.AccountStatus{},
		byAccount:    map[string][]model.Resource{},
		issues:       map[string][]string{},
		notes:        map[string][]string{},
		needsLogin:   map[string]bool{},
		inFlight:     map[string]int{},
		snapshots:    opts.Snapshots,
		cached:       map[string]bool{},
		pending:      map[string]model.Snapshot{},
		diffs:        map[string]*model.Diff{},
		marks:        map[string]string{},
		known:        map[string][]model.Problem{},
		diagnoses:    map[string]diagnosis{},
		linksRepo:    opts.LinksRepo,
		manual:       opts.Links,
		usage:        opts.Usage,
	}
	m.window = opts.Settings.Normalized().LookBack
	if m.usage == nil {
		m.usage = usage.NewMeter(nil)
	}
	for _, snap := range opts.Cached {
		m.pending[snap.Account] = snap
	}
	return m
}

// Init discovers accounts, whose arrival triggers the one automatic scan,
// unless it is turned off in the settings.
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

// fetchTimeout bounds one account's whole scan: every service in every
// selected region.
const fetchTimeout = 2 * time.Minute

func fetchAccountCmd(providers []provider.Provider, snapshots SnapshotStore, account model.Account, gen int) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
		defer cancel()

		for _, p := range providers {
			if p.Name() != account.Provider {
				continue
			}
			res, err := p.FetchResources(ctx, account)
			msg := resourcesMsg{account: account, resources: res, err: err, fetchedAt: time.Now(), gen: gen}
			if snapshots != nil && (err == nil || model.IsPartial(err)) {
				msg.diff, msg.saveErr = snapshots.Save(ctx, model.Snapshot{
					Provider:  account.Provider,
					Account:   account.Name,
					Scope:     provider.ScopeOf(p, account),
					ScannedAt: msg.fetchedAt,
					Resources: res,
				})
			}
			return msg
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
		m.discovered = msg.accounts
		m.settingsPage.accounts = msg.accounts
		m.accountsDiscovered = true
		m.showAccounts()
		if len(m.accounts) == 0 {
			m.loadDone = true
		}
		m.applyCached()
		cmd := m.autoScan(m.accounts)
		if m.blocked != nil || m.settings.ManualScan {
			m.loadDone = true // there is no scan to wait for
		}
		return m, cmd

	case resourcesMsg:
		m.finishFetch(msg.account.Name, msg.gen)
		if msg.gen != m.scanGen {
			// Started before the scan scope changed. A newer fetch is in
			// flight, unless scanning is manual.
			m.markNotScanned()
			return m, nil
		}
		if !m.isShown(msg.account.Name) {
			return m, nil // hidden while it was being fetched
		}
		st := m.statuses[msg.account.Name]
		if st == nil {
			st = &model.AccountStatus{Account: msg.account}
			m.statuses[msg.account.Name] = st
		}
		name := msg.account.Name
		delete(m.needsLogin, name)
		var pe *model.PartialError
		switch {
		case msg.err != nil && !errors.As(msg.err, &pe):
			// The data shown, if any, is still that of an earlier scan.
			if st.LastRefresh.IsZero() {
				st.LastRefresh = msg.fetchedAt
			}
			m.needsLogin[name] = errors.Is(msg.err, provider.ErrLoginExpired) &&
				provider.LoginerFor(m.providers, msg.account) != nil
			st.Health = model.HealthDown
			st.Error = msg.err.Error()
			m.issues[name] = []string{msg.err.Error()}
			delete(m.notes, name)
		default:
			st.LastRefresh = msg.fetchedAt
			st.Health = model.HealthOK
			st.Error = ""
			delete(m.issues, name)
			delete(m.notes, name)
			if pe != nil {
				// Skipped regions are expected; only failures warn.
				if len(pe.Failures) > 0 {
					st.Health = model.HealthWarn
					st.Error = pe.Error()
					m.issues[name] = pe.Failures
				}
				if len(pe.Skipped) > 0 {
					m.notes[name] = pe.Skipped
				}
			}
			if msg.saveErr != nil {
				m.issues[name] = append(m.issues[name], "snapshot not saved: "+msg.saveErr.Error())
			}
			st.ResourceCount = len(msg.resources)
			m.byAccount[name] = msg.resources
			delete(m.cached, name)
			if msg.diff != nil {
				m.diffs[name] = msg.diff
			} else if msg.saveErr == nil {
				delete(m.diffs, name) // new baseline: nothing to compare with
			}
			m.rebuildIndex()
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

	case diagnosisMsg:
		m.applyDiagnosis(msg)
		return m, nil

	case logsMsg:
		m.applyLogs(msg)
		return m, nil

	case usageHistoryMsg:
		m.applyUsageHistory(msg)
		return m, nil

	case logSearchMsg:
		cmd := m.applyLogSearch(msg)
		return m, cmd

	case loginMsg:
		cmd := m.applyLogin(msg)
		return m, cmd

	case linksChangedMsg:
		return m.applyLinksChanged(msg), nil
	}
	return m, nil
}

// applySavedSettings handles the outcome of a settings save. On success
// the new scope applies right away: every account is rescanned when the
// regions changed, otherwise only accounts that were just turned on. With
// manual scanning it applies to the next refresh instead.
func (m Model) applySavedSettings(msg settingsSavedMsg) (Model, tea.Cmd) {
	p := &m.settingsPage
	p.saving = false
	if msg.err != nil {
		p.notice, p.noticeKind = "save failed: "+msg.err.Error(), noticeErr
		return m, nil
	}

	regionsChanged := !slices.Equal(m.settings.Normalized().Regions, msg.settings.Normalized().Regions)
	if msg.settings.LookBack != m.settings.LookBack {
		m.window = msg.settings.Normalized().LookBack
	}
	m.settings = msg.settings
	p.reset(m.settings)
	added := m.showAccounts()
	m.rebuildIndex()
	m.clampCursor()

	p.noticeKind = noticeOK
	if !regionsChanged {
		p.notice = "saved"
		if n := len(added); n > 0 {
			p.notice = fmt.Sprintf("saved · scanning %d %s", n, plural(n, "account", "accounts"))
		}
		cmd := m.autoScan(added)
		switch {
		case m.blocked != nil:
			p.notice = "saved"
		case m.settings.ManualScan && len(added) > 0:
			p.notice = "saved · press r to scan"
		}
		return m, cmd
	}

	provider.ApplyRegions(m.providers, m.settings.Regions)
	n := len(m.settings.Regions)
	p.notice = fmt.Sprintf("saved · rescanning %d %s", n, plural(n, "region", "regions"))
	m.scanGen++
	m.diagnoses = map[string]diagnosis{} // they covered the old regions
	cmd := m.autoScan(m.accounts)
	if m.blocked != nil || m.settings.ManualScan {
		p.notice = "saved · press r to rescan"
	}
	return m, cmd
}

// showAccounts applies the hidden accounts setting: it drops everything
// known about accounts that are now hidden, and returns the ones that were
// not shown before. The sidebar selection stays on the same row.
func (m *Model) showAccounts() []model.Account {
	onSettings, selected := m.onSettings(), m.selectedAccountName()

	m.accounts = nil
	var added []model.Account
	for _, a := range m.discovered {
		if slices.Contains(m.settings.HiddenAccounts, a.Name) {
			delete(m.statuses, a.Name)
			delete(m.byAccount, a.Name)
			delete(m.issues, a.Name)
			delete(m.notes, a.Name)
			delete(m.needsLogin, a.Name)
			delete(m.cached, a.Name)
			delete(m.diffs, a.Name)
			delete(m.diagnoses, a.Name)
			continue
		}
		m.accounts = append(m.accounts, a)
		if m.statuses[a.Name] == nil {
			m.statuses[a.Name] = &model.AccountStatus{Account: a, Health: model.HealthWarn}
			added = append(added, a)
		}
	}

	switch {
	case onSettings && m.loadDone:
		m.sidebarIndex = m.settingsIndex()
	default:
		m.sidebarIndex = 0
		for i, name := range m.sortedAccountNames() {
			if selected != "" && name == selected {
				m.sidebarIndex = i + 1
			}
		}
	}
	return added
}

func (m Model) isShown(account string) bool {
	return slices.ContainsFunc(m.accounts, func(a model.Account) bool { return a.Name == account })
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
	m.notice = notice{}
	if m.overlay != overlayNone {
		return m.handleOverlayKey(msg)
	}
	if m.filtering {
		return m.handleFilterKey(msg)
	}
	if m.detailOpen && m.focus == focusTable && !m.onSettings() {
		switch msg.String() {
		case "a":
			if r := m.selectedResource(); r != nil {
				m.openLinkEditor(*r)
			}
			return m, nil
		case "o":
			if r := m.selectedResource(); r != nil && provider.LogReaderFor(m.providers, *r) != nil {
				cmd := m.guard(false, func(m *Model, _ bool) tea.Cmd { return m.openLogs(*r) })
				return m, cmd
			}
			return m, nil
		case "d":
			if e := m.selectedManualLink(); e != nil {
				return m, deleteLinkCmd(m.linksRepo, *e)
			}
			return m, nil
		}
		if next, handled := m.handleDetailKey(msg.String()); handled {
			return next, nil
		}
	}
	switch msg.String() {
	case "f", "ctrl+f":
		m.closeDetail()
		m.openOverlay(overlaySearch)
		return m, nil
	case "c":
		m.openOverlay(overlayChanges)
		return m, nil
	case "e":
		m.openOverlay(overlayIssues)
		return m, nil
	case "p":
		m.openOverlay(overlayEntryPoints)
		return m, nil
	case "w":
		// openProblems mutates m, so it must run before m is returned.
		cmd := m.openProblems()
		return m, cmd
	}
	if m.onSettings() && (msg.Type == tea.KeyTab || msg.Type == tea.KeyShiftTab) {
		delta := 1
		if msg.Type == tea.KeyShiftTab {
			delta = -1
		}
		cmd := m.switchSettingsTab(delta)
		return m, cmd
	}
	if m.onSettings() && m.focus == focusTable {
		if next, cmd, handled := m.handleSettingsKey(msg); handled {
			return next, cmd
		}
	}
	if m.onLinksTab() && m.focus == focusTable && !m.onSettings() {
		if next, cmd, handled := m.handleLinksTabKey(msg.String()); handled {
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
				m.closeDetail()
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
				m.closeDetail()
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
		m.tabIndex = (m.tabIndex + 1) % len(tabLabels())
		m.cursor = 0
		m.closeDetail()
		m.filterQuery = ""
	case "shift+tab":
		m.tabIndex--
		if m.tabIndex < 0 {
			m.tabIndex = len(tabLabels()) - 1
		}
		m.cursor = 0
		m.closeDetail()
		m.filterQuery = ""
	case "0":
		m.tabIndex = linksTabIndex()
		m.cursor = 0
		m.closeDetail()
		m.filterQuery = ""
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		idx := int(msg.String()[0] - '1')
		if idx < len(model.AllCategories) {
			m.tabIndex = idx
			m.cursor = 0
			m.closeDetail()
			m.filterQuery = ""
		}
	case "enter":
		if m.focus == focusSidebar && m.onSettings() {
			m.focus = focusTable // open the settings area
		} else if m.detailOpen {
			m.closeDetail()
		} else if m.focus == focusTable && len(m.visibleResources()) > 0 {
			m.detailOpen = true
			m.detailScroll, m.linkCursor, m.history = 0, 0, nil
		}
	case "esc":
		if m.filterQuery != "" {
			m.filterQuery = ""
			m.cursor = 0
		} else {
			m.closeDetail()
		}
	case "/":
		if !m.detailOpen && m.focus == focusTable && !m.onSettings() {
			m.filtering = true
		}
	case "r":
		// scan mutates m, so it must run before m is returned.
		cmd := m.scan(m.accountsInView())
		return m, cmd
	case "s":
		cmd := m.startLogin()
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
// active category tab, sorted for stable display. The manual relations
// tab has none: see visibleLinks.
func (m Model) visibleResources() []model.Resource {
	if m.onLinksTab() {
		return nil
	}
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

// rowCount is how many rows the current tab lists.
func (m Model) rowCount() int {
	if m.onLinksTab() {
		return len(m.visibleLinks())
	}
	return len(m.visibleResources())
}

func (m *Model) clampCursor() {
	rows := m.rowCount()
	if m.cursor >= rows {
		m.cursor = rows - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}
