package tui

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"

	sessions "github.com/baum-ai/agentsessions/titles"

	"github.com/danhper/tmux-agents/internal/codexdaemon"
	"github.com/danhper/tmux-agents/internal/gitinfo"
	"github.com/danhper/tmux-agents/internal/proc"
	"github.com/danhper/tmux-agents/internal/remote"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/theme"
	"github.com/danhper/tmux-agents/internal/tmux"
	"github.com/danhper/tmux-agents/internal/update"
	"github.com/danhper/tmux-agents/internal/usage"
)

// StatusFilter filters displayed agent panes by operational state.
type StatusFilter int

const (
	FilterAll StatusFilter = iota
	FilterRunning
	FilterBackground
	FilterWaiting
	FilterIdle
	FilterError
)

func (f StatusFilter) String() string {
	switch f {
	case FilterRunning:
		return "running"
	case FilterBackground:
		return "background"
	case FilterWaiting:
		return "waiting"
	case FilterIdle:
		return "idle"
	case FilterError:
		return "error"
	default:
		return "all"
	}
}

func parseStatusFilter(s string) StatusFilter {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "running":
		return FilterRunning
	case "background":
		return FilterBackground
	case "waiting":
		return FilterWaiting
	case "idle":
		return FilterIdle
	case "error":
		return FilterError
	default:
		return FilterAll
	}
}

// Focus identifies which region currently receives navigation keys.
type Focus int

const (
	FocusPanes Focus = iota
	FocusFilter
	FocusBottom
)

// BottomTab selects between Activity, Git, and Usage panels.
type BottomTab int

const (
	TabActivity BottomTab = iota
	TabGit
	TabUsage
)

func parseBottomTabs(raw string) []BottomTab {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return []BottomTab{TabActivity, TabGit, TabUsage}
	}
	var out []BottomTab
	seen := map[BottomTab]bool{}
	for _, part := range strings.Split(raw, ",") {
		var tab BottomTab
		ok := true
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "activity", "act":
			tab = TabActivity
		case "git":
			tab = TabGit
		case "usage", "plan", "quota":
			tab = TabUsage
		default:
			ok = false
		}
		if ok && !seen[tab] {
			seen[tab] = true
			out = append(out, tab)
		}
	}
	if len(out) == 0 {
		return []BottomTab{TabActivity, TabGit, TabUsage}
	}
	return out
}

func parseBoolOption(raw string, defaultVal bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "true", "1", "yes":
		return true
	case "off", "false", "0", "no":
		return false
	default:
		return defaultVal
	}
}

// PopupMode tracks any active modal/dropdown overlay.
type PopupMode int

const (
	PopupNone PopupMode = iota
	PopupRepo
)

// PaneItem is the merged per-pane view rendered in the sidebar.
type PaneItem struct {
	Host         string // empty for local panes
	HostOffline  bool
	PaneID       string
	SessionName  string
	WindowID     string
	WindowName   string
	Active       bool
	PanePID      int
	Cwd          string
	RepoKey      string
	RepoName     string
	Branch       string
	IsWorktree   bool
	State        state.PaneState
	SessionTitle string
	Ports        []int
	Activity     []state.ActivityEntry
	Tasks        *state.TaskProgress
}

// RepoGroup holds panes belonging to the same git repository (main + worktrees).
type RepoGroup struct {
	Key   string
	Name  string
	Panes []PaneItem
}

type statusCountSummary struct {
	all, running, background, waiting, idle, err int
}

// Messages emitted by tickers, fsnotify, SIGUSR1, and background workers.
type (
	tickSpinnerMsg   struct{}
	tickRefreshMsg   struct{}
	tickSlowSweepMsg struct{}
	tickGitMsg       struct{}
	tickSessionsMsg  struct{}
	tickCodexMsg     struct{}
	tickUsageMsg     struct{}
	tickUpdateMsg    struct{}
	fsChangedMsg     struct{}
	sigUSR1Msg       struct{}

	refreshResultMsg struct {
		groups         []RepoGroup
		procSnap       *proc.Snapshot
		portsByPID     map[int][]int
		activePaneID   string
		activeWindowID string
		activePaneCwd  string
		sidebarFocused bool
		activeRemote   string // "host:pane" shown by the sidebar window (telepane)
	}
	gitResultMsg struct {
		dir     string
		status  gitinfo.Status
		repoKey string
		needPR  bool
	}
	gitPRResultMsg struct {
		dir    string
		branch string
		pr     *gitinfo.PRInfo
	}
	sessionsResultMsg struct {
		titles map[string]string
	}
	codexResultMsg struct {
		threads map[string]codexdaemon.Thread
	}
	usageResultMsg struct {
		snapshot usage.Snapshot
	}
	updateResultMsg struct {
		latestVersion string
	}
)

// Model implements tea.Model for the tmux-agents sidebar TUI.
type Model struct {
	Store           *state.Store
	Tmux            *tmux.Client
	Git             *gitinfo.Poller
	Sessions        *sessions.Scanner
	Usage           *usage.Poller
	Theme           theme.ColorTheme
	Icons           theme.StatusIcons
	Version         string
	SelfPaneID      string
	UpdateAvailable string
	UpdateChecker   func(context.Context) (string, error)
	Now             func() time.Time
	Location        *time.Location

	// RemoteDir is telepane's runtime directory ("" disables remote sessions).
	RemoteDir string
	// OpenRemote opens a remote pane through telepane (default: remote.Open).
	OpenRemote OpenRemoteFunc

	Width               int
	Height              int
	BottomHeight        int
	BottomTabs          []BottomTab
	ShowPermissionBadge bool

	Groups        []RepoGroup
	StatusFilter  StatusFilter
	RepoFilter    string
	Focus         Focus
	SelectedIdx   int
	PaneScroll    int
	BottomScroll  int
	SpinnerFrame  int
	Popup         PopupMode
	RepoPopupIdx  int
	GitStatus     gitinfo.Status
	UsageConfig   usage.Config
	UsageSnapshot usage.Snapshot

	tabByPane        map[string]BottomTab
	gitByDir         map[string]gitinfo.Status
	sessionTitles    map[string]string
	codexThreads     map[string]codexdaemon.Thread
	portsByPID       map[int][]int
	procSnap         *proc.Snapshot
	takeSnapshot     func(context.Context) (*proc.Snapshot, error)
	usageOpts        map[string]string
	usageLoaded      bool
	sidebarFocused   bool
	lastActivePaneID string
	activePaneID     string
	activeWindowID   string
	activePaneCwd    string
	hasRefreshed     bool

	remoteWatcher *remote.Watcher
	remotePanes   []remote.Pane
	activeRemote  string
	notice        string
	noticeSeq     int

	watcher     *state.Watcher
	sigCh       chan os.Signal
	lastClickAt time.Time

	// Hit-test geometry computed on render for mouse support.
	filterHits  []filterHit
	repoHitX1   int
	repoHitX2   int
	paneHits    []paneRowHit
	bottomHits  bottomTabHits
	popupBounds popupRect
}

// NewModel builds a Model wired for live execution inside tmux.
func NewModel(store *state.Store, tc *tmux.Client, selfPaneID, version string) *Model {
	opts := map[string]string{}
	if tc != nil {
		opts = tc.GlobalOptions(context.Background())
	}
	bottomH := 20
	if raw := strings.TrimSpace(opts[tmux.OptSidebarBottomHeight]); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			bottomH = n
		}
	}
	bottomTabs := parseBottomTabs(opts[tmux.OptSidebarBottomTabs])
	usageCfg := usage.LoadConfig(usage.LoadOptions{
		TmuxOptions: opts,
	})
	var usagePoller *usage.Poller
	if slices.Contains(bottomTabs, TabUsage) {
		usagePoller = usage.NewPoller(usageCfg.RefreshInterval, version)
	}
	remoteDir := ""
	if tmux.OptionEnabled(opts, tmux.OptSidebarRemote) {
		remoteDir = remote.Dir(os.Getenv)
	}
	m := &Model{
		Store:               store,
		Tmux:                tc,
		Git:                 gitinfo.NewPoller(),
		Sessions:            sessions.NewScanner(),
		Usage:               usagePoller,
		UsageConfig:         usageCfg,
		usageOpts:           opts,
		Theme:               theme.ColorsFromOptions(opts),
		Icons:               theme.IconsFromOptions(opts),
		Version:             version,
		SelfPaneID:          selfPaneID,
		Now:                 time.Now,
		Width:               32,
		Height:              30,
		BottomHeight:        bottomH,
		BottomTabs:          bottomTabs,
		ShowPermissionBadge: parseBoolOption(opts[tmux.OptSidebarPermissionBadge], false),
		StatusFilter:        parseStatusFilter(opts[tmux.OptSidebarFilter]),
		RepoFilter:          strings.TrimSpace(opts[tmux.OptSidebarRepoFilter]),
		Focus:               FocusPanes,
		SelectedIdx:         -1,
		tabByPane:           map[string]BottomTab{},
		gitByDir:            map[string]gitinfo.Status{},
		sessionTitles:       map[string]string{},
		codexThreads:        map[string]codexdaemon.Thread{},
		RemoteDir:           remoteDir,
	}
	if store != nil {
		if w, err := state.Watch(store); err == nil {
			m.watcher = w
		}
	}
	if !update.IsDevVersion(version) && strings.TrimSpace(os.Getenv("TMUX_AGENTS_NO_UPDATE_CHECK")) == "" {
		m.UpdateChecker = func(ctx context.Context) (string, error) {
			res, err := update.CheckCached(ctx, update.CheckOptions{
				CurrentVersion: version,
			})
			if err != nil {
				return "", err
			}
			return res.LatestVersion, nil
		}
	}
	return m
}

// Close releases background watcher and signal resources.
func (m *Model) Close() {
	if m.watcher != nil {
		_ = m.watcher.Close()
		m.watcher = nil
	}
	if m.remoteWatcher != nil {
		_ = m.remoteWatcher.Close()
		m.remoteWatcher = nil
	}
	if m.sigCh != nil {
		signal.Stop(m.sigCh)
		m.sigCh = nil
	}
	if m.Tmux != nil && m.SelfPaneID != "" {
		_ = m.Tmux.SetPaneOption(context.Background(), m.SelfPaneID, tmux.OptSidebarPID, "")
	}
}

func (m *Model) Init() tea.Cmd {
	if m.Tmux != nil && m.SelfPaneID != "" {
		_ = m.Tmux.SetPaneOption(context.Background(), m.SelfPaneID, tmux.OptSidebarPID, strconv.Itoa(os.Getpid()))
	}
	m.sigCh = make(chan os.Signal, 1)
	signal.Notify(m.sigCh, syscall.SIGUSR1)

	cmds := []tea.Cmd{
		m.cmdRefresh(true),
		m.cmdScanSessions(),
		m.cmdPollCodex(),
		m.cmdPollGit(),
		tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return tickSpinnerMsg{} }),
		tea.Tick(time.Second, func(time.Time) tea.Msg { return tickRefreshMsg{} }),
		tea.Tick(10*time.Second, func(time.Time) tea.Msg { return tickSlowSweepMsg{} }),
		tea.Tick(2*time.Second, func(time.Time) tea.Msg { return tickGitMsg{} }),
		tea.Tick(10*time.Second, func(time.Time) tea.Msg { return tickSessionsMsg{} }),
		tea.Tick(2*time.Second, func(time.Time) tea.Msg { return tickCodexMsg{} }),
		waitForSignal(m.sigCh),
	}
	if m.watcher != nil {
		cmds = append(cmds, waitForFS(m.watcher.Events()))
	}
	if cmd := m.ensureRemote(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if m.Usage != nil && m.hasBottomTab(TabUsage) {
		cmds = append(cmds,
			m.cmdPollUsage(false),
			tea.Tick(m.usageInterval(), func(time.Time) tea.Msg { return tickUsageMsg{} }),
		)
	}
	if m.UpdateChecker != nil {
		cmds = append(cmds,
			m.cmdCheckUpdate(),
			tea.Tick(update.DefaultCacheTTL, func(time.Time) tea.Msg { return tickUpdateMsg{} }),
		)
	}
	return tea.Batch(cmds...)
}

func waitForFS(ch <-chan struct{}) tea.Cmd {
	return func() tea.Msg {
		_, ok := <-ch
		if !ok {
			return nil
		}
		return fsChangedMsg{}
	}
}

func waitForSignal(ch <-chan os.Signal) tea.Cmd {
	return func() tea.Msg {
		_, ok := <-ch
		if !ok {
			return nil
		}
		return sigUSR1Msg{}
	}
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.Width = msg.Width
		m.Height = msg.Height
		return m, nil

	case tickSpinnerMsg:
		if m.hasRunningPane() {
			m.SpinnerFrame = (m.SpinnerFrame + 1) % len(spinnerPulse)
		}
		return m, tea.Tick(200*time.Millisecond, func(time.Time) tea.Msg { return tickSpinnerMsg{} })

	case tickRefreshMsg:
		return m, tea.Batch(
			m.cmdRefresh(false),
			tea.Tick(time.Second, func(time.Time) tea.Msg { return tickRefreshMsg{} }),
		)

	case tickSlowSweepMsg:
		return m, tea.Batch(
			m.cmdRefresh(true),
			m.ensureRemote(),
			tea.Tick(10*time.Second, func(time.Time) tea.Msg { return tickSlowSweepMsg{} }),
		)

	case fsChangedMsg:
		var cmds []tea.Cmd
		cmds = append(cmds, m.cmdRefresh(false))
		if m.watcher != nil {
			cmds = append(cmds, waitForFS(m.watcher.Events()))
		}
		return m, tea.Batch(cmds...)

	case remoteChangedMsg:
		cmds := []tea.Cmd{m.cmdLoadRemote()}
		if m.remoteWatcher != nil {
			cmds = append(cmds, waitForRemote(m.remoteWatcher.Events()))
		}
		return m, tea.Batch(cmds...)

	case remoteLoadedMsg:
		m.remotePanes = msg.panes
		return m, m.cmdRefresh(false)

	case remoteOpenMsg:
		return m, m.handleRemoteOpened(msg)

	case clearNoticeMsg:
		if msg.seq == m.noticeSeq {
			m.notice = ""
		}
		return m, nil

	case sigUSR1Msg:
		var cmds []tea.Cmd
		cmds = append(cmds, m.cmdRefresh(false))
		if m.sigCh != nil {
			cmds = append(cmds, waitForSignal(m.sigCh))
		}
		return m, tea.Batch(cmds...)

	case refreshResultMsg:
		prevPaneID := m.selectedPaneID()
		prevActivePaneID := m.activePaneID
		prevWindowID := m.activeWindowID
		m.Groups = msg.groups
		if msg.procSnap != nil {
			m.procSnap = msg.procSnap
		}
		if msg.portsByPID != nil {
			m.portsByPID = msg.portsByPID
		}
		m.sidebarFocused = msg.sidebarFocused
		m.activeRemote = msg.activeRemote
		if msg.activeWindowID != "" {
			m.activeWindowID = msg.activeWindowID
		}
		if msg.activePaneID != "" {
			m.activePaneID = msg.activePaneID
		}
		if msg.activePaneCwd != "" || msg.activePaneID != "" || msg.activeWindowID != "" {
			m.activePaneCwd = msg.activePaneCwd
		}
		m.applySessionTitles()
		if !msg.sidebarFocused && (msg.activePaneID != "" || msg.activeWindowID != "") {
			if msg.activePaneID != "" {
				m.lastActivePaneID = msg.activePaneID
			}
			if m.selectPaneByID(msg.activePaneID) {
				if msg.activePaneID != prevPaneID {
					m.BottomScroll = 0
				}
			} else if m.selectRemoteByTarget(msg.activeRemote) {
				if m.selectedPaneID() != prevPaneID {
					m.BottomScroll = 0
				}
			} else if msg.activeWindowID != "" && m.selectPaneInWindow(msg.activeWindowID, prevPaneID) {
				if m.selectedPaneID() != prevPaneID {
					m.BottomScroll = 0
				}
			} else {
				m.SelectedIdx = -1
				if prevPaneID != "" || msg.activePaneID != prevActivePaneID || msg.activeWindowID != prevWindowID {
					m.BottomScroll = 0
				}
			}
		} else if msg.sidebarFocused && m.SelectedIdx < 0 && !m.hasRefreshed {
			if !m.selectRemoteByTarget(msg.activeRemote) && msg.activeWindowID != "" {
				m.selectPaneInWindow(msg.activeWindowID, "")
			}
		} else {
			m.restoreSelection(prevPaneID)
		}
		m.hasRefreshed = true
		if _, hasPane := m.selectedPane(); !hasPane {
			key := m.noAgentTabKey()
			if _, chosen := m.tabByPane[key]; !chosen {
				if dir, ok := m.bottomGitDir(); ok && dir != "" {
					if st, cached := m.gitByDir[dir]; cached {
						m.resolveNoAgentDefaultTab(st)
					} else {
						return m, m.cmdPollGit()
					}
				}
			}
		}
		if m.ActiveTab() == TabGit {
			if dir, ok := m.bottomGitDir(); ok && dir != "" {
				if _, cached := m.gitByDir[dir]; !cached {
					return m, m.cmdPollGit()
				}
			}
		}
		return m, nil

	case tickGitMsg:
		var cmds []tea.Cmd
		if m.ActiveTab() == TabGit {
			cmds = append(cmds, m.cmdPollGit())
		}
		cmds = append(cmds, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return tickGitMsg{} }))
		return m, tea.Batch(cmds...)

	case gitResultMsg:
		if m.gitByDir == nil {
			m.gitByDir = map[string]gitinfo.Status{}
		}
		m.gitByDir[msg.dir] = msg.status
		if dir, ok := m.bottomGitDir(); ok && dir == msg.dir {
			m.GitStatus = msg.status
			m.resolveNoAgentDefaultTab(msg.status)
		}
		var cmds []tea.Cmd
		if msg.status.IsRepo && msg.needPR {
			cmds = append(cmds, m.cmdFetchPR(msg.dir, msg.repoKey, msg.status.Branch))
		}
		if m.ActiveTab() == TabUsage && m.Usage != nil && !m.usageLoaded {
			cmds = append(cmds, m.cmdPollUsage(false))
		}
		if len(cmds) > 0 {
			return m, tea.Batch(cmds...)
		}
		return m, nil

	case gitPRResultMsg:
		if st, ok := m.gitByDir[msg.dir]; ok && st.Branch == msg.branch {
			st.PR = msg.pr
			m.gitByDir[msg.dir] = st
			if dir, ok := m.bottomGitDir(); ok && dir == msg.dir {
				m.GitStatus = st
			}
		}
		return m, nil

	case tickSessionsMsg:
		return m, tea.Batch(
			m.cmdScanSessions(),
			tea.Tick(10*time.Second, func(time.Time) tea.Msg { return tickSessionsMsg{} }),
		)

	case sessionsResultMsg:
		m.sessionTitles = msg.titles
		m.applySessionTitles()
		return m, nil

	case tickCodexMsg:
		return m, tea.Batch(
			m.cmdPollCodex(),
			tea.Tick(2*time.Second, func(time.Time) tea.Msg { return tickCodexMsg{} }),
		)

	case tickUpdateMsg:
		if m.UpdateChecker == nil {
			return m, nil
		}
		return m, tea.Batch(
			m.cmdCheckUpdate(),
			tea.Tick(update.DefaultCacheTTL, func(time.Time) tea.Msg { return tickUpdateMsg{} }),
		)

	case updateResultMsg:
		if msg.latestVersion != "" && update.IsNewer(m.Version, msg.latestVersion) {
			m.UpdateAvailable = msg.latestVersion
		} else {
			m.UpdateAvailable = ""
		}
		return m, nil

	case codexResultMsg:
		m.codexThreads = msg.threads
		return m, m.cmdRefresh(false)

	case tickUsageMsg:
		if m.Usage == nil || !m.hasBottomTab(TabUsage) {
			return m, nil
		}
		return m, tea.Batch(
			m.cmdPollUsage(false),
			tea.Tick(m.usageInterval(), func(time.Time) tea.Msg { return tickUsageMsg{} }),
		)

	case usageResultMsg:
		m.UsageSnapshot = msg.snapshot
		m.usageLoaded = true
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.MouseClickMsg:
		return m.handleMouseClick(msg.Mouse())

	case tea.MouseWheelMsg:
		return m.handleMouseWheel(msg.Mouse())
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	m.sidebarFocused = true
	k := msg.String()
	if k == "ctrl+c" || k == "q" {
		return m, tea.Quit
	}

	if m.Popup == PopupRepo {
		opts := m.repoPopupOptions()
		switch k {
		case "esc":
			m.Popup = PopupNone
		case "j", "down", "ctrl+n":
			if len(opts) > 0 {
				m.RepoPopupIdx = (m.RepoPopupIdx + 1) % len(opts)
			}
		case "k", "up", "ctrl+p":
			if len(opts) > 0 {
				m.RepoPopupIdx = (m.RepoPopupIdx - 1 + len(opts)) % len(opts)
			}
		case "enter":
			if m.RepoPopupIdx >= 0 && m.RepoPopupIdx < len(opts) {
				if m.RepoPopupIdx == 0 {
					m.RepoFilter = ""
				} else {
					m.RepoFilter = opts[m.RepoPopupIdx]
				}
				m.SelectedIdx = 0
				m.PaneScroll = 0
				m.persistFilterOptions()
			}
			m.Popup = PopupNone
		}
		return m, nil
	}

	switch k {
	case "esc":
		m.Focus = FocusPanes
		return m, nil

	case "tab":
		m.StatusFilter = (m.StatusFilter + 1) % 6
		m.SelectedIdx = 0
		m.PaneScroll = 0
		m.persistFilterOptions()
		return m, nil

	case "shift+tab":
		m.cycleBottomTab(1)
		return m, m.cmdForActiveBottomTab()

	case "R":
		if m.ActiveTab() == TabUsage && m.Usage != nil {
			return m, m.cmdPollUsage(true)
		}
		return m, nil

	case "r":
		m.openRepoPopup()
		return m, nil

	case "/":
		if m.Tmux != nil {
			selfPaneID := m.SelfPaneID
			go func() {
				ctx := context.Background()
				bin := m.Tmux.GetGlobalOption(ctx, tmux.OptSidebarBin)
				if bin == "" {
					bin = "tmux-agents"
				}
				jumpCmd := fmt.Sprintf("%q jump", bin)
				if selfPaneID != "" {
					jumpCmd = fmt.Sprintf("%q jump --pane %q", bin, selfPaneID)
				}
				// tmux 3.6+ paints popups with a themed grey by default
				// (popup-style); the jump colours are chosen for the
				// terminal's own background, so use it. "terminal" is the
				// terminal's colour; "default" would inherit popup-style.
				_, _ = m.Tmux.Runner.Run(ctx, "display-popup", "-E", "-w", "70%", "-h", "55%", "-b", "rounded",
					"-s", "bg=terminal,fg=terminal", "-S", "bg=terminal,fg=colour240", jumpCmd)
			}()
		}
		return m, nil

	case "j", "down", "ctrl+n":
		switch m.Focus {
		case FocusFilter:
			m.Focus = FocusPanes
			if m.SelectedIdx < 0 && len(m.flatFilteredPanes()) > 0 {
				m.SelectedIdx = 0
				m.BottomScroll = 0
				if m.ActiveTab() == TabGit {
					return m, m.cmdPollGit()
				}
			}
		case FocusPanes:
			total := len(m.flatFilteredPanes())
			if total == 0 || m.SelectedIdx+1 >= total {
				if m.effectiveBottomHeight() > 0 {
					m.Focus = FocusBottom
				}
			} else {
				m.SelectedIdx++
				m.BottomScroll = 0
				if m.ActiveTab() == TabGit {
					return m, m.cmdPollGit()
				}
			}
		case FocusBottom:
			m.BottomScroll++
		}
		return m, nil

	case "k", "up", "ctrl+p":
		switch m.Focus {
		case FocusBottom:
			if m.BottomScroll > 0 {
				m.BottomScroll--
			} else {
				m.Focus = FocusPanes
			}
		case FocusPanes:
			if m.SelectedIdx > 0 {
				m.SelectedIdx--
				m.BottomScroll = 0
				if m.ActiveTab() == TabGit {
					return m, m.cmdPollGit()
				}
			} else {
				m.Focus = FocusFilter
			}
		}
		return m, nil

	case "h", "left":
		switch m.Focus {
		case FocusFilter:
			m.StatusFilter = (m.StatusFilter + 5) % 6
			m.SelectedIdx = 0
			m.PaneScroll = 0
			m.persistFilterOptions()
		case FocusBottom:
			m.cycleBottomTab(-1)
			return m, m.cmdForActiveBottomTab()
		}
		return m, nil

	case "l", "right":
		switch m.Focus {
		case FocusFilter:
			m.StatusFilter = (m.StatusFilter + 1) % 6
			m.SelectedIdx = 0
			m.PaneScroll = 0
			m.persistFilterOptions()
		case FocusBottom:
			m.cycleBottomTab(1)
			return m, m.cmdForActiveBottomTab()
		}
		return m, nil

	case "enter":
		if m.Focus == FocusPanes {
			if p, ok := m.selectedPane(); ok && p.IsRemote() {
				return m, m.openRemote(p)
			}
			if p, ok := m.selectedPane(); ok && m.Tmux != nil {
				m.lastActivePaneID = p.PaneID
				m.sidebarFocused = false
				_ = m.Tmux.FocusPaneWithOptions(context.Background(), tmux.FocusOptions{
					SessionName:  p.SessionName,
					WindowID:     p.WindowID,
					PaneID:       p.PaneID,
					SourcePaneID: m.SelfPaneID,
				})
				return m, m.cmdRefresh(false)
			}
		}
		return m, nil
	}
	return m, nil
}

func (m *Model) handleMouseClick(ev tea.Mouse) (tea.Model, tea.Cmd) {
	if ev.Button != tea.MouseLeft {
		return m, nil
	}
	m.sidebarFocused = true
	now := m.Now()

	// Popup click handling.
	if m.Popup == PopupRepo {
		b := m.popupBounds
		if ev.X >= b.xStart && ev.X < b.xEnd && ev.Y >= b.itemsYStart && ev.Y < b.yEnd-1 {
			idx := ev.Y - b.itemsYStart
			opts := m.repoPopupOptions()
			if idx >= 0 && idx < len(opts) {
				if idx == 0 {
					m.RepoFilter = ""
				} else {
					m.RepoFilter = opts[idx]
				}
				m.SelectedIdx = 0
				m.PaneScroll = 0
				m.persistFilterOptions()
			}
		}
		m.Popup = PopupNone
		return m, nil
	}

	// Row 0: status filter bar (150ms debounce).
	if ev.Y == 0 {
		if now.Sub(m.lastClickAt) < 150*time.Millisecond {
			return m, nil
		}
		m.lastClickAt = now
		for _, h := range m.filterHits {
			if ev.X >= h.xStart && ev.X < h.xEnd {
				m.StatusFilter = h.filter
				m.SelectedIdx = 0
				m.PaneScroll = 0
				m.persistFilterOptions()
				break
			}
		}
		return m, nil
	}

	// Row 1: repo filter dropdown.
	if ev.Y == 1 && ev.X >= m.repoHitX1 && ev.X < m.repoHitX2 {
		m.openRepoPopup()
		return m, nil
	}

	// Bottom tab header click.
	if m.effectiveBottomHeight() > 0 && ev.Y == m.bottomHits.y {
		if tab, ok := m.bottomHits.tabAt(ev.X); ok {
			m.setActiveTab(tab)
			m.Focus = FocusBottom
			return m, m.cmdForActiveBottomTab()
		}
	}

	// Pane rows: select + activate pane.
	for _, h := range m.paneHits {
		if ev.Y >= h.yStart && ev.Y < h.yEnd {
			m.SelectedIdx = h.paneIndex
			m.Focus = FocusPanes
			m.BottomScroll = 0
			var cmds []tea.Cmd
			if p, ok := m.selectedPane(); ok && p.IsRemote() {
				cmds = append(cmds, m.openRemote(p))
			} else if ok && m.Tmux != nil {
				m.lastActivePaneID = p.PaneID
				m.sidebarFocused = false
				_ = m.Tmux.FocusPaneWithOptions(context.Background(), tmux.FocusOptions{
					SessionName:  p.SessionName,
					WindowID:     p.WindowID,
					PaneID:       p.PaneID,
					SourcePaneID: m.SelfPaneID,
				})
				cmds = append(cmds, m.cmdRefresh(false))
			}
			if m.ActiveTab() == TabGit {
				cmds = append(cmds, m.cmdPollGit())
			}
			return m, tea.Batch(cmds...)
		}
	}
	return m, nil
}

func (m *Model) handleMouseWheel(ev tea.Mouse) (tea.Model, tea.Cmd) {
	updateH := m.updateBannerHeight()
	bottomH := m.effectiveBottomHeight()
	inBottom := bottomH > 0 && ev.Y >= m.Height-updateH-bottomH && ev.Y < m.Height-updateH

	switch ev.Button {
	case tea.MouseWheelUp:
		if inBottom {
			if m.BottomScroll > 0 {
				m.BottomScroll--
			}
		} else if m.PaneScroll > 0 {
			m.PaneScroll--
		}
	case tea.MouseWheelDown:
		if inBottom {
			m.BottomScroll++
		} else {
			m.PaneScroll++
		}
	}
	return m, nil
}

// RenderString renders the full TUI frame as a string (used by View and golden tests).
func (m *Model) RenderString() string {
	w := m.Width
	h := m.Height
	if w < 8 {
		w = 8
	}
	if h < 4 {
		h = 4
	}

	updateH := m.updateBannerHeight()
	bottomH := m.effectiveBottomHeight()
	topListH := h - 2 - updateH - bottomH
	if topListH < 1 {
		topListH = 1
		bottomH = max(0, h-2-updateH-topListH)
	}

	row0, fHits := m.renderFilterBar(w)
	m.filterHits = fHits

	row1, rx1, rx2 := m.renderRepoHeader(w)
	m.repoHitX1, m.repoHitX2 = rx1, rx2

	paneLines, pHits := m.renderPaneList(w, topListH)
	m.paneHits = pHits

	lines := make([]string, 0, h)
	lines = append(lines, row0, row1)
	lines = append(lines, paneLines...)

	if bottomH >= 3 {
		bottomLines, bHits := m.renderBottomPanel(w, bottomH, len(lines))
		m.bottomHits = bHits
		lines = append(lines, bottomLines...)
	}

	if updateH == 1 {
		lines = append(lines, m.renderUpdateBanner(w))
	}

	if m.Popup == PopupRepo {
		lines, m.popupBounds = m.overlayRepoPopup(lines, w)
	}

	return strings.Join(lines, "\n")
}

func (m *Model) View() tea.View {
	v := tea.NewView(m.RenderString())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m *Model) updateBannerHeight() int {
	if (m.UpdateAvailable != "" || m.notice != "") && m.Height >= 5 {
		return 1
	}
	return 0
}

func (m *Model) effectiveBottomHeight() int {
	updateH := m.updateBannerHeight()
	if m.BottomHeight <= 0 || m.Height < 8+updateH {
		return 0
	}
	maxBottom := m.Height - 4 - updateH
	if maxBottom < 3 {
		return 0
	}
	return min(m.BottomHeight, maxBottom)
}

func (m *Model) statusCounts() statusCountSummary {
	var c statusCountSummary
	for _, g := range m.Groups {
		if m.RepoFilter != "" && g.Name != m.RepoFilter {
			continue
		}
		for _, p := range g.Panes {
			c.all++
			switch p.State.Status {
			case state.StatusRunning:
				c.running++
			case state.StatusBackground:
				c.background++
			case state.StatusWaiting:
				c.waiting++
			case state.StatusIdle:
				c.idle++
			case state.StatusError:
				c.err++
			}
		}
	}
	return c
}

func (m *Model) filteredGroups() []RepoGroup {
	var out []RepoGroup
	for _, g := range m.Groups {
		if m.RepoFilter != "" && g.Name != m.RepoFilter {
			continue
		}
		var kept []PaneItem
		for _, p := range g.Panes {
			if m.matchesStatus(p.State.Status) {
				kept = append(kept, p)
			}
		}
		if len(kept) > 0 {
			out = append(out, RepoGroup{Key: g.Key, Name: g.Name, Panes: kept})
		}
	}
	return out
}

func (m *Model) matchesStatus(st state.PaneStatus) bool {
	switch m.StatusFilter {
	case FilterAll:
		return true
	case FilterRunning:
		return st == state.StatusRunning
	case FilterBackground:
		return st == state.StatusBackground
	case FilterWaiting:
		return st == state.StatusWaiting
	case FilterIdle:
		return st == state.StatusIdle
	case FilterError:
		return st == state.StatusError
	default:
		return true
	}
}

func (m *Model) flatFilteredPanes() []PaneItem {
	var out []PaneItem
	for _, g := range m.filteredGroups() {
		out = append(out, g.Panes...)
	}
	return out
}

func (m *Model) selectedPane() (PaneItem, bool) {
	panes := m.flatFilteredPanes()
	if len(panes) == 0 || m.SelectedIdx < 0 {
		return PaneItem{}, false
	}
	if m.SelectedIdx >= len(panes) {
		m.SelectedIdx = len(panes) - 1
	}
	return panes[m.SelectedIdx], true
}

func (m *Model) selectedPaneID() string {
	if p, ok := m.selectedPane(); ok {
		return p.Key()
	}
	return ""
}

func (m *Model) selectedRepoName() string {
	if p, ok := m.selectedPane(); ok {
		return p.RepoName
	}
	return ""
}

func (m *Model) selectPaneByID(paneID string) bool {
	if paneID == "" {
		return false
	}
	for i, p := range m.flatFilteredPanes() {
		if !p.IsRemote() && p.PaneID == paneID {
			m.SelectedIdx = i
			return true
		}
	}
	return false
}

// selectRemoteByTarget selects the remote row shown by the current window ("host:pane").
func (m *Model) selectRemoteByTarget(target string) bool {
	if target == "" {
		return false
	}
	for i, p := range m.flatFilteredPanes() {
		if p.IsRemote() && p.Key() == target {
			m.SelectedIdx = i
			return true
		}
	}
	return false
}

func (m *Model) selectPaneInWindow(windowID, preferredPaneID string) bool {
	if windowID == "" {
		return false
	}
	panes := m.flatFilteredPanes()
	firstInWindow := -1
	for i, p := range panes {
		if p.WindowID != windowID {
			continue
		}
		if preferredPaneID != "" && p.Key() == preferredPaneID {
			m.SelectedIdx = i
			return true
		}
		if firstInWindow < 0 {
			firstInWindow = i
		}
	}
	if firstInWindow >= 0 {
		m.SelectedIdx = firstInWindow
		return true
	}
	return false
}

func (m *Model) restoreSelection(prevPaneID string) {
	panes := m.flatFilteredPanes()
	if len(panes) == 0 {
		m.SelectedIdx = -1
		return
	}
	if m.SelectedIdx < 0 {
		return
	}
	if prevPaneID != "" {
		for i, p := range panes {
			if p.Key() == prevPaneID {
				m.SelectedIdx = i
				return
			}
		}
	}
	if m.SelectedIdx >= len(panes) {
		m.SelectedIdx = len(panes) - 1
	}
}

func (m *Model) noAgentTabKey() string {
	if m.activeWindowID != "" {
		return "noagent:" + m.activeWindowID
	}
	if m.activePaneID != "" {
		return "noagent:" + m.activePaneID
	}
	return "noagent:"
}

func (m *Model) bottomGitDir() (string, bool) {
	if p, ok := m.selectedPane(); ok {
		if p.IsRemote() {
			return "", false // git state of another machine is not available locally
		}
		return p.Cwd, true
	}
	if m.activePaneCwd != "" || m.activePaneID != "" || m.activeWindowID != "" {
		return m.activePaneCwd, true
	}
	return "", false
}

func (m *Model) visibleBottomTabs() []BottomTab {
	if len(m.BottomTabs) == 0 {
		return []BottomTab{TabActivity, TabGit, TabUsage}
	}
	return m.BottomTabs
}

func (m *Model) hasBottomTab(tab BottomTab) bool {
	return slices.Contains(m.visibleBottomTabs(), tab)
}

func isGitDirty(st gitinfo.Status) bool {
	return st.IsRepo && (st.FilesCount > 0 ||
		st.Insertions > 0 ||
		st.Deletions > 0 ||
		len(st.Staged) > 0 ||
		len(st.Unstaged) > 0 ||
		len(st.Untracked) > 0)
}

func (m *Model) resolveNoAgentDefaultTab(st gitinfo.Status) {
	if _, ok := m.selectedPane(); ok {
		return
	}
	key := m.noAgentTabKey()
	if m.tabByPane == nil {
		m.tabByPane = map[string]BottomTab{}
	}
	if _, exists := m.tabByPane[key]; exists {
		return
	}
	if !isGitDirty(st) && m.hasBottomTab(TabUsage) {
		m.tabByPane[key] = TabUsage
		return
	}
	if m.hasBottomTab(TabGit) {
		m.tabByPane[key] = TabGit
		return
	}
	m.tabByPane[key] = m.visibleBottomTabs()[0]
}

func (m *Model) defaultBottomTab(hasAgent bool) BottomTab {
	tabs := m.visibleBottomTabs()
	if hasAgent {
		if slices.Contains(tabs, TabActivity) {
			return TabActivity
		}
		if slices.Contains(tabs, TabGit) {
			return TabGit
		}
		return tabs[0]
	}
	if st, loaded := m.currentGitStatus(); loaded && !isGitDirty(st) && slices.Contains(tabs, TabUsage) {
		return TabUsage
	}
	if slices.Contains(tabs, TabGit) {
		return TabGit
	}
	return tabs[0]
}

func (m *Model) ActiveTab() BottomTab {
	if p, ok := m.selectedPane(); ok {
		if tab, exists := m.tabByPane[p.Key()]; exists && m.hasBottomTab(tab) {
			return tab
		}
		return m.defaultBottomTab(p.State.Agent != state.AgentUnknown)
	}
	if tab, exists := m.tabByPane[m.noAgentTabKey()]; exists && m.hasBottomTab(tab) {
		return tab
	}
	return m.defaultBottomTab(false)
}

func (m *Model) setActiveTab(tab BottomTab) {
	if !m.hasBottomTab(tab) {
		return
	}
	if m.tabByPane == nil {
		m.tabByPane = map[string]BottomTab{}
	}
	if p, ok := m.selectedPane(); ok {
		m.tabByPane[p.Key()] = tab
		m.BottomScroll = 0
		return
	}
	m.tabByPane[m.noAgentTabKey()] = tab
	m.BottomScroll = 0
}

func (m *Model) cycleBottomTab(delta int) {
	tabs := m.visibleBottomTabs()
	if len(tabs) <= 1 {
		return
	}
	cur := m.ActiveTab()
	idx := 0
	for i, t := range tabs {
		if t == cur {
			idx = i
			break
		}
	}
	next := (idx + delta%len(tabs) + len(tabs)) % len(tabs)
	m.setActiveTab(tabs[next])
}

func (m *Model) cmdForActiveBottomTab() tea.Cmd {
	switch m.ActiveTab() {
	case TabGit:
		return m.cmdPollGit()
	case TabUsage:
		if m.Usage != nil && !m.usageLoaded {
			return m.cmdPollUsage(false)
		}
	}
	return nil
}

func (m *Model) usageInterval() time.Duration {
	if m.UsageConfig.RefreshInterval >= usage.MinRefreshInterval {
		return m.UsageConfig.RefreshInterval
	}
	return usage.DefaultRefreshInterval
}

func (m *Model) cmdPollUsage(force bool) tea.Cmd {
	poller := m.Usage
	if poller == nil {
		return nil
	}
	store := m.Store
	opts := m.usageOpts
	baseCfg := m.UsageConfig
	return func() tea.Msg {
		accounts := baseCfg.Accounts
		if store != nil || opts != nil {
			var extraClaude, extraCodex []string
			if store != nil {
				if all, err := store.ReadAllPanes(); err == nil {
					for _, ps := range all {
						if ps.ClaudeConfigDir != "" {
							extraClaude = append(extraClaude, ps.ClaudeConfigDir)
						}
						if ps.CodexHome != "" {
							extraCodex = append(extraCodex, ps.CodexHome)
						}
					}
				}
			}
			cfg := usage.LoadConfig(usage.LoadOptions{
				TmuxOptions:     opts,
				ExtraClaudeDirs: extraClaude,
				ExtraCodexDirs:  extraCodex,
			})
			accounts = cfg.Accounts
		}
		snap := poller.Fetch(context.Background(), accounts, force)
		return usageResultMsg{snapshot: snap}
	}
}

func (m *Model) openRepoPopup() {
	m.Popup = PopupRepo
	opts := m.repoPopupOptions()
	m.RepoPopupIdx = 0
	for i, name := range opts {
		if i > 0 && name == m.RepoFilter {
			m.RepoPopupIdx = i
			break
		}
	}
}

func (m *Model) repoPopupOptions() []string {
	opts := []string{"All"}
	for _, g := range m.Groups {
		opts = append(opts, g.Name)
	}
	return opts
}

func (m *Model) hasRunningPane() bool {
	for _, g := range m.Groups {
		for _, p := range g.Panes {
			if p.State.Status == state.StatusRunning {
				return true
			}
		}
	}
	return false
}

func (m *Model) applySessionTitles() {
	for gi := range m.Groups {
		for pi := range m.Groups[gi].Panes {
			p := &m.Groups[gi].Panes[pi]
			if p.State.SessionID == "" {
				continue
			}
			// Live Codex daemon thread name takes precedence over scanned titles.
			if th, ok := m.codexThreads[p.State.SessionID]; ok && th.Name != "" {
				p.SessionTitle = th.Name
				continue
			}
			if title := m.sessionTitles[p.State.SessionID]; title != "" {
				p.SessionTitle = title
			}
		}
	}
}

func (m *Model) persistFilterOptions() {
	if m.Tmux == nil {
		return
	}
	go func(sf, rf string) {
		ctx := context.Background()
		_ = m.Tmux.SetGlobalOption(ctx, tmux.OptSidebarFilter, sf)
		_ = m.Tmux.SetGlobalOption(ctx, tmux.OptSidebarRepoFilter, rf)
	}(m.StatusFilter.String(), m.RepoFilter)
}

func (m *Model) cmdRefresh(slowSweep bool) tea.Cmd {
	tc := m.Tmux
	store := m.Store
	codexThreads := m.codexThreads
	prevSnap := m.procSnap
	takeSnap := m.takeSnapshot
	prevPorts := m.portsByPID
	lastActiveID := m.lastActivePaneID
	selfPaneID := m.SelfPaneID
	remotePanes := m.remotePanes

	return func() tea.Msg {
		if tc == nil || store == nil {
			return nil
		}
		ctx := context.Background()
		livePanes, err := tc.ListPanes(ctx)
		if err != nil {
			return nil
		}
		stored, _ := store.ReadAllPanes()

		var selfPane *tmux.LivePane
		if selfPaneID != "" {
			for i := range livePanes {
				if livePanes[i].PaneID == selfPaneID {
					selfPane = &livePanes[i]
					break
				}
			}
		}

		anyAttached := false
		for _, lp := range livePanes {
			if lp.SessionAttached {
				anyAttached = true
				break
			}
		}
		isFocused := func(lp tmux.LivePane) bool {
			if anyAttached && !lp.SessionAttached {
				return false
			}
			return lp.WindowActive && lp.PaneActive
		}

		sidebarFocused := false
		activePaneID := ""
		activeWindowID := ""
		activePaneCwd := ""
		activeRemote := ""
		if selfPane != nil {
			activeWindowID = selfPane.WindowID
			sidebarFocused = selfPane.PaneActive && selfPane.WindowActive
			var fallbackID, fallbackCwd, fallbackRemote string
			var lastID, lastCwd, lastRemote string
			for _, lp := range livePanes {
				if lp.WindowID != selfPane.WindowID || lp.IsSidebar() || lp.Dead {
					continue
				}
				if lp.PaneActive {
					activePaneID = lp.PaneID
					activePaneCwd = lp.CurrentPath
					activeRemote = lp.TelepaneTarget
					break
				}
				if lp.PaneID == lastActiveID {
					lastID = lp.PaneID
					lastCwd = lp.CurrentPath
					lastRemote = lp.TelepaneTarget
				}
				if fallbackID == "" {
					fallbackID = lp.PaneID
					fallbackCwd = lp.CurrentPath
					fallbackRemote = lp.TelepaneTarget
				}
			}
			if activePaneID == "" {
				if lastID != "" {
					activePaneCwd = lastCwd
					activeRemote = lastRemote
					if !sidebarFocused {
						activePaneID = lastID
					}
				} else if fallbackID != "" {
					activePaneCwd = fallbackCwd
					activeRemote = fallbackRemote
					if !sidebarFocused {
						activePaneID = fallbackID
					}
				}
			}
		} else {
			for _, lp := range livePanes {
				if !isFocused(lp) {
					continue
				}
				activeWindowID = lp.WindowID
				if lp.IsSidebar() {
					sidebarFocused = true
				} else {
					activePaneID = lp.PaneID
					activePaneCwd = lp.CurrentPath
					activeRemote = lp.TelepaneTarget
				}
			}
			if sidebarFocused && activeWindowID != "" {
				var fallbackRemote string
				var matchedLast, sawFallback bool
				for _, lp := range livePanes {
					if lp.WindowID != activeWindowID || lp.IsSidebar() || lp.Dead {
						continue
					}
					if lp.PaneID == lastActiveID {
						activePaneCwd = lp.CurrentPath
						activeRemote = lp.TelepaneTarget
						matchedLast = true
						break
					}
					if !sawFallback {
						activePaneCwd = lp.CurrentPath
						fallbackRemote = lp.TelepaneTarget
						sawFallback = true
					}
				}
				if !matchedLast {
					activeRemote = fallbackRemote
				}
			}
		}

		snap := prevSnap
		portsByPID := prevPorts
		if slowSweep || snap == nil {
			if takeSnap == nil {
				takeSnap = proc.TakeSnapshot
			}
			if s, err := takeSnap(ctx); err == nil {
				snap = s
			}
			portsByPID = proc.ListeningPortsByPID(ctx)
		}

		liveIDs := make(map[string]bool, len(livePanes))
		repoMap := map[string]*RepoGroup{}

		for _, lp := range livePanes {
			liveIDs[lp.PaneID] = true
			if lp.IsSidebar() || lp.Dead {
				continue
			}

			ps := stored[lp.PaneID]
			if lp.IsTelepaneViewer() || (snap != nil && snap.HasClaudeRemoteControl(lp.PanePID)) {
				if ps != nil {
					_ = store.DeletePane(lp.PaneID)
				}
				continue
			}

			// Detect live agent from process tree when not yet registered by hooks,
			// or sweep non-Claude agents that returned to a plain shell.
			detectedAgent := state.AgentUnknown
			if snap != nil {
				detectedAgent = snap.DetectAgent(lp.PanePID)
			}

			// Codex daemon thread mapping (strictly via pane title UUID + live codex daemon client).
			if snap != nil && snap.HasCodexDaemonClient(lp.PanePID) && len(codexThreads) > 0 {
				if th, ok := codexdaemon.ThreadForTitle(lp.Title, codexThreads); ok {
					if updated, err := store.UpdatePane(lp.PaneID, func(p *state.PaneState) {
						if p.SessionID != "" && p.SessionID != th.ID {
							// Thread switched in this pane: reset transient fields & activity.
							p.Prompt = ""
							p.PromptSource = ""
							p.LatestResponse = ""
							p.StartedAt = 0
							p.Subagents = nil
							p.BgCmd = ""
							_ = store.ClearActivity(lp.PaneID)
						}
						p.Agent = state.AgentCodex
						p.CodexDaemon = true
						p.SessionID = th.ID
						p.Status = th.Status
						p.WaitReason = th.WaitReason
						p.Attention = th.Status == state.StatusWaiting || th.Status == state.StatusError
						if th.Cwd != "" {
							p.Cwd = th.Cwd
						}
						if p.Prompt == "" && th.Preview != "" {
							p.Prompt = strings.Join(strings.Fields(th.Preview), " ")
							p.PromptSource = "user"
						}
					}); err == nil && updated != nil {
						ps = updated
					}
				}
			}

			if ps == nil && detectedAgent == state.AgentUnknown {
				continue
			}

			// Sweep non-Claude agents whose pane fell back to a shell with no agent descendant.
			if ps != nil && ps.Agent != state.AgentClaude && detectedAgent == state.AgentUnknown && tmux.IsShellCommand(lp.CurrentCommand) {
				if slowSweep {
					_ = store.DeletePane(lp.PaneID)
					continue
				}
			}

			// If a fresh process snapshot shows a different highest-level agent than
			// stored state (e.g. a previous agent exited without SessionEnd or a stray
			// subprocess hook corrupted state), keep the highest live agent authoritative.
			if slowSweep && ps != nil && detectedAgent != state.AgentUnknown && ps.Agent != state.AgentUnknown && ps.Agent != detectedAgent {
				staleAgent := ps.Agent
				if updated, err := store.UpdatePane(lp.PaneID, func(p *state.PaneState) {
					if p.Agent != staleAgent {
						return
					}
					*p = state.PaneState{
						PaneID: lp.PaneID,
						Agent:  detectedAgent,
						Status: state.StatusIdle,
						Cwd:    lp.CurrentPath,
					}
					_ = store.ClearActivity(lp.PaneID)
				}); err == nil && updated != nil {
					ps = updated
				}
			}

			var paneState state.PaneState
			if ps != nil {
				paneState = *ps
			} else {
				paneState = state.PaneState{
					PaneID: lp.PaneID,
					Agent:  detectedAgent,
					Status: state.StatusIdle,
					Cwd:    lp.CurrentPath,
				}
			}
			if slowSweep && paneState.BgCmd != "" && snap != nil && !snap.HasBgCommand(lp.PanePID, paneState.BgCmd) {
				staleBgCmd := paneState.BgCmd
				if updated, err := store.UpdatePane(lp.PaneID, func(p *state.PaneState) {
					if p.BgCmd == staleBgCmd {
						p.BgCmd = ""
						if p.Status == state.StatusBackground {
							p.Status = state.StatusIdle
						}
					}
				}); err == nil && updated != nil {
					paneState = *updated
				}
			}
			if slowSweep && paneState.Agent == state.AgentClaude && len(paneState.Subagents) > 0 {
				reconcileClaudeSubagents(store, lp.PaneID, &paneState)
			}
			if paneState.Agent == state.AgentUnknown {
				paneState.Agent = detectedAgent
			}
			if paneState.PermissionMode == state.PermDefault && snap != nil {
				paneState.PermissionMode = snap.InferPermissionMode(lp.PanePID, paneState.Agent)
			}

			cwd := state.ResolveWorkspaceCwd(lp.CurrentPath, paneState.Cwd, paneState.WorkspacePaths)
			if cwd == "" {
				cwd = lp.CurrentPath
			}
			repoID := gitinfo.ProbeRepo(ctx, cwd)
			branch := repoID.Branch
			if paneState.Worktree != nil && paneState.Worktree.Branch != "" {
				branch = paneState.Worktree.Branch
			}
			isWT := repoID.IsWorktree || paneState.Worktree != nil

			var isActive bool
			if selfPane != nil {
				if sidebarFocused {
					isActive = lastActiveID != "" && lp.PaneID == lastActiveID && lp.WindowID == selfPane.WindowID
				} else {
					isActive = lp.PaneID == activePaneID
				}
			} else {
				isActive = isFocused(lp)
				if sidebarFocused && lastActiveID != "" {
					isActive = lp.PaneID == lastActiveID
				}
			}
			entries, _ := store.ReadActivity(lp.PaneID)
			item := PaneItem{
				PaneID:      lp.PaneID,
				SessionName: lp.SessionName,
				WindowID:    lp.WindowID,
				WindowName:  lp.WindowName,
				Active:      isActive,
				PanePID:     lp.PanePID,
				Cwd:         cwd,
				RepoKey:     repoID.GroupKey,
				RepoName:    repoID.GroupName,
				Branch:      branch,
				IsWorktree:  isWT,
				State:       paneState,
				Ports:       snap.PanePorts(lp.PanePID, portsByPID),
				Activity:    entries,
				Tasks:       state.ExtractTaskProgress(entries),
			}

			grp := repoMap[repoID.GroupKey]
			if grp == nil {
				grp = &RepoGroup{Key: repoID.GroupKey, Name: repoID.GroupName}
				repoMap[repoID.GroupKey] = grp
			}
			grp.Panes = append(grp.Panes, item)
		}

		if slowSweep {
			store.PruneDeadPanes(liveIDs)
		}

		groups := make([]RepoGroup, 0, len(repoMap))
		for _, g := range repoMap {
			groups = append(groups, *g)
		}
		slices.SortFunc(groups, func(a, b RepoGroup) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
		if len(remotePanes) > 0 {
			items := make([]PaneItem, 0, len(remotePanes))
			for _, rp := range remotePanes {
				items = append(items, remoteItem(rp, activeRemote != "" && rp.Target() == activeRemote))
			}
			groups = mergeRemote(groups, items)
		}
		return refreshResultMsg{
			activeRemote:   activeRemote,
			groups:         groups,
			procSnap:       snap,
			portsByPID:     portsByPID,
			activePaneID:   activePaneID,
			activeWindowID: activeWindowID,
			activePaneCwd:  activePaneCwd,
			sidebarFocused: sidebarFocused,
		}
	}
}

func (m *Model) cmdPollGit() tea.Cmd {
	dir, ok := m.bottomGitDir()
	if !ok || dir == "" || m.Git == nil {
		return nil
	}
	poller := m.Git
	return func() tea.Msg {
		st, repoKey, needPR := poller.FetchLocalStatus(context.Background(), dir)
		return gitResultMsg{dir: dir, status: st, repoKey: repoKey, needPR: needPR}
	}
}

func (m *Model) cmdFetchPR(dir, repoKey, branch string) tea.Cmd {
	if m.Git == nil || dir == "" || branch == "" {
		return nil
	}
	poller := m.Git
	return func() tea.Msg {
		pr := poller.FetchPR(context.Background(), dir, repoKey, branch)
		return gitPRResultMsg{dir: dir, branch: branch, pr: pr}
	}
}

func (m *Model) currentGitStatus() (gitinfo.Status, bool) {
	dir, ok := m.bottomGitDir()
	if !ok {
		return gitinfo.Status{}, false
	}
	if m.Git == nil {
		return m.GitStatus, true
	}
	if dir == "" {
		return gitinfo.Status{IsRepo: false}, true
	}
	if m.gitByDir != nil {
		if st, loaded := m.gitByDir[dir]; loaded {
			return st, true
		}
	}
	return gitinfo.Status{}, false
}

func (m *Model) cmdScanSessions() tea.Cmd {
	sc := m.Sessions
	store := m.Store
	if sc == nil {
		return nil
	}
	return func() tea.Msg {
		var extraClaude []string
		if store != nil {
			if all, err := store.ReadAllPanes(); err == nil {
				for _, ps := range all {
					if ps.ClaudeConfigDir != "" {
						extraClaude = append(extraClaude, ps.ClaudeConfigDir)
					}
				}
			}
		}
		titles := sc.Scan(sessions.Options{ExtraClaudeDirs: extraClaude})
		return sessionsResultMsg{titles: titles}
	}
}

func (m *Model) cmdPollCodex() tea.Cmd {
	ver := m.Version
	return func() tea.Msg {
		sock := codexdaemon.SocketPath(os.Getenv)
		if sock == "" {
			return nil
		}
		if _, err := os.Stat(sock); err != nil {
			return nil
		}
		ctx := context.Background()
		client, err := codexdaemon.Connect(ctx, sock, ver)
		if err != nil {
			return nil
		}
		defer func() { _ = client.Close() }()
		threads, err := client.Snapshot(ctx)
		if err != nil {
			return nil
		}
		return codexResultMsg{threads: threads}
	}
}

func (m *Model) cmdCheckUpdate() tea.Cmd {
	checker := m.UpdateChecker
	if checker == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		latest, err := checker(ctx)
		if err != nil || strings.TrimSpace(latest) == "" {
			return nil
		}
		return updateResultMsg{latestVersion: strings.TrimSpace(latest)}
	}
}
