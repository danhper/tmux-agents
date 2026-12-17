package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/danhper/tmux-agents/internal/remote"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
)

const noticeDuration = 6 * time.Second

type (
	remoteChangedMsg struct{}
	remoteLoadedMsg  struct{ panes []remote.Pane }
	remoteOpenMsg    struct {
		target string
		paneID string
		err    error
	}
	clearNoticeMsg struct{ seq int }
)

// OpenRemoteFunc opens "host:pane" in a local tmux window using the given telepane binary
// and returns the local tmux window ID without changing focus.
type OpenRemoteFunc func(ctx context.Context, bin, target string) (string, error)

// Key identifies a row uniquely: remote pane IDs can collide with local ones.
func (p PaneItem) Key() string {
	if p.Host != "" {
		return p.Host + ":" + p.PaneID
	}
	return p.PaneID
}

// IsRemote reports whether the row belongs to another machine.
func (p PaneItem) IsRemote() bool { return p.Host != "" }

func remoteItem(rp remote.Pane, active bool) PaneItem {
	ps := rp.State
	cwd := rp.Cwd
	name := ps.RepoName
	if name == "" {
		name = "other"
		if cwd != "" {
			name = filepath.Base(filepath.Clean(cwd))
		}
	}
	key := ps.RepoKey
	if key == "" {
		key = cwd
	}
	branch := ps.Branch
	isWT := ps.IsWorktree
	if ps.Worktree != nil {
		if ps.Worktree.Branch != "" {
			branch = ps.Worktree.Branch
		}
		isWT = true
	}
	return PaneItem{
		PaneID:      rp.PaneID,
		Host:        rp.Host.Name,
		HostOffline: !rp.Host.Connected,
		SessionName: rp.SessionName,
		WindowName:  rp.WindowName,
		Active:      active,
		Cwd:         cwd,
		RepoKey:     key,
		RepoName:    name,
		Branch:      branch,
		IsWorktree:  isWT,
		State:       ps,
		Activity:    rp.Activity,
		Tasks:       state.ExtractTaskProgress(rp.Activity),
	}
}

// mergeRemote adds remote rows to the local groups: a remote pane joins the group with
// the same repo name (local panes stay first) or creates a group of that name.
func mergeRemote(groups []RepoGroup, items []PaneItem) []RepoGroup {
	if len(items) == 0 {
		return groups
	}
	groups = slices.Clone(groups)
	byName := map[string]int{}
	for i, g := range groups {
		if _, ok := byName[g.Name]; !ok {
			byName[g.Name] = i
		}
	}
	for _, it := range items {
		idx, ok := byName[it.RepoName]
		if !ok {
			groups = append(groups, RepoGroup{Key: it.RepoKey, Name: it.RepoName})
			idx = len(groups) - 1
			byName[it.RepoName] = idx
		}
		groups[idx].Panes = append(slices.Clone(groups[idx].Panes), it)
	}
	slices.SortStableFunc(groups, func(a, b RepoGroup) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return groups
}

// ensureRemote starts watching the telepane directory once it exists. It costs a single
// stat while the directory is absent.
func (m *Model) ensureRemote() tea.Cmd {
	if m.RemoteDir == "" || m.remoteWatcher != nil {
		return nil
	}
	if info, err := os.Stat(m.RemoteDir); err != nil || !info.IsDir() {
		return nil
	}
	w, err := remote.Watch(m.RemoteDir)
	if err != nil {
		return nil
	}
	m.remoteWatcher = w
	return tea.Batch(m.cmdLoadRemote(), waitForRemote(w.Events()))
}

func waitForRemote(ch <-chan struct{}) tea.Cmd {
	return func() tea.Msg {
		if _, ok := <-ch; !ok {
			return nil
		}
		return remoteChangedMsg{}
	}
}

func (m *Model) cmdLoadRemote() tea.Cmd {
	dir := m.RemoteDir
	if dir == "" {
		return nil
	}
	return func() tea.Msg {
		panes, _, err := remote.Load(dir)
		if err != nil {
			return nil
		}
		return remoteLoadedMsg{panes: panes}
	}
}

func (m *Model) setNotice(text string) tea.Cmd {
	m.notice = text
	m.noticeSeq++
	seq := m.noticeSeq
	return tea.Tick(noticeDuration, func(time.Time) tea.Msg { return clearNoticeMsg{seq: seq} })
}

// openRemote runs `telepane open --print host:pane` off the UI thread and focuses
// the non-sidebar pane inside the resulting local tmux window.
func (m *Model) openRemote(p PaneItem) tea.Cmd {
	m.sidebarFocused = false
	target := p.Host + ":" + p.PaneID
	tc := m.Tmux
	selfPaneID := m.SelfPaneID
	open := m.OpenRemote
	if open == nil {
		open = remote.Open
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		bin := remote.DefaultBin
		if tc != nil && tc.Runner != nil {
			if v := tc.GetGlobalOption(ctx, tmux.OptSidebarTelepaneBin); v != "" {
				bin = v
			}
		}
		windowID, err := open(ctx, bin, target)
		if err != nil {
			return remoteOpenMsg{target: target, err: err}
		}
		var paneID string
		if tc != nil && tc.Runner != nil {
			paneID, err = tc.FocusTelepaneWindow(ctx, windowID, target, selfPaneID, "")
		}
		return remoteOpenMsg{target: target, paneID: paneID, err: err}
	}
}

func (m *Model) handleRemoteOpened(msg remoteOpenMsg) tea.Cmd {
	if msg.err == nil {
		if msg.paneID != "" {
			m.lastActivePaneID = msg.paneID
		}
		return m.cmdRefresh(false)
	}
	m.sidebarFocused = true
	text := msg.err.Error()
	if errors.Is(msg.err, remote.ErrBinaryNotFound) {
		text = fmt.Sprintf("%v (set %s)", msg.err, tmux.OptSidebarTelepaneBin)
	}
	return m.setNotice(text)
}

func (m *Model) renderNotice(width int) string {
	style := lipgloss.NewStyle().Foreground(m.Theme.StatusError)
	return padRight(" "+style.Render(truncateWidth("! "+m.notice, max(1, width-1))), width)
}

// hostLabel is the muted label shown on remote rows.
func hostLabel(p PaneItem) string {
	if p.HostOffline {
		return p.Host + " (offline)"
	}
	return p.Host
}

// remoteRightLabel builds the right-aligned label of a remote row: "<harness> · <host>"
// when it fits next to the branch, the host alone otherwise (truncated if needed).
func remoteRightLabel(p PaneItem, harness string, bodyW int, branchText string) string {
	minBranch := 0
	if branchText != "" {
		minBranch = min(displayWidth(branchText), 4) + 1
	}
	avail := max(bodyW-minBranch, 0)
	host := hostLabel(p)
	if harness != "" {
		if full := harness + " · " + host; displayWidth(full) <= avail {
			return full
		}
	}
	return truncateWidth(host, avail)
}

// renderRemoteGitBody replaces the Git tab for remote rows.
func (m *Model) renderRemoteGitBody(p PaneItem, width int) []string {
	return []string{centerMuted(truncateWidth("remote session on "+p.Host, width), width, m.Theme.TextInactive)}
}
