package tui

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	sessions "github.com/baum-ai/agentsessions/titles"

	"github.com/danhper/tmux-agents/internal/codexdaemon"
	"github.com/danhper/tmux-agents/internal/gitinfo"
	"github.com/danhper/tmux-agents/internal/proc"
	"github.com/danhper/tmux-agents/internal/remote"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/theme"
	"github.com/danhper/tmux-agents/internal/tmux"
)

// JumpItem represents a single tmux pane candidate in the go-to-anything picker.
type JumpItem struct {
	Host        string // empty for local panes
	HostOffline bool
	PaneID      string
	SessionName string
	WindowID    string
	WindowName  string
	// WindowIndex and PaneIndex are the numbers tmux shows for the window and the
	// pane. They are only meaningful when Indexed is set.
	WindowIndex int
	PaneIndex   int
	Indexed     bool
	Active      bool
	Command     string
	Cwd         string
	RepoName    string
	Branch      string

	IsAgent        bool
	Agent          state.AgentType
	Status         state.PaneStatus
	Attention      bool
	Title          string
	Prompt         string
	PromptSource   string
	LatestResponse string
}

type scoredJumpItem struct {
	item  JumpItem
	score int
}

// LoadJumpItems collects all live non-sidebar tmux panes, enriching agent panes with
// persisted hook state, session titles, and repo/branch info. Agents are ordered first.
func LoadJumpItems(ctx context.Context, tc *tmux.Client, store *state.Store, sc *sessions.Scanner, codexThreads map[string]codexdaemon.Thread) ([]JumpItem, error) {
	if tc == nil {
		return nil, nil
	}
	livePanes, err := tc.ListPanes(ctx)
	if err != nil {
		return nil, err
	}

	var stored map[string]*state.PaneState
	if store != nil {
		stored, _ = store.ReadAllPanes()
	}

	// Run process snapshot and session title scan concurrently for snappy popup startup.
	var (
		snap   *proc.Snapshot
		titles map[string]string
		wg     sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		snap, _ = proc.TakeSnapshot(ctx)
	}()
	if sc != nil {
		var extraClaude []string
		for _, ps := range stored {
			if ps.ClaudeConfigDir != "" {
				extraClaude = append(extraClaude, ps.ClaudeConfigDir)
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			titles = sc.Scan(sessions.Options{ExtraClaudeDirs: extraClaude})
		}()
	}
	wg.Wait()

	anyAttached := false
	for _, lp := range livePanes {
		if lp.SessionAttached {
			anyAttached = true
			break
		}
	}

	// Collect candidate panes & unique working directories to probe git in parallel.
	type rawEntry struct {
		lp       tmux.LivePane
		ps       *state.PaneState
		detected state.AgentType
		cwd      string
	}
	var entries []rawEntry
	uniqueDirs := map[string]struct{}{}

	for _, lp := range livePanes {
		if lp.IsSidebar() || lp.Dead {
			continue
		}
		if snap != nil && snap.HasClaudeRemoteControl(lp.PanePID) {
			continue
		}
		ps := stored[lp.PaneID]
		detected := state.AgentUnknown
		if snap != nil {
			detected = snap.DetectAgent(lp.PanePID)
		}
		cwd := lp.CurrentPath
		if ps != nil {
			if resolved := state.ResolveWorkspaceCwd(lp.CurrentPath, ps.Cwd, ps.WorkspacePaths); resolved != "" {
				cwd = resolved
			}
		}
		if cwd != "" {
			uniqueDirs[cwd] = struct{}{}
		}
		entries = append(entries, rawEntry{lp: lp, ps: ps, detected: detected, cwd: cwd})
	}

	// Probe git repo/branch concurrently for all unique directories.
	repoByDir := make(map[string]gitinfo.RepoIdentity, len(uniqueDirs))
	var repoMu sync.Mutex
	var repoWG sync.WaitGroup
	for dir := range uniqueDirs {
		repoWG.Add(1)
		go func(d string) {
			defer repoWG.Done()
			id := gitinfo.ProbeRepo(ctx, d)
			repoMu.Lock()
			repoByDir[d] = id
			repoMu.Unlock()
		}(dir)
	}
	repoWG.Wait()

	items := make([]JumpItem, 0, len(entries))
	for _, e := range entries {
		lp := e.lp
		ps := e.ps
		agent := e.detected
		if ps != nil && ps.Agent != state.AgentUnknown {
			agent = ps.Agent
		}
		isAgent := agent != state.AgentUnknown

		repoID := repoByDir[e.cwd]
		repoName := repoID.GroupName
		if repoName == "" && e.cwd != "" {
			repoName = filepath.Base(e.cwd)
		}
		branch := repoID.Branch
		if ps != nil && ps.Worktree != nil && ps.Worktree.Branch != "" {
			branch = ps.Worktree.Branch
		}

		active := lp.WindowActive && lp.PaneActive
		if anyAttached && !lp.SessionAttached {
			active = false
		}

		item := JumpItem{
			PaneID:      lp.PaneID,
			SessionName: lp.SessionName,
			WindowID:    lp.WindowID,
			WindowName:  lp.WindowName,
			WindowIndex: lp.WindowIndex,
			PaneIndex:   lp.PaneIndex,
			Indexed:     lp.WindowIndex >= 0 && lp.PaneIndex >= 0,
			Active:      active,
			Command:     lp.CurrentCommand,
			Cwd:         e.cwd,
			RepoName:    repoName,
			Branch:      branch,
			IsAgent:     isAgent,
			Agent:       agent,
		}

		if isAgent {
			item.Status = state.StatusIdle
			if ps != nil {
				if ps.Status != state.StatusUnknown {
					item.Status = ps.Status
				}
				item.Attention = ps.Attention
				item.Prompt = ps.Prompt
				item.PromptSource = ps.PromptSource
				item.LatestResponse = ps.LatestResponse
				if ps.SessionID != "" {
					if th, ok := codexThreads[ps.SessionID]; ok && th.Name != "" {
						item.Title = th.Name
					} else if t := titles[ps.SessionID]; t != "" {
						item.Title = t
					}
				}
			}
			if item.Title == "" {
				item.Title = agent.Label()
			}
		} else {
			item.Title = nonAgentTitle(lp.Title, lp.WindowName, lp.CurrentCommand, lp.PaneID)
		}

		items = append(items, item)
	}

	SortJumpItems(items)
	return items, nil
}

// LoadRemoteJumpItems converts telepane-mirrored sessions of other machines into picker items.
func LoadRemoteJumpItems(panes []remote.Pane) []JumpItem {
	items := make([]JumpItem, 0, len(panes))
	for _, rp := range panes {
		it := remoteItem(rp, false)
		title := it.SessionTitle
		if title == "" {
			title = it.State.Agent.Label()
		}
		items = append(items, JumpItem{
			Host:           it.Host,
			HostOffline:    it.HostOffline,
			PaneID:         it.PaneID,
			SessionName:    it.SessionName,
			WindowName:     it.WindowName,
			WindowIndex:    rp.WindowIndex,
			PaneIndex:      rp.PaneIndex,
			Indexed:        true,
			Cwd:            it.Cwd,
			RepoName:       it.RepoName,
			Branch:         it.Branch,
			IsAgent:        true,
			Agent:          it.State.Agent,
			Status:         statusOrIdle(it.State.Status),
			Attention:      it.State.Attention,
			Title:          title,
			Prompt:         it.State.Prompt,
			PromptSource:   it.State.PromptSource,
			LatestResponse: it.State.LatestResponse,
		})
	}
	return items
}

// RemoteJumpItems returns the picker items for the other machines: their agent sessions,
// and their panes that run no agent unless @sidebar_jump_remote_panes is off in opts.
func RemoteJumpItems(agents []remote.Pane, others []remote.OtherPane, opts map[string]string) []JumpItem {
	items := LoadRemoteJumpItems(agents)
	if tmux.OptionEnabled(opts, tmux.OptSidebarJumpRemotePanes) {
		items = append(items, LoadRemoteOtherJumpItems(others)...)
	}
	return items
}

// LoadRemoteOtherJumpItems converts the other machines' panes that run no agent (shells
// and other programs) into picker items. There is no git information for them: the
// directory name stands in for the repository.
func LoadRemoteOtherJumpItems(panes []remote.OtherPane) []JumpItem {
	items := make([]JumpItem, 0, len(panes))
	for _, rp := range panes {
		repo := ""
		if rp.Cwd != "" {
			repo = filepath.Base(rp.Cwd)
		}
		items = append(items, JumpItem{
			Host:        rp.Host.Name,
			PaneID:      rp.PaneID,
			SessionName: rp.SessionName,
			WindowName:  rp.WindowName,
			WindowIndex: rp.WindowIndex,
			PaneIndex:   rp.PaneIndex,
			Indexed:     true,
			Command:     rp.Command,
			Cwd:         rp.Cwd,
			RepoName:    repo,
			Title:       nonAgentTitle(rp.Title, rp.WindowName, rp.Command, rp.PaneID),
		})
	}
	return items
}

func statusOrIdle(s state.PaneStatus) state.PaneStatus {
	if s == state.StatusUnknown {
		return state.StatusIdle
	}
	return s
}

// windowKey identifies the window an item is in, across machines.
func (it JumpItem) windowKey() string {
	return fmt.Sprintf("%s\x00%s\x00%d", it.Host, it.SessionName, it.WindowIndex)
}

// windowAddress is the session and window number as tmux writes them, such as "work:3",
// or just the session name when the window number is not known.
func (it JumpItem) windowAddress() string {
	if !it.Indexed {
		return it.SessionName
	}
	return fmt.Sprintf("%s:%d", it.SessionName, it.WindowIndex)
}

// Target returns "host:pane" for remote items, "" for local ones.
func (it JumpItem) Target() string {
	if it.Host == "" {
		return ""
	}
	return it.Host + ":" + it.PaneID
}

// nonAgentTitle names a pane that runs no agent by its window and command, falling
// back to the pane title and then the pane id.
func nonAgentTitle(title, win, cmd, paneID string) string {
	title = strings.TrimSpace(title)
	win = strings.TrimSpace(win)
	cmd = strings.TrimSpace(cmd)
	if win != "" && cmd != "" && win != cmd {
		return win + " (" + cmd + ")"
	}
	if win != "" {
		return win
	}
	if cmd != "" {
		return cmd
	}
	if title != "" {
		return title
	}
	return paneID
}

// SortJumpItems orders items with agents first (by status priority, repo, title),
// followed by non-agent panes: this machine's, then each other machine's, in tmux's own
// order of session, window and pane.
func SortJumpItems(items []JumpItem) {
	slices.SortStableFunc(items, func(a, b JumpItem) int {
		if a.IsAgent != b.IsAgent {
			if a.IsAgent {
				return -1
			}
			return 1
		}
		if a.IsAgent {
			pa := a.Status.Priority(a.Attention)
			pb := b.Status.Priority(b.Attention)
			if pa != pb {
				return pb - pa
			}
			if c := strings.Compare(strings.ToLower(a.RepoName), strings.ToLower(b.RepoName)); c != 0 {
				return c
			}
			return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		}
		// The empty host of local panes sorts before every host name.
		if c := strings.Compare(strings.ToLower(a.Host), strings.ToLower(b.Host)); c != 0 {
			return c
		}
		if c := strings.Compare(strings.ToLower(a.SessionName), strings.ToLower(b.SessionName)); c != 0 {
			return c
		}
		// Items without window numbers go last within a session, so that the order
		// stays consistent when both kinds are present.
		if a.Indexed != b.Indexed {
			if a.Indexed {
				return -1
			}
			return 1
		}
		if a.Indexed {
			if c := cmp.Compare(a.WindowIndex, b.WindowIndex); c != 0 {
				return c
			}
			return cmp.Compare(a.PaneIndex, b.PaneIndex)
		}
		if c := strings.Compare(strings.ToLower(a.RepoName), strings.ToLower(b.RepoName)); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})
}

// FilterJumpItems applies multi-token fuzzy matching over items, ranking agents ahead of
// equally matching non-agent panes.
func FilterJumpItems(items []JumpItem, query string) []JumpItem {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		out := make([]JumpItem, len(items))
		copy(out, items)
		return out
	}

	var scored []scoredJumpItem
	for _, it := range items {
		total := 0
		matchedAll := true
		for _, tok := range tokens {
			best := bestFieldScore(it, tok)
			if best < 0 {
				matchedAll = false
				break
			}
			total += best
		}
		if !matchedAll {
			continue
		}
		if it.IsAgent {
			total += 50
		}
		scored = append(scored, scoredJumpItem{item: it, score: total})
	}

	slices.SortStableFunc(scored, func(a, b scoredJumpItem) int {
		if a.score != b.score {
			return b.score - a.score
		}
		if a.item.IsAgent != b.item.IsAgent {
			if a.item.IsAgent {
				return -1
			}
			return 1
		}
		return 0
	})

	out := make([]JumpItem, len(scored))
	for i, s := range scored {
		out[i] = s.item
	}
	return out
}

func bestFieldScore(it JumpItem, token string) int {
	fields := []struct {
		text   string
		weight int
	}{
		{it.Title, 40},
		{it.RepoName, 35},
		{string(it.Agent), 30},
		{it.Branch, 25},
		{it.WindowName, 20},
		{it.Command, 20},
		{it.windowAddress(), 15},
		{it.Host, 20},
		{it.Prompt, 10},
	}
	best := -1
	for _, f := range fields {
		if f.text == "" {
			continue
		}
		if s, ok := fuzzyScore(strings.ToLower(f.text), token); ok {
			val := s + f.weight
			if val > best {
				best = val
			}
		}
	}
	return best
}

// fuzzyScore checks if pattern is a subsequence of text, rewarding contiguous runs,
// prefix matches, and word-boundary matches.
func fuzzyScore(text, pattern string) (int, bool) {
	if pattern == "" {
		return 0, true
	}
	if text == pattern {
		return 100, true
	}
	if strings.HasPrefix(text, pattern) {
		return 80, true
	}
	if idx := strings.Index(text, pattern); idx >= 0 {
		bonus := 55
		if idx > 0 && isWordBoundary(rune(text[idx-1])) {
			bonus += 15
		}
		return bonus - min(idx, 20), true
	}

	tRunes := []rune(text)
	ti := 0
	score := 0
	consec := 0
	for _, pr := range pattern {
		found := false
		for ti < len(tRunes) {
			if tRunes[ti] == pr {
				score += 10
				if ti == 0 || isWordBoundary(tRunes[ti-1]) {
					score += 12
				}
				if consec > 0 {
					score += 8
				}
				consec++
				ti++
				found = true
				break
			}
			consec = 0
			ti++
		}
		if !found {
			return 0, false
		}
	}
	return score, true
}

func isWordBoundary(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

const (
	// JumpScreenLines is how many rows of a pane's screen are requested; the preview
	// shows the last few of them that fit.
	JumpScreenLines = 12
	// jumpRemoteDelay is how long the selection must rest on a remote item before its
	// screen is requested, so that holding an arrow key does not start a request per row.
	jumpRemoteDelay = 120 * time.Millisecond
	// jumpScreenTimeout bounds one load.
	jumpScreenTimeout = 3 * time.Second
)

// ScreenLoader returns the rows a pane shows, as plain text. An error or an empty result
// leaves the preview as it is without a screen.
type ScreenLoader func(ctx context.Context, it JumpItem) ([]string, error)

// screenLoadedMsg delivers the result of a ScreenLoader call.
type screenLoadedMsg struct {
	key  string
	rows []string
	err  error
}

// screenDueMsg fires after jumpRemoteDelay: the load of a remote item may start if the
// selection is still on it.
type screenDueMsg struct{ key string }

// screenKey identifies an item's pane across machines. Item.Target is empty for local
// panes, so they get a key of their own.
func (it JumpItem) screenKey() string {
	if t := it.Target(); t != "" {
		return t
	}
	return "local:" + it.PaneID
}

// wantsScreen reports whether the preview has nothing but the screen to show for it.
func (it JumpItem) wantsScreen() bool {
	return it.PaneID != "" && it.Prompt == "" && it.LatestResponse == ""
}

// cleanScreenRows makes rows safe to print in the popup: no escape sequences, no control
// characters, no blank rows.
func cleanScreenRows(rows []string) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		r = strings.Map(func(c rune) rune {
			if c == '\t' {
				return ' '
			}
			if unicode.IsControl(c) {
				return -1
			}
			return c
		}, ansi.Strip(r))
		if strings.TrimSpace(r) == "" {
			continue
		}
		out = append(out, strings.TrimRight(r, " "))
	}
	return out
}

// JumpModel implements a standalone Bubble Tea v2 go-to-anything picker intended for
// `tmux display-popup -E`.
type JumpModel struct {
	Items    []JumpItem
	Filtered []JumpItem
	Query    string
	Selected int
	Scroll   int
	Chosen   *JumpItem

	Theme  theme.ColorTheme
	Icons  theme.StatusIcons
	Width  int
	Height int

	// ScreenLoader fetches a pane's screen for the preview of items that have no prompt
	// or response. Nil turns the feature off.
	ScreenLoader ScreenLoader

	// screens holds the loaded rows by screenKey; an entry with no rows records a load
	// that failed or found nothing, so it is not repeated.
	screens map[string][]string
	// loading holds the keys of the loads in flight.
	loading map[string]bool
	// lastKey is the key of the item the selection was on when Update last returned.
	lastKey string

	rowYStart int
	// sharedWindows holds the windows that more than one item lives in. Only their
	// rows need the pane number to be told apart.
	sharedWindows map[string]bool
}

// NewJumpModel initializes a JumpModel with preloaded items and theme options.
func NewJumpModel(items []JumpItem, opts map[string]string) *JumpModel {
	m := &JumpModel{
		Items:         items,
		Theme:         theme.ColorsFromOptions(opts),
		Icons:         theme.IconsFromOptions(opts),
		Width:         72,
		Height:        18,
		sharedWindows: map[string]bool{},
		screens:       map[string][]string{},
		loading:       map[string]bool{},
	}
	seen := map[string]bool{}
	for _, it := range items {
		if !it.Indexed {
			continue
		}
		key := it.windowKey()
		if seen[key] {
			m.sharedWindows[key] = true
		}
		seen[key] = true
	}
	m.refilter()
	return m
}

func (m *JumpModel) refilter() {
	m.Filtered = FilterJumpItems(m.Items, m.Query)
	if m.Selected >= len(m.Filtered) {
		m.Selected = max(0, len(m.Filtered)-1)
	}
	if m.Selected < 0 {
		m.Selected = 0
	}
	m.Scroll = 0
}

// Init loads the screen of the item selected when the popup opens.
func (m *JumpModel) Init() tea.Cmd { return m.screenCmd() }

// selectedItem returns the item the selection is on.
func (m *JumpModel) selectedItem() (JumpItem, bool) {
	if m.Selected < 0 || m.Selected >= len(m.Filtered) {
		return JumpItem{}, false
	}
	return m.Filtered[m.Selected], true
}

// screenCmd returns the command that loads the screen of the selected item, when the
// selection has just moved onto an item that needs one. Remote items wait first.
func (m *JumpModel) screenCmd() tea.Cmd {
	it, ok := m.selectedItem()
	if !ok {
		m.lastKey = ""
		return nil
	}
	key := it.screenKey()
	if key == m.lastKey {
		return nil
	}
	m.lastKey = key
	if m.ScreenLoader == nil || !it.wantsScreen() || m.hasScreen(key) {
		return nil
	}
	if it.Host == "" {
		return m.loadScreen(it)
	}
	return tea.Tick(jumpRemoteDelay, func(time.Time) tea.Msg { return screenDueMsg{key: key} })
}

func (m *JumpModel) hasScreen(key string) bool {
	_, done := m.screens[key]
	return done || m.loading[key]
}

// loadScreen starts the load off the UI goroutine.
func (m *JumpModel) loadScreen(it JumpItem) tea.Cmd {
	key := it.screenKey()
	loader := m.ScreenLoader
	m.loading[key] = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), jumpScreenTimeout)
		defer cancel()
		rows, err := loader(ctx, it)
		return screenLoadedMsg{key: key, rows: rows, err: err}
	}
}

func (m *JumpModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.update(msg)
	if cmd == nil {
		return model, m.screenCmd()
	}
	if next := m.screenCmd(); next != nil {
		cmd = tea.Batch(cmd, next)
	}
	return model, cmd
}

func (m *JumpModel) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case screenDueMsg:
		if it, ok := m.selectedItem(); ok && it.screenKey() == msg.key && it.wantsScreen() &&
			m.ScreenLoader != nil && !m.hasScreen(msg.key) {
			return m, m.loadScreen(it)
		}
		return m, nil

	case screenLoadedMsg:
		delete(m.loading, msg.key)
		// Failures are remembered too, as an empty screen.
		var rows []string
		if msg.err == nil {
			rows = cleanScreenRows(msg.rows)
		}
		m.screens[msg.key] = rows
		return m, nil

	case tea.WindowSizeMsg:
		m.Width = msg.Width
		m.Height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		k := msg.String()
		switch k {
		case "esc", "ctrl+c":
			m.Chosen = nil
			return m, tea.Quit
		case "enter":
			if len(m.Filtered) > 0 && m.Selected >= 0 && m.Selected < len(m.Filtered) {
				chosen := m.Filtered[m.Selected]
				m.Chosen = &chosen
			}
			return m, tea.Quit
		case "down", "ctrl+n", "ctrl+j", "tab":
			if len(m.Filtered) > 0 {
				m.Selected = (m.Selected + 1) % len(m.Filtered)
			}
			return m, nil
		case "up", "ctrl+p", "ctrl+k", "shift+tab":
			if len(m.Filtered) > 0 {
				m.Selected = (m.Selected - 1 + len(m.Filtered)) % len(m.Filtered)
			}
			return m, nil
		case "backspace":
			if len(m.Query) > 0 {
				r := []rune(m.Query)
				m.Query = string(r[:len(r)-1])
				m.Selected = 0
				m.refilter()
			}
			return m, nil
		case "ctrl+u":
			if m.Query != "" {
				m.Query = ""
				m.Selected = 0
				m.refilter()
			}
			return m, nil
		case "ctrl+w":
			if m.Query != "" {
				trimmed := strings.TrimRight(m.Query, " ")
				if idx := strings.LastIndexByte(trimmed, ' '); idx >= 0 {
					m.Query = trimmed[:idx+1]
				} else {
					m.Query = ""
				}
				m.Selected = 0
				m.refilter()
			}
			return m, nil
		default:
			if txt := msg.Key().Text; txt != "" {
				m.Query += txt
				m.Selected = 0
				m.refilter()
			}
			return m, nil
		}

	case tea.MouseClickMsg:
		ev := msg.Mouse()
		if ev.Button == tea.MouseLeft && ev.Y >= m.rowYStart {
			idx := m.Scroll + (ev.Y - m.rowYStart)
			if idx >= 0 && idx < len(m.Filtered) {
				chosen := m.Filtered[idx]
				m.Chosen = &chosen
				return m, tea.Quit
			}
		}
		return m, nil

	case tea.MouseWheelMsg:
		ev := msg.Mouse()
		if len(m.Filtered) == 0 {
			return m, nil
		}
		switch ev.Button {
		case tea.MouseWheelUp:
			if m.Selected > 0 {
				m.Selected--
			}
		case tea.MouseWheelDown:
			if m.Selected+1 < len(m.Filtered) {
				m.Selected++
			}
		}
		return m, nil
	}
	return m, nil
}

// RenderString renders the go-to-anything picker frame.
func (m *JumpModel) RenderString() string {
	w := max(m.Width, 24)
	h := max(m.Height, 6)

	// Row 0: prompt + count
	countStr := fmt.Sprintf("%d/%d", len(m.Filtered), len(m.Items))
	promptPrefix := lipgloss.NewStyle().Foreground(m.Theme.Accent).Bold(true).Render(" > ")
	cursor := lipgloss.NewStyle().Foreground(m.Theme.Accent).Render("█")
	availQuery := w - 4 - displayWidth(countStr) - 2
	qText := truncateWidth(m.Query, max(availQuery, 1))
	leftPrompt := promptPrefix + lipgloss.NewStyle().Foreground(m.Theme.TextActive).Render(qText) + cursor
	rightCount := lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(countStr + " ")
	gap := max(w-lipgloss.Width(leftPrompt)-lipgloss.Width(rightCount), 0)
	row0 := leftPrompt + strings.Repeat(" ", gap) + rightCount

	// Row 1: divider
	sep := lipgloss.NewStyle().Foreground(m.Theme.BorderInactive).Render(strings.Repeat("─", w))

	// Preview pane height scales with popup height so the list always stays roomy.
	previewLines := 1
	switch {
	case h >= 16:
		previewLines = 5
	case h >= 12:
		previewLines = 3
	case h >= 9:
		previewLines = 2
	}
	// Footer: divider + previewLines + key hints
	footerH := 1 + previewLines + 1
	listH := max(h-2-footerH, 1)
	m.rowYStart = 2

	if m.Selected < m.Scroll {
		m.Scroll = m.Selected
	}
	if m.Selected >= m.Scroll+listH {
		m.Scroll = m.Selected - listH + 1
	}
	if m.Scroll < 0 {
		m.Scroll = 0
	}

	lines := make([]string, 0, h)
	lines = append(lines, row0, sep)

	if len(m.Filtered) == 0 {
		lines = append(lines, centerMuted("No matching panes", w, m.Theme.TextInactive))
		for len(lines) < 2+listH {
			lines = append(lines, strings.Repeat(" ", w))
		}
	} else {
		for i := 0; i < listH; i++ {
			idx := m.Scroll + i
			if idx >= len(m.Filtered) {
				lines = append(lines, strings.Repeat(" ", w))
				continue
			}
			lines = append(lines, m.renderJumpRow(m.Filtered[idx], w, idx == m.Selected))
		}
	}

	// Footer: divider + multi-line preview + key hints
	lines = append(lines, sep)
	lines = append(lines, m.renderJumpPreview(w, previewLines)...)

	hints := " ↑↓/C-n/p move · Enter jump · Esc cancel"
	lines = append(lines, padRight(lipgloss.NewStyle().Foreground(m.Theme.BorderInactive).Render(truncateWidth(hints, w)), w))

	return strings.Join(lines, "\n")
}

func (m *JumpModel) renderJumpPreview(width, maxLines int) []string {
	out := make([]string, 0, maxLines)
	if len(m.Filtered) == 0 || m.Selected < 0 || m.Selected >= len(m.Filtered) {
		for len(out) < maxLines {
			out = append(out, strings.Repeat(" ", width))
		}
		return out
	}

	sel := m.Filtered[m.Selected]
	bodyW := max(width-2, 4)

	// When we have >= 2 preview lines, lead with a compact path/location line.
	if maxLines >= 2 && sel.Cwd != "" {
		loc := shortenHomePath(sel.Cwd)
		if sel.Branch != "" {
			loc += "  " + sel.Branch
		}
		out = append(out, padRight(" "+lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(truncateWidth(loc, bodyW)), width))
	}

	rem := maxLines - len(out)
	if rem > 0 {
		if sel.PromptSource == "response" && (sel.LatestResponse != "" || sel.Prompt != "") {
			text := sel.LatestResponse
			if text == "" {
				text = sel.Prompt
			}
			pal := mdPalette{
				base: lipgloss.NewStyle().Foreground(m.Theme.TextMuted),
				bold: m.Theme.TextActive,
				code: m.Theme.Branch,
				link: m.Theme.PRLink,
			}
			wrapped := wrapMarkdown(text, max(bodyW-2, 4), rem, pal)
			for i, wl := range wrapped {
				if i == 0 {
					styled := lipgloss.NewStyle().Foreground(m.Theme.ResponseArrow).Render("▷ ") + wl
					out = append(out, padRight(" "+styled, width))
				} else {
					out = append(out, padRight("   "+wl, width))
				}
			}
		} else if sel.Prompt != "" {
			for _, wl := range wrapText(sel.Prompt, bodyW, rem) {
				out = append(out, padRight(" "+lipgloss.NewStyle().Foreground(m.Theme.TextMuted).Render(wl), width))
			}
		} else if rows := m.screens[sel.screenKey()]; sel.wantsScreen() && len(rows) > 0 && (len(out) > 0 || sel.Cwd == "") {
			// Nothing tells this pane apart from its neighbours but its screen.
			rows = rows[max(len(rows)-rem, 0):]
			for _, r := range rows {
				out = append(out, padRight(" "+lipgloss.NewStyle().Foreground(m.Theme.TextMuted).Render(truncateWidth(r, bodyW)), width))
			}
		} else if len(out) == 0 && sel.Cwd != "" {
			out = append(out, padRight(" "+lipgloss.NewStyle().Foreground(m.Theme.TextInactive).Render(truncateWidth(shortenHomePath(sel.Cwd), bodyW)), width))
		}
	}

	for len(out) < maxLines {
		out = append(out, strings.Repeat(" ", width))
	}
	return out
}

func shortenHomePath(p string) string {
	if strings.HasPrefix(p, "/home/") || strings.HasPrefix(p, "/Users/") {
		parts := strings.SplitN(strings.TrimPrefix(p, "/"), "/", 3)
		if len(parts) == 3 {
			return "~/" + parts[2]
		}
		if len(parts) == 2 {
			return "~"
		}
	}
	return p
}

func (m *JumpModel) renderJumpRow(it JumpItem, width int, selected bool) string {
	bg := lipgloss.NewStyle()
	if selected {
		bg = bg.Background(m.Theme.SelectionBg)
	}

	marker := bg.Render(" ")
	if it.Active {
		marker = bg.Foreground(m.Theme.Accent).Render("┃")
	}

	var iconStyled string
	var titleStyle lipgloss.Style
	if it.IsAgent {
		icon := m.Icons.StatusIcon(it.Status)
		iconStyled = bg.Foreground(m.Theme.StatusColor(it.Status, it.Attention)).Render(icon)
		titleStyle = bg.Foreground(m.Theme.TextActive).Bold(selected || it.Active)
	} else {
		iconStyled = bg.Foreground(m.Theme.TextInactive).Render("▫")
		titleStyle = bg.Foreground(m.Theme.TextMuted).Bold(selected)
	}

	// Right-side metadata: repo (branch) · agent/session
	var metaParts []string
	if it.RepoName != "" {
		if it.Branch != "" {
			metaParts = append(metaParts, it.RepoName+" ("+it.Branch+")")
		} else {
			metaParts = append(metaParts, it.RepoName)
		}
	}
	if it.IsAgent {
		metaParts = append(metaParts, it.Agent.Label())
	} else if it.SessionName != "" {
		addr := it.windowAddress()
		if it.Indexed && m.sharedWindows[it.windowKey()] {
			addr += fmt.Sprintf(".%d", it.PaneIndex)
		}
		metaParts = append(metaParts, addr)
	}
	if it.Host != "" {
		label := it.Host
		if it.HostOffline {
			label += " (offline)"
		}
		metaParts = append(metaParts, label)
	}
	metaRaw := strings.Join(metaParts, " · ")

	maxMeta := width / 2
	metaText := truncateWidth(metaRaw, maxMeta)
	metaW := displayWidth(metaText)

	leftOverhead := 4 // marker + space + icon + space
	rightPad := 1
	availTitle := width - leftOverhead - metaW - rightPad - 2
	if availTitle < 6 {
		availTitle = max(width-leftOverhead-rightPad, 1)
		metaText = ""
		metaW = 0
	}
	titleText := truncateWidth(it.Title, availTitle)

	var metaStyled string
	if metaText != "" {
		if it.IsAgent {
			metaStyled = bg.Foreground(m.Theme.Branch).Render(metaText)
		} else {
			metaStyled = bg.Foreground(m.Theme.TextInactive).Render(metaText)
		}
	}

	usedW := leftOverhead + displayWidth(titleText) + metaW + rightPad
	gap := max(width-usedW, 0)

	return marker + bg.Render(" ") + iconStyled + bg.Render(" ") +
		titleStyle.Render(titleText) +
		bg.Render(strings.Repeat(" ", gap)) +
		metaStyled + bg.Render(" ")
}

func (m *JumpModel) View() tea.View {
	v := tea.NewView(m.RenderString())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}
