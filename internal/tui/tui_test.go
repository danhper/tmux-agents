package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/danhper/tmux-agents/internal/codexdaemon"
	"github.com/danhper/tmux-agents/internal/gitinfo"
	"github.com/danhper/tmux-agents/internal/goldentest"
	"github.com/danhper/tmux-agents/internal/proc"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/termfocus"
	"github.com/danhper/tmux-agents/internal/theme"
	"github.com/danhper/tmux-agents/internal/tmux"
	"github.com/danhper/tmux-agents/internal/usage"
)

func fixedNow() time.Time {
	return time.Unix(1700000125, 0)
}

func makeTestModel(width, height int, groups []RepoGroup) *Model {
	return &Model{
		Theme:        theme.DefaultColors(),
		Icons:        theme.DefaultIcons(),
		Now:          fixedNow,
		Location:     time.UTC,
		Width:        width,
		Height:       height,
		BottomHeight: 9,
		Groups:       groups,
		Focus:        FocusPanes,
		tabByPane:    map[string]BottomTab{},
	}
}

func TestGoldenIdleAndRunningSidebar(t *testing.T) {
	m := makeTestModel(32, 22, []RepoGroup{
		{
			Key:  "/work/tmux-agents",
			Name: "tmux-agents",
			Panes: []PaneItem{
				{
					PaneID:       "%1",
					Active:       true,
					RepoName:     "tmux-agents",
					Branch:       "main",
					SessionTitle: "Rewrite sidebar in Go",
					Ports:        []int{3000, 5173},
					State: state.PaneState{
						PaneID:         "%1",
						Agent:          state.AgentClaude,
						Status:         state.StatusRunning,
						PermissionMode: state.PermAuto,
						StartedAt:      1700000000, // 2m5s
						Prompt:         "Implement Bubble Tea v2 UI and golden tests",
						PromptSource:   "user",
						Subagents: []state.Subagent{
							{ID: "abcd1234", Type: "research"},
						},
					},
					Tasks: &state.TaskProgress{
						Tasks: []state.TaskItem{
							{ID: "1", Status: "completed"},
							{ID: "2", Status: "in_progress"},
							{ID: "3", Status: "pending"},
						},
						Completed:   1,
						InProgress:  1,
						Pending:     1,
						LastUpdated: 1700000120,
					},
					Activity: []state.ActivityEntry{
						{Timestamp: 1700000100, Tool: "Read", Label: "model.go"},
						{Timestamp: 1700000110, Tool: "Bash", Label: "rm -rf /tmp/build && git status", Tags: []string{"rm", "git"}},
					},
				},
				{
					PaneID:   "%2",
					RepoName: "tmux-agents",
					Branch:   "feat/cursor",
					State: state.PaneState{
						PaneID:       "%2",
						Agent:        state.AgentAgy,
						Status:       state.StatusIdle,
						Prompt:       "All tests pass.",
						PromptSource: "response",
					},
				},
			},
		},
	})

	plain := ansi.Strip(m.RenderString())
	goldentest.AssertText(t, "sidebar_running_and_idle", plain)
}

func TestGoldenGitTabAndOSC8Link(t *testing.T) {
	m := makeTestModel(32, 20, []RepoGroup{
		{
			Key:  "/work/baum",
			Name: "baum",
			Panes: []PaneItem{
				{
					PaneID:   "%3",
					Active:   true,
					RepoName: "baum",
					Branch:   "feat/sidebar",
					State: state.PaneState{
						PaneID:     "%3",
						Agent:      state.AgentCodex,
						Status:     state.StatusWaiting,
						WaitReason: "permission_prompt",
						Attention:  true,
					},
				},
			},
		},
	})
	m.setActiveTab(TabGit)
	m.GitStatus = gitinfo.Status{
		IsRepo:     true,
		Branch:     "feat/sidebar",
		Ahead:      2,
		Behind:     1,
		PR:         &gitinfo.PRInfo{Number: 42, URL: "https://github.com/danhper/tmux-agents/pull/42"},
		Insertions: 120,
		Deletions:  14,
		FilesCount: 3,
		Staged:     []gitinfo.FileEntry{{Status: "M", Path: "internal/tui/model.go"}},
		Unstaged:   []gitinfo.FileEntry{{Status: "M", Path: "README.md"}},
		Untracked:  []gitinfo.FileEntry{{Status: "?", Path: "new.go"}},
	}

	raw := m.RenderString()
	if !strings.Contains(raw, "\x1b]8;;https://github.com/danhper/tmux-agents/pull/42\x1b\\") {
		t.Fatal("expected OSC 8 hyperlink sequence for PR #42")
	}
	goldentest.AssertText(t, "sidebar_git_tab", ansi.Strip(raw))
}

func TestGoldenRepoPopupAndNavigation(t *testing.T) {
	m := makeTestModel(32, 18, []RepoGroup{
		{Key: "/a", Name: "alpha", Panes: []PaneItem{{PaneID: "%1", RepoName: "alpha", State: state.PaneState{Agent: state.AgentClaude, Status: state.StatusIdle}}}},
		{Key: "/b", Name: "beta", Panes: []PaneItem{{PaneID: "%2", RepoName: "beta", State: state.PaneState{Agent: state.AgentCursor, Status: state.StatusRunning}}}},
	})
	// Open repo popup via 'r', move down twice to "beta", verify snapshot, then hit enter.
	m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	goldentest.AssertText(t, "sidebar_repo_popup", ansi.Strip(m.RenderString()))

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.Popup != PopupNone || m.RepoFilter != "beta" {
		t.Fatalf("expected repo filter beta, popup=%v filter=%q", m.Popup, m.RepoFilter)
	}
	if got := len(m.flatFilteredPanes()); got != 1 {
		t.Fatalf("expected 1 filtered pane for beta, got %d", got)
	}
}

func TestGitTabShowsLoadingBeforeFirstFetch(t *testing.T) {
	m := makeTestModel(32, 16, []RepoGroup{
		{
			Key:  "/work/repo",
			Name: "repo",
			Panes: []PaneItem{
				{
					PaneID:   "%1",
					Cwd:      "/work/repo",
					RepoName: "repo",
					State:    state.PaneState{Agent: state.AgentClaude, Status: state.StatusIdle},
				},
			},
		},
	})
	m.Git = gitinfo.NewPoller()
	m.gitByDir = map[string]gitinfo.Status{}
	m.setActiveTab(TabGit)

	before := ansi.Strip(m.RenderString())
	if !strings.Contains(before, "Loading git status…") {
		t.Fatalf("expected loading state before first fetch, got:\n%s", before)
	}
	if strings.Contains(before, "Not a git repository") {
		t.Fatalf("should not show 'Not a git repository' while loading:\n%s", before)
	}

	// Once confirmed non-repo, show "Not a git repository".
	m.Update(gitResultMsg{dir: "/work/repo", status: gitinfo.Status{IsRepo: false}})
	after := ansi.Strip(m.RenderString())
	if !strings.Contains(after, "Not a git repository") {
		t.Fatalf("expected 'Not a git repository' once fetched, got:\n%s", after)
	}

	// Switching from a cached repo pane to an uncached pane must show loading, NOT stale git status.
	m2 := makeTestModel(32, 16, []RepoGroup{
		{
			Key:  "/work/a",
			Name: "a",
			Panes: []PaneItem{
				{PaneID: "%1", Cwd: "/work/a", RepoName: "a", State: state.PaneState{Agent: state.AgentClaude, Status: state.StatusIdle}},
				{PaneID: "%2", Cwd: "/work/b", RepoName: "b", State: state.PaneState{Agent: state.AgentClaude, Status: state.StatusIdle}},
			},
		},
	})
	m2.Git = gitinfo.NewPoller()
	m2.gitByDir = map[string]gitinfo.Status{"/work/a": {IsRepo: true, Branch: "branch-a"}}
	m2.GitStatus = m2.gitByDir["/work/a"]
	m2.SelectedIdx = 1
	m2.setActiveTab(TabGit)
	switched := ansi.Strip(m2.RenderString())
	if !strings.Contains(switched, "Loading git status…") || strings.Contains(switched, "branch-a") {
		t.Fatalf("expected loading state for uncached pane %%2 (no stale branch-a), got:\n%s", switched)
	}
}

func TestNarrowBottomPanelClampsLinesWithinBorder(t *testing.T) {
	m := makeTestModel(20, 14, []RepoGroup{
		{
			Key:  "/work/repo",
			Name: "repo",
			Panes: []PaneItem{
				{
					PaneID:   "%1",
					Cwd:      "/work/repo",
					RepoName: "repo",
					State:    state.PaneState{Agent: state.AgentAgy, Status: state.StatusIdle},
				},
			},
		},
	})
	m.setActiveTab(TabGit)
	m.GitStatus = gitinfo.Status{
		IsRepo: true,
		Branch: "very-long-feature-branch-name",
		Ahead:  12,
		Behind: 3,
		PR:     &gitinfo.PRInfo{Number: 1234, URL: "https://example.com/pr/1234"},
	}
	for i, line := range strings.Split(ansi.Strip(m.RenderString()), "\n") {
		if w := displayWidth(line); w > 20 {
			t.Fatalf("line %d overflowed width 20 (got %d): %q", i, w, line)
		}
	}
}

func TestSelectionFollowsActiveTmuxPaneUnlessSidebarFocused(t *testing.T) {
	groups := []RepoGroup{
		{Key: "/a", Name: "alpha", Panes: []PaneItem{{PaneID: "%1", RepoName: "alpha", State: state.PaneState{Agent: state.AgentAgy, Status: state.StatusRunning}}}},
		{Key: "/b", Name: "beta", Panes: []PaneItem{{PaneID: "%2", RepoName: "beta", Active: true, State: state.PaneState{Agent: state.AgentAgy, Status: state.StatusIdle}}}},
	}
	m := makeTestModel(32, 16, nil)

	// When tmux focuses %2 (not sidebar), selection moves from default 0 (%1) to 1 (%2).
	m.Update(refreshResultMsg{groups: groups, activePaneID: "%2", sidebarFocused: false})
	if m.SelectedIdx != 1 || m.selectedPaneID() != "%2" {
		t.Fatalf("expected selection to follow active pane %%2, got idx=%d id=%q", m.SelectedIdx, m.selectedPaneID())
	}

	// While sidebar is focused, user navigates up to %1; refresh must NOT overwrite cursor.
	m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m.Update(refreshResultMsg{groups: groups, activePaneID: "", sidebarFocused: true})
	if m.SelectedIdx != 0 || m.selectedPaneID() != "%1" {
		t.Fatalf("expected manual cursor %%1 preserved while sidebar focused, got idx=%d id=%q", m.SelectedIdx, m.selectedPaneID())
	}

	// Once user switches back to %2 in tmux, selection follows %2 again.
	m.Update(refreshResultMsg{groups: groups, activePaneID: "%2", sidebarFocused: false})
	if m.SelectedIdx != 1 || m.selectedPaneID() != "%2" {
		t.Fatalf("expected selection to resync to %%2 when sidebar unfocused, got idx=%d id=%q", m.SelectedIdx, m.selectedPaneID())
	}
}

func TestSelectedPaneRowContinuousBackground(t *testing.T) {
	for _, showBadge := range []bool{false, true} {
		m := makeTestModel(32, 12, nil)
		m.ShowPermissionBadge = showBadge
		lines := m.renderPaneRow(PaneItem{
			PaneID:       "%1",
			Active:       true,
			SessionTitle: "Test",
			State: state.PaneState{
				Agent:          state.AgentClaude,
				Status:         state.StatusRunning,
				PermissionMode: state.PermAuto,
				StartedAt:      1700000000,
			},
		}, 32, true)
		if len(lines) == 0 {
			t.Fatal("expected at least one rendered line")
		}
		line1 := lines[0]
		if !strings.HasPrefix(line1, "\x1b[") {
			t.Fatalf("showBadge=%v: expected line1 prefix to be styled, got %q", showBadge, line1)
		}
		// Every reset (\x1b[m) before the end of the line must immediately open another SGR sequence,
		// leaving no unstyled spaces (cutouts) in the selection background.
		trimmed := strings.TrimSuffix(line1, "\x1b[m")
		if strings.Contains(trimmed, "\x1b[m ") {
			t.Fatalf("showBadge=%v: found unstyled space cutout in selected row line1: %q", showBadge, line1)
		}
		if !strings.Contains(line1, "48;5;236") {
			t.Fatalf("showBadge=%v: expected default SelectionBg (236) in line1, got %q", showBadge, line1)
		}
	}
}

func TestSelectionBackgroundHiddenWhenSidebarUnfocused(t *testing.T) {
	groups := []RepoGroup{
		{
			Key:  "/work/repo",
			Name: "repo",
			Panes: []PaneItem{
				{
					PaneID:       "%1",
					Active:       true,
					RepoName:     "repo",
					SessionTitle: "Active session",
					State:        state.PaneState{Agent: state.AgentAgy, Status: state.StatusIdle},
				},
			},
		},
	}
	m := makeTestModel(32, 14, groups)

	m.sidebarFocused = false
	unfocused := m.RenderString()
	if strings.Contains(unfocused, "48;5;236") {
		t.Fatalf("expected no selection background when sidebar unfocused, got:\n%q", unfocused)
	}
	if !strings.Contains(ansi.Strip(unfocused), "┃") {
		t.Fatalf("expected active pane indicator ┃ when sidebar unfocused")
	}

	m.sidebarFocused = true
	focused := m.RenderString()
	if !strings.Contains(focused, "48;5;236") {
		t.Fatalf("expected selection background when sidebar focused, got:\n%q", focused)
	}
}

func TestWindowWithoutAgentDefaultsToGitAndShowsNoActivity(t *testing.T) {
	groups := []RepoGroup{
		{
			Key:  "/work/repo-a",
			Name: "repo-a",
			Panes: []PaneItem{
				{
					PaneID:       "%1",
					WindowID:     "@1",
					Cwd:          "/work/repo-a",
					RepoName:     "repo-a",
					SessionTitle: "Agent in window 1",
					State: state.PaneState{
						PaneID:         "%1",
						Agent:          state.AgentClaude,
						Status:         state.StatusIdle,
						LatestResponse: "Window 1 secret response",
					},
					Activity: []state.ActivityEntry{
						{Timestamp: 1700000100, Tool: "Read", Label: "window1_file.go"},
					},
				},
			},
		},
	}

	m := makeTestModel(36, 20, nil)
	m.SelectedIdx = -1
	m.Git = gitinfo.NewPoller()
	m.gitByDir = map[string]gitinfo.Status{
		"/work/repo-a": {IsRepo: true, Branch: "branch-window-1"},
	}

	// Active window @2 has only a plain shell pane %5 (no agent running).
	_, cmd := m.Update(refreshResultMsg{
		groups:         groups,
		activePaneID:   "%5",
		activeWindowID: "@2",
		activePaneCwd:  "/work/repo-b",
		sidebarFocused: false,
	})
	if m.SelectedIdx != -1 || m.selectedPaneID() != "" {
		t.Fatalf("expected no selected agent pane in window without agent, got idx=%d id=%q", m.SelectedIdx, m.selectedPaneID())
	}
	if m.ActiveTab() != TabGit {
		t.Fatalf("expected Git tab focused by default in window without agent, got %v", m.ActiveTab())
	}
	if cmd == nil {
		t.Fatal("expected git poll command for uncached active pane cwd /work/repo-b")
	}

	// Before git fetch completes, should show loading and must NOT leak window 1's git or activity.
	beforeGit := ansi.Strip(m.RenderString())
	if !strings.Contains(beforeGit, "Loading git status…") {
		t.Fatalf("expected loading git status for window 2, got:\n%s", beforeGit)
	}
	if strings.Contains(beforeGit, "branch-window-1") || strings.Contains(beforeGit, "window1_file.go") || strings.Contains(beforeGit, "Window 1 secret response") {
		t.Fatalf("leaked window 1 data in window 2:\n%s", beforeGit)
	}

	// Once git fetch completes for /work/repo-b with dirty changes, Git tab shows window 2's branch.
	m.Update(gitResultMsg{
		dir: "/work/repo-b",
		status: gitinfo.Status{
			IsRepo:     true,
			Branch:     "branch-window-2",
			FilesCount: 1,
			Unstaged:   []gitinfo.FileEntry{{Status: "M", Path: "main.go"}},
		},
	})
	withGit := ansi.Strip(m.RenderString())
	if !strings.Contains(withGit, "branch-window-2") {
		t.Fatalf("expected window 2 branch in Git tab, got:\n%s", withGit)
	}

	// Cycling bottom tabs via shift+tab moves Git -> Usage -> Activity, and Activity must show "No activity" without leaking window 1.
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.ActiveTab() != TabUsage {
		t.Fatalf("expected Usage tab after first shift+tab from Git, got %v", m.ActiveTab())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.ActiveTab() != TabActivity {
		t.Fatalf("expected Activity tab after second shift+tab, got %v", m.ActiveTab())
	}
	if m.SelectedIdx != -1 {
		t.Fatalf("expected SelectedIdx to stay -1 on shift+tab, got %d", m.SelectedIdx)
	}
	actView := ansi.Strip(m.RenderString())
	if !strings.Contains(actView, "No activity") {
		t.Fatalf("expected 'No activity' in Activity tab, got:\n%s", actView)
	}
	if strings.Contains(actView, "window1_file.go") || strings.Contains(actView, "Window 1 secret response") {
		t.Fatalf("Activity tab leaked another window's activity:\n%s", actView)
	}

	// Subsequent refresh while sidebar is focused in window @2 preserves no-agent state.
	m.Update(refreshResultMsg{
		groups:         groups,
		activePaneID:   "",
		activeWindowID: "@2",
		activePaneCwd:  "/work/repo-b",
		sidebarFocused: true,
	})
	if m.SelectedIdx != -1 || m.ActiveTab() != TabActivity {
		t.Fatalf("expected sidebar-focused refresh in window 2 to preserve no-agent Activity tab, got idx=%d tab=%v", m.SelectedIdx, m.ActiveTab())
	}
	actView2 := ansi.Strip(m.RenderString())
	if !strings.Contains(actView2, "No activity") || strings.Contains(actView2, "window1_file.go") {
		t.Fatalf("expected 'No activity' without window 1 leak after refresh, got:\n%s", actView2)
	}

	// Switching back to window @1 (agent %1) selects %1 and shows its activity.
	m.Update(refreshResultMsg{
		groups:         groups,
		activePaneID:   "%1",
		activeWindowID: "@1",
		activePaneCwd:  "/work/repo-a",
		sidebarFocused: false,
	})
	if m.SelectedIdx != 0 || m.selectedPaneID() != "%1" || m.ActiveTab() != TabActivity {
		t.Fatalf("expected window 1 agent %%1 on Activity tab, got idx=%d id=%q tab=%v", m.SelectedIdx, m.selectedPaneID(), m.ActiveTab())
	}
	win1View := ansi.Strip(m.RenderString())
	if !strings.Contains(win1View, "window1_file.go") {
		t.Fatalf("expected window 1 activity when focused on window 1, got:\n%s", win1View)
	}
}

func TestWindowWithoutAgentClickActivityAndManualBrowse(t *testing.T) {
	groups := []RepoGroup{
		{
			Key:  "/work/repo-a",
			Name: "repo-a",
			Panes: []PaneItem{
				{
					PaneID:   "%1",
					WindowID: "@1",
					Cwd:      "/work/repo-a",
					RepoName: "repo-a",
					State:    state.PaneState{PaneID: "%1", Agent: state.AgentClaude, Status: state.StatusIdle},
					Activity: []state.ActivityEntry{{Timestamp: 1700000100, Tool: "Bash", Label: "echo from-win-1"}},
				},
			},
		},
	}

	m := makeTestModel(36, 20, nil)
	m.SelectedIdx = -1
	m.Git = gitinfo.NewPoller()
	m.gitByDir = map[string]gitinfo.Status{
		"/work/repo-b": {
			IsRepo:     true,
			Branch:     "win2-branch",
			FilesCount: 1,
			Unstaged:   []gitinfo.FileEntry{{Status: "M", Path: "app.go"}},
		},
	}

	m.Update(refreshResultMsg{
		groups:         groups,
		activePaneID:   "%5",
		activeWindowID: "@2",
		activePaneCwd:  "/work/repo-b",
		sidebarFocused: false,
	})
	_ = m.RenderString() // populate bottomHits

	// Clicking Activity tab focuses bottom panel on Activity with "No activity".
	m.Update(tea.MouseClickMsg(tea.Mouse{
		Button: tea.MouseLeft,
		X:      m.bottomHits.actStart + 1,
		Y:      m.bottomHits.y,
	}))
	if m.ActiveTab() != TabActivity || m.Focus != FocusBottom || m.SelectedIdx != -1 {
		t.Fatalf("expected Activity tab focused with no agent selected, got tab=%v focus=%v idx=%d", m.ActiveTab(), m.Focus, m.SelectedIdx)
	}
	actOut := ansi.Strip(m.RenderString())
	if !strings.Contains(actOut, "No activity") || strings.Contains(actOut, "echo from-win-1") {
		t.Fatalf("expected 'No activity' without win1 leak after clicking Activity tab, got:\n%s", actOut)
	}

	// Clicking Git tab returns to Git status of window 2.
	_, gitCmd := m.Update(tea.MouseClickMsg(tea.Mouse{
		Button: tea.MouseLeft,
		X:      m.bottomHits.gitStart + 1,
		Y:      m.bottomHits.y,
	}))
	if m.ActiveTab() != TabGit || gitCmd == nil {
		t.Fatalf("expected Git tab and poll cmd after clicking Git tab, got tab=%v cmd=%v", m.ActiveTab(), gitCmd)
	}
	if !strings.Contains(ansi.Strip(m.RenderString()), "win2-branch") {
		t.Fatalf("expected win2-branch in Git tab")
	}

	// Manually navigating pane list with Esc + j lets user inspect %1.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if m.SelectedIdx != 0 || m.selectedPaneID() != "%1" {
		t.Fatalf("expected manual browse to select %%1, got idx=%d id=%q", m.SelectedIdx, m.selectedPaneID())
	}
	if !strings.Contains(ansi.Strip(m.RenderString()), "echo from-win-1") {
		t.Fatalf("expected %%1 activity when explicitly selected in sidebar")
	}

	// Unfocusing sidebar back to window 2 shell resets selection to -1 and returns to Git tab.
	m.Update(refreshResultMsg{
		groups:         groups,
		activePaneID:   "%5",
		activeWindowID: "@2",
		activePaneCwd:  "/work/repo-b",
		sidebarFocused: false,
	})
	if m.SelectedIdx != -1 || m.ActiveTab() != TabGit {
		t.Fatalf("expected reset to no-agent Git tab when returning to window 2 shell, got idx=%d tab=%v", m.SelectedIdx, m.ActiveTab())
	}
}

func TestWindowWithSplitShellKeepsSameWindowAgent(t *testing.T) {
	groups := []RepoGroup{
		{
			Key:  "/work/a",
			Name: "a",
			Panes: []PaneItem{
				{PaneID: "%1", WindowID: "@1", Cwd: "/work/a", RepoName: "a", State: state.PaneState{PaneID: "%1", Agent: state.AgentClaude, Status: state.StatusIdle}},
			},
		},
		{
			Key:  "/work/c",
			Name: "c",
			Panes: []PaneItem{
				{PaneID: "%3", WindowID: "@3", Cwd: "/work/c", RepoName: "c", State: state.PaneState{PaneID: "%3", Agent: state.AgentCodex, Status: state.StatusRunning}},
			},
		},
	}
	m := makeTestModel(32, 16, groups)

	// Focus is on shell split %4 inside window @3, which also contains agent %3.
	m.Update(refreshResultMsg{
		groups:         groups,
		activePaneID:   "%4",
		activeWindowID: "@3",
		activePaneCwd:  "/work/c",
		sidebarFocused: false,
	})
	if m.selectedPaneID() != "%3" || m.ActiveTab() != TabActivity {
		t.Fatalf("expected same-window agent %%3 selected on Activity tab, got id=%q tab=%v", m.selectedPaneID(), m.ActiveTab())
	}
}

func TestAgentStartsAndExitsInPaneTransitionsDefaultTab(t *testing.T) {
	m := makeTestModel(32, 16, nil)
	m.SelectedIdx = -1

	// Initially window @2 pane %5 has no agent and clean/non-repo status -> Usage tab by default.
	m.Update(refreshResultMsg{
		groups:         nil,
		activePaneID:   "%5",
		activeWindowID: "@2",
		activePaneCwd:  "/work/repo",
		sidebarFocused: false,
	})
	if m.ActiveTab() != TabUsage || m.SelectedIdx != -1 {
		t.Fatalf("expected TabUsage with no agent in clean worktree, got tab=%v idx=%d", m.ActiveTab(), m.SelectedIdx)
	}

	// Agent starts in %5 -> switches to TabActivity automatically.
	withAgent := []RepoGroup{
		{
			Key:  "/work/repo",
			Name: "repo",
			Panes: []PaneItem{
				{PaneID: "%5", WindowID: "@2", Cwd: "/work/repo", RepoName: "repo", State: state.PaneState{PaneID: "%5", Agent: state.AgentClaude, Status: state.StatusRunning}},
			},
		},
	}
	m.Update(refreshResultMsg{
		groups:         withAgent,
		activePaneID:   "%5",
		activeWindowID: "@2",
		activePaneCwd:  "/work/repo",
		sidebarFocused: false,
	})
	if m.ActiveTab() != TabActivity || m.selectedPaneID() != "%5" {
		t.Fatalf("expected TabActivity when agent starts in %%5, got tab=%v id=%q", m.ActiveTab(), m.selectedPaneID())
	}

	// User toggles to Git and back to Activity while agent is running.
	m.setActiveTab(TabGit)
	m.setActiveTab(TabActivity)

	// Agent exits in %5 -> transitions back to TabUsage by default (not stuck on agent's TabActivity).
	m.Update(refreshResultMsg{
		groups:         nil,
		activePaneID:   "%5",
		activeWindowID: "@2",
		activePaneCwd:  "/work/repo",
		sidebarFocused: false,
	})
	if m.ActiveTab() != TabUsage || m.SelectedIdx != -1 {
		t.Fatalf("expected TabUsage after agent exits %%5, got tab=%v idx=%d", m.ActiveTab(), m.SelectedIdx)
	}
}

func TestNewWindowWithCleanWorktreeDefaultsToUsage(t *testing.T) {
	// 1. Clean git worktree defaults to Usage once git status loads.
	m := makeTestModel(32, 18, nil)
	m.SelectedIdx = -1
	m.Git = gitinfo.NewPoller()
	m.gitByDir = map[string]gitinfo.Status{}

	_, cmd := m.Update(refreshResultMsg{
		activePaneID:   "%9",
		activeWindowID: "@9",
		activePaneCwd:  "/work/clean-repo",
		sidebarFocused: false,
	})
	if cmd == nil {
		t.Fatal("expected initial git poll cmd for new window")
	}
	m.Update(gitResultMsg{
		dir:    "/work/clean-repo",
		status: gitinfo.Status{IsRepo: true, Branch: "main"},
	})
	if m.ActiveTab() != TabUsage {
		t.Fatalf("expected TabUsage for clean worktree in new window, got %v", m.ActiveTab())
	}

	// Explicit user switch to Git is preserved even on subsequent clean git updates.
	m.setActiveTab(TabGit)
	m.Update(gitResultMsg{
		dir:    "/work/clean-repo",
		status: gitinfo.Status{IsRepo: true, Branch: "main"},
	})
	if m.ActiveTab() != TabGit {
		t.Fatalf("expected manual TabGit choice to be preserved, got %v", m.ActiveTab())
	}

	// 2. Dirty git worktree defaults to Git.
	mDirty := makeTestModel(32, 18, nil)
	mDirty.SelectedIdx = -1
	mDirty.Git = gitinfo.NewPoller()
	mDirty.gitByDir = map[string]gitinfo.Status{}
	mDirty.Update(refreshResultMsg{
		activePaneID:   "%10",
		activeWindowID: "@10",
		activePaneCwd:  "/work/dirty-repo",
		sidebarFocused: false,
	})
	mDirty.Update(gitResultMsg{
		dir: "/work/dirty-repo",
		status: gitinfo.Status{
			IsRepo:     true,
			Branch:     "feat/x",
			FilesCount: 1,
			Untracked:  []gitinfo.FileEntry{{Status: "?", Path: "new.go"}},
		},
	})
	if mDirty.ActiveTab() != TabGit {
		t.Fatalf("expected TabGit for dirty worktree in new window, got %v", mDirty.ActiveTab())
	}

	// 3. Clean worktree falls back to Git when Usage tab is hidden via config.
	mNoUsage := makeTestModel(32, 18, nil)
	mNoUsage.SelectedIdx = -1
	mNoUsage.BottomTabs = parseBottomTabs("activity,git")
	mNoUsage.Git = gitinfo.NewPoller()
	mNoUsage.gitByDir = map[string]gitinfo.Status{
		"/work/clean-repo": {IsRepo: true, Branch: "main"},
	}
	mNoUsage.Update(refreshResultMsg{
		activePaneID:   "%11",
		activeWindowID: "@11",
		activePaneCwd:  "/work/clean-repo",
		sidebarFocused: false,
	})
	if mNoUsage.ActiveTab() != TabGit {
		t.Fatalf("expected TabGit when Usage tab is hidden, got %v", mNoUsage.ActiveTab())
	}
}

type fakeTmuxRunner struct {
	listPanesOut string
}

func (f fakeTmuxRunner) Run(_ context.Context, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "list-panes" {
		return f.listPanesOut, nil
	}
	return "", nil
}

func TestCmdRefreshScopesToSelfWindow(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WritePane(&state.PaneState{
		PaneID: "%1",
		Agent:  state.AgentClaude,
		Status: state.StatusRunning,
		Cwd:    "/work/repo-a",
	}); err != nil {
		t.Fatal(err)
	}

	sep := "\x1f"
	row := func(sess, winID, winName, winActive, paneID, paneActive, pid, cmd, path, title, dead, role, sidebarPID, attached string) string {
		return strings.Join([]string{sess, winID, winName, winActive, paneID, paneActive, pid, cmd, path, title, dead, role, sidebarPID, attached}, sep)
	}
	listOut := strings.Join([]string{
		row("main", "@1", "agent", "1", "%1", "1", "1001", "claude", "/work/repo-a", "", "0", "", "", "1"),
		row("main", "@1", "agent", "1", "%10", "0", "1002", "tmux-agents", "/work/repo-a", "", "0", "sidebar", "1002", "1"),
		row("main", "@2", "shell", "0", "%5", "1", "2001", "zsh", "/work/repo-b", "", "0", "", "", "1"),
		row("main", "@2", "shell", "0", "%20", "0", "2002", "tmux-agents", "/work/repo-b", "", "0", "sidebar", "2002", "1"),
	}, "\n")

	m := NewModel(store, &tmux.Client{Runner: fakeTmuxRunner{listPanesOut: listOut}}, "%20", "test")
	defer m.Close()

	msg := m.cmdRefresh(false)()
	res, ok := msg.(refreshResultMsg)
	if !ok {
		t.Fatalf("expected refreshResultMsg, got %T", msg)
	}
	if res.activeWindowID != "@2" || res.activePaneID != "%5" || res.activePaneCwd != "/work/repo-b" || res.sidebarFocused {
		t.Fatalf("unexpected refresh result for window @2 sidebar: %+v", res)
	}
	if len(res.groups) != 1 || len(res.groups[0].Panes) != 1 {
		t.Fatalf("expected 1 agent pane in groups, got %+v", res.groups)
	}
	if res.groups[0].Panes[0].Active {
		t.Fatalf("expected window @1 agent pane %%1 not marked active in window @2 sidebar")
	}

	m.Update(res)
	if m.SelectedIdx != -1 || m.ActiveTab() != TabGit {
		t.Fatalf("expected window @2 sidebar to have no agent selected and default to TabGit, got idx=%d tab=%v", m.SelectedIdx, m.ActiveTab())
	}
}

func TestUpdateBannerRendersWhenNewerVersionAvailable(t *testing.T) {
	m := makeTestModel(40, 20, nil)
	m.Version = "v0.1.0"

	// Same or older version should not display a banner.
	m.Update(updateResultMsg{latestVersion: "v0.1.0"})
	if m.UpdateAvailable != "" {
		t.Fatalf("expected empty UpdateAvailable for same version, got %q", m.UpdateAvailable)
	}
	linesWithout := strings.Split(m.RenderString(), "\n")
	if len(linesWithout) != m.Height {
		t.Fatalf("expected %d lines without banner, got %d", m.Height, len(linesWithout))
	}

	// Newer version renders a 1-line footer while preserving exact viewport height.
	m.Update(updateResultMsg{latestVersion: "v0.2.0"})
	if m.UpdateAvailable != "v0.2.0" {
		t.Fatalf("expected UpdateAvailable=v0.2.0, got %q", m.UpdateAvailable)
	}
	rendered := m.RenderString()
	lines := strings.Split(rendered, "\n")
	if len(lines) != m.Height {
		t.Fatalf("expected %d lines with banner, got %d", m.Height, len(lines))
	}
	footer := ansi.Strip(lines[len(lines)-1])
	if !strings.Contains(footer, "v0.2.0") || !strings.Contains(footer, "self-update") {
		t.Fatalf("expected update hint in footer, got %q", footer)
	}

	// Narrow width degrades cleanly without overflowing.
	m.Width = 20
	narrowLines := strings.Split(m.RenderString(), "\n")
	narrowFooter := ansi.Strip(narrowLines[len(narrowLines)-1])
	if !strings.Contains(narrowFooter, "v0.2.0") {
		t.Fatalf("expected version in narrow footer, got %q", narrowFooter)
	}
}

func TestGoldenUsageTabMultiAccount(t *testing.T) {
	now := fixedNow()
	reset2h := now.Add(2*time.Hour + 15*time.Minute)
	reset4d := now.Add(4*24*time.Hour + 12*time.Hour)
	reset1h := now.Add(65 * time.Minute)
	reset5m := now.Add(5 * time.Minute)

	m := makeTestModel(32, 24, []RepoGroup{
		{
			Key:  "/work/tmux-agents",
			Name: "tmux-agents",
			Panes: []PaneItem{
				{
					PaneID:   "%1",
					Active:   true,
					RepoName: "tmux-agents",
					Branch:   "main",
					State: state.PaneState{
						PaneID: "%1",
						Agent:  state.AgentClaude,
						Status: state.StatusIdle,
					},
				},
			},
		},
	})
	m.BottomHeight = 15
	m.setActiveTab(TabUsage)
	m.usageLoaded = true
	m.UsageSnapshot = usage.Snapshot{
		FetchedAt: now,
		Accounts: []usage.AccountUsage{
			{
				AccountID: "claude:work",
				Harness:   state.AgentClaude,
				Label:     "work",
				Plan:      "Max",
				Windows: []usage.QuotaWindow{
					{Name: "5h", UsedPercent: 42, ResetsAt: &reset2h},
					{Name: "7d", UsedPercent: 26, ResetsAt: &reset4d},
				},
			},
			{
				AccountID: "claude:personal",
				Harness:   state.AgentClaude,
				Label:     "personal",
				Plan:      "Pro",
				Windows: []usage.QuotaWindow{
					{Name: "5h", UsedPercent: 91, ResetsAt: &reset1h},
				},
			},
			{
				AccountID: "agy:default",
				Harness:   state.AgentAgy,
				Label:     "default",
				Windows: []usage.QuotaWindow{
					{Name: "Gem 5h", UsedPercent: 6, ResetsAt: &reset5m},
					{Name: "3P 5h", UsedPercent: 0},
				},
			},
		},
	}

	plain := ansi.Strip(m.RenderString())
	goldentest.AssertText(t, "sidebar_usage_tab", plain)
}

func TestConfigurableBottomTabsAndNavigation(t *testing.T) {
	// Hide Usage tab via @sidebar_bottom_tabs = "activity,git".
	tabs := parseBottomTabs("activity,git")
	if len(tabs) != 2 || tabs[0] != TabActivity || tabs[1] != TabGit {
		t.Fatalf("unexpected parsed tabs: %v", tabs)
	}

	m := makeTestModel(32, 18, []RepoGroup{
		{
			Key:  "/work/repo",
			Name: "repo",
			Panes: []PaneItem{
				{PaneID: "%1", RepoName: "repo", State: state.PaneState{Agent: state.AgentClaude, Status: state.StatusIdle}},
			},
		},
	})
	m.BottomTabs = tabs

	rendered := ansi.Strip(m.RenderString())
	if strings.Contains(rendered, "Usage") {
		t.Fatalf("expected Usage tab hidden when configured to activity,git:\n%s", rendered)
	}
	// Shift+Tab cycles Activity -> Git -> Activity (skipping Usage).
	if m.ActiveTab() != TabActivity {
		t.Fatalf("expected Activity default, got %v", m.ActiveTab())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.ActiveTab() != TabGit {
		t.Fatalf("expected Git after shift+tab, got %v", m.ActiveTab())
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.ActiveTab() != TabActivity {
		t.Fatalf("expected wrap back to Activity, got %v", m.ActiveTab())
	}

	// Enable all three tabs and verify clicking Usage tab and h/l switching when FocusBottom.
	m.BottomTabs = parseBottomTabs("activity,git,usage")
	_ = m.RenderString()
	m.Update(tea.MouseClickMsg(tea.Mouse{
		Button: tea.MouseLeft,
		X:      m.bottomHits.usageStart + 1,
		Y:      m.bottomHits.y,
	}))
	if m.ActiveTab() != TabUsage || m.Focus != FocusBottom {
		t.Fatalf("expected Usage tab focused after click, got tab=%v focus=%v", m.ActiveTab(), m.Focus)
	}
	m.Update(tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.ActiveTab() != TabGit {
		t.Fatalf("expected Git after h in FocusBottom, got %v", m.ActiveTab())
	}
	m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	if m.ActiveTab() != TabUsage {
		t.Fatalf("expected Usage after l in FocusBottom, got %v", m.ActiveTab())
	}
}

func TestUsageTabNarrowWidthClampsWithinBorder(t *testing.T) {
	now := fixedNow()
	reset := now.Add(3*time.Hour + 20*time.Minute)
	m := makeTestModel(20, 16, nil)
	m.setActiveTab(TabUsage)
	m.usageLoaded = true
	m.UsageSnapshot = usage.Snapshot{
		Accounts: []usage.AccountUsage{
			{
				AccountID: "claude:very-long-account-name",
				Harness:   state.AgentClaude,
				Label:     "very-long-account-name",
				Plan:      "Max 20x",
				Stale:     true,
				Error:     "rate limited",
				Windows: []usage.QuotaWindow{
					{Name: "Gem 5h", UsedPercent: 72, ResetsAt: &reset},
				},
			},
		},
	}
	for i, line := range strings.Split(ansi.Strip(m.RenderString()), "\n") {
		if w := displayWidth(line); w > 20 {
			t.Fatalf("line %d overflowed width 20 (got %d): %q", i, w, line)
		}
	}
}

func TestAgentHarnessMetaLabel(t *testing.T) {
	m := makeTestModel(32, 16, nil)

	agents := []state.AgentType{
		state.AgentClaude,
		state.AgentCodex,
		state.AgentOpenCode,
		state.AgentCursor,
		state.AgentAgy,
	}

	for _, ag := range agents {
		lines := m.renderPaneRow(PaneItem{
			PaneID:       "%1",
			SessionTitle: "Session title",
			Branch:       "main",
			State: state.PaneState{
				Agent:  ag,
				Status: state.StatusRunning,
				Prompt: "Working on task",
			},
		}, 32, true)
		if len(lines) < 3 {
			t.Fatalf("%s: expected >= 3 lines, got %d", ag, len(lines))
		}
		line2Plain := ansi.Strip(lines[1])
		if !strings.HasPrefix(line2Plain, "    main") || !strings.HasSuffix(line2Plain, " "+ag.Label()) {
			t.Fatalf("%s: expected right-aligned harness label on Line 2, got %q", ag, line2Plain)
		}
		if displayWidth(line2Plain) != 32 {
			t.Fatalf("%s: expected exact width 32, got %d (%q)", ag, displayWidth(line2Plain), line2Plain)
		}
		// Muted gray (TextInactive = 244) and continuous selection background.
		if !strings.Contains(lines[1], "38;5;244") {
			t.Fatalf("%s: expected muted TextInactive color (244) in Line 2, got %q", ag, lines[1])
		}
		if strings.Contains(strings.TrimSuffix(lines[1], "\x1b[m"), "\x1b[m ") {
			t.Fatalf("%s: found unstyled space cutout in selected Line 2: %q", ag, lines[1])
		}
	}

	// Ports + harness combine cleanly on Line 2 and degrade gracefully on narrow widths.
	withPorts := m.renderPaneRow(PaneItem{
		PaneID:       "%2",
		SessionTitle: "Web app",
		Branch:       "main",
		Ports:        []int{3000, 5173},
		State:        state.PaneState{Agent: state.AgentClaude, Status: state.StatusRunning},
	}, 32, false)
	if got := ansi.Strip(withPorts[1]); got != "    main    :3000, 5173 · claude" {
		t.Fatalf("unexpected Line 2 with ports + harness: %q", got)
	}
	narrowPorts := m.renderPaneRow(PaneItem{
		PaneID:       "%2",
		SessionTitle: "Web app",
		Branch:       "feat/long-branch",
		Ports:        []int{3000, 5173},
		State:        state.PaneState{Agent: state.AgentOpenCode, Status: state.StatusRunning},
	}, 22, false)
	if got := ansi.Strip(narrowPorts[1]); displayWidth(got) != 22 || !strings.HasSuffix(got, "opencode") {
		t.Fatalf("expected narrow Line 2 width 22 ending with opencode, got %q (width=%d)", got, displayWidth(got))
	}

	// Without branch or ports, titled session still shows right-aligned harness on Line 2.
	noBranch := m.renderPaneRow(PaneItem{
		PaneID:       "%3",
		SessionTitle: "Non-git session",
		State:        state.PaneState{Agent: state.AgentCursor, Status: state.StatusIdle},
	}, 32, false)
	if len(noBranch) != 3 {
		t.Fatalf("expected 3 lines for non-git titled idle session, got %d", len(noBranch))
	}
	if got := ansi.Strip(noBranch[1]); !strings.HasSuffix(got, "cursor") || displayWidth(got) != 32 {
		t.Fatalf("expected right-aligned cursor on Line 2, got %q (width=%d)", got, displayWidth(got))
	}

	// Untitled session already shows agent name on Line 1, so Line 2 omits duplicate harness label.
	untitled := m.renderPaneRow(PaneItem{
		PaneID: "%4",
		Branch: "feat/cursor",
		State:  state.PaneState{Agent: state.AgentAgy, Status: state.StatusIdle},
	}, 32, false)
	if got := ansi.Strip(untitled[1]); strings.Contains(got, "agy") {
		t.Fatalf("expected no duplicate harness label on Line 2 for untitled session, got %q", got)
	}

	// Unknown agent does not add a harness label.
	unknown := m.renderPaneRow(PaneItem{
		PaneID:       "%5",
		SessionTitle: "Unknown",
		Branch:       "main",
		State:        state.PaneState{Agent: state.AgentUnknown, Status: state.StatusIdle},
	}, 32, false)
	if got := ansi.Strip(unknown[1]); strings.TrimSpace(got) != "main" {
		t.Fatalf("expected only branch for unknown agent, got %q", got)
	}
}

type recordingTmuxRunner struct {
	responses map[string]string
	calls     [][]string
}

func (r *recordingTmuxRunner) Run(_ context.Context, args ...string) (string, error) {
	cp := append([]string(nil), args...)
	r.calls = append(r.calls, cp)
	key := strings.Join(args, " ")
	for prefix, resp := range r.responses {
		if strings.HasPrefix(key, prefix) {
			return resp, nil
		}
	}
	return "", nil
}

type stubTerminalFocuser struct {
	targets []int
	current []int
}

func (f *stubTerminalFocuser) FocusClient(_ context.Context, target termfocus.Client, current *termfocus.Client) bool {
	f.targets = append(f.targets, target.PID)
	if current != nil {
		f.current = append(f.current, current.PID)
	}
	return true
}

func TestSidebarEnterAndClickFocusOtherTerminalUsingSelfPaneID(t *testing.T) {
	sep := "\x1f"
	runner := &recordingTmuxRunner{
		responses: map[string]string{
			"list-clients": strings.Join([]string{
				strings.Join([]string{"/dev/pts/0", "1001", "$0", "work", "100", "attached,focused,UTF-8"}, sep),
				strings.Join([]string{"/dev/pts/3", "2002", "$1", "other", "90", "attached,UTF-8"}, sep),
			}, "\n"),
			"display-message -p -t %10": "$0" + sep + "work",
		},
	}
	foc := &stubTerminalFocuser{}

	m := makeTestModel(32, 16, []RepoGroup{
		{
			Key:  "/work/other",
			Name: "other",
			Panes: []PaneItem{
				{
					PaneID:      "%7",
					SessionName: "other",
					WindowID:    "@5",
					RepoName:    "other",
					State:       state.PaneState{PaneID: "%7", Agent: state.AgentClaude, Status: state.StatusIdle},
				},
			},
		},
	})
	m.SelfPaneID = "%10"
	m.Tmux = &tmux.Client{
		Runner:  runner,
		Focuser: foc,
		Getenv:  func(string) string { return "" },
	}

	// Pressing Enter selects the remote pane and focuses its terminal without switch-client.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(foc.targets) != 1 || foc.targets[0] != 2002 || len(foc.current) != 1 || foc.current[0] != 1001 {
		t.Fatalf("Enter: expected target=2002 current=1001, got targets=%v current=%v", foc.targets, foc.current)
	}
	for _, call := range runner.calls {
		if call[0] == "switch-client" {
			t.Fatalf("Enter: unexpected switch-client: %v", runner.calls)
		}
	}

	// Clicking the pane row does the same.
	runner.calls = nil
	foc.targets = nil
	foc.current = nil
	_ = m.RenderString()
	if len(m.paneHits) == 0 {
		t.Fatal("expected pane hit target")
	}
	m.Update(tea.MouseClickMsg(tea.Mouse{
		Button: tea.MouseLeft,
		X:      2,
		Y:      m.paneHits[0].yStart,
	}))
	if len(foc.targets) != 1 || foc.targets[0] != 2002 || len(foc.current) != 1 || foc.current[0] != 1001 {
		t.Fatalf("Click: expected target=2002 current=1001, got targets=%v current=%v", foc.targets, foc.current)
	}
	for _, call := range runner.calls {
		if call[0] == "switch-client" {
			t.Fatalf("Click: unexpected switch-client: %v", runner.calls)
		}
	}
}

func TestPermissionBadgeOption(t *testing.T) {
	cases := []struct {
		raw        string
		defaultVal bool
		want       bool
	}{
		{"", false, false},
		{"", true, true},
		{"on", false, true},
		{"ON", false, true},
		{"true", false, true},
		{"1", false, true},
		{"yes", false, true},
		{"off", true, false},
		{"false", true, false},
		{"0", true, false},
		{"no", true, false},
		{"invalid", false, false},
		{"invalid", true, true},
	}
	for _, tc := range cases {
		if got := parseBoolOption(tc.raw, tc.defaultVal); got != tc.want {
			t.Errorf("parseBoolOption(%q, %v) = %v, want %v", tc.raw, tc.defaultVal, got, tc.want)
		}
	}

	// NewModel defaults ShowPermissionBadge to false and enables it via @sidebar_permission_badge.
	for _, tc := range []struct {
		name string
		opts string
		want bool
	}{
		{"unset", "", false},
		{"off", "@sidebar_permission_badge off\n", false},
		{"on", "@sidebar_permission_badge on\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tcClient := &tmux.Client{
				Runner: &recordingTmuxRunner{
					responses: map[string]string{
						"show-options -g": tc.opts,
					},
				},
			}
			m := NewModel(nil, tcClient, "%0", "dev")
			if m.ShowPermissionBadge != tc.want {
				t.Fatalf("ShowPermissionBadge = %v, want %v", m.ShowPermissionBadge, tc.want)
			}
		})
	}

	// Badges for all permission modes are hidden by default and rendered when enabled.
	modes := []struct {
		mode  state.PermissionMode
		badge string
	}{
		{state.PermAuto, "auto"},
		{state.PermPlan, "plan"},
		{state.PermAcceptEdits, "edit"},
		{state.PermDontAsk, "dontAsk"},
		{state.PermBypassPermissions, "!"},
		{state.PermDefer, "defer"},
	}
	for _, tc := range modes {
		pane := PaneItem{
			PaneID:       "%1",
			SessionTitle: "Session",
			State: state.PaneState{
				Agent:          state.AgentClaude,
				Status:         state.StatusIdle,
				PermissionMode: tc.mode,
			},
		}

		hidden := makeTestModel(32, 12, nil)
		hiddenLine := ansi.Strip(hidden.renderPaneRow(pane, 32, false)[0])
		if strings.Contains(hiddenLine, " "+tc.badge) {
			t.Errorf("mode %q: expected badge hidden by default, got %q", tc.mode, hiddenLine)
		}

		shown := makeTestModel(32, 12, nil)
		shown.ShowPermissionBadge = true
		shownLine := ansi.Strip(shown.renderPaneRow(pane, 32, false)[0])
		if !strings.Contains(shownLine, " "+tc.badge) {
			t.Errorf("mode %q: expected badge %q when enabled, got %q", tc.mode, tc.badge, shownLine)
		}
	}
}

func TestRefreshKeepsHighestAgentWhenSubprocessAgentRuns(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WritePane(&state.PaneState{
		PaneID:    "%1",
		Agent:     state.AgentClaude,
		SessionID: "claude-1",
		Status:    state.StatusRunning,
		Prompt:    "investigate issue",
		Cwd:       "/work/repo-a",
	}); err != nil {
		t.Fatal(err)
	}
	// Pane %2 has stale codex state even though claude is now the highest live agent.
	if err := store.WritePane(&state.PaneState{
		PaneID:    "%2",
		Agent:     state.AgentCodex,
		SessionID: "stale-codex",
		Status:    state.StatusIdle,
		Prompt:    "old codex prompt",
		Cwd:       "/work/repo-a",
	}); err != nil {
		t.Fatal(err)
	}

	sep := "\x1f"
	row := func(paneID, pid, cmd, title string) string {
		return strings.Join([]string{
			"main", "@1", "work", "1", paneID, "1", pid, cmd, "/work/repo-a", title, "0", "", "", "1",
		}, sep)
	}
	listOut := strings.Join([]string{
		row("%1", "1000", "claude", "codex 01955555"),
		row("%2", "2000", "claude", "claude"),
	}, "\n")

	snap := proc.ParsePS(`
1000 1 zsh -zsh
1001 1000 claude claude
1002 1001 bash bash -c codex --yolo exec review
1003 1002 codex codex --yolo exec review
2000 1 zsh -zsh
2001 2000 claude claude
2002 2001 bash bash -c codex exec helper
2003 2002 codex codex exec helper
`)

	m := NewModel(store, &tmux.Client{Runner: fakeTmuxRunner{listPanesOut: listOut}}, "", "test")
	defer m.Close()
	m.takeSnapshot = func(context.Context) (*proc.Snapshot, error) { return snap, nil }
	m.codexThreads = map[string]codexdaemon.Thread{
		"01955555-aaaa-bbbb-cccc-dddddddddddd": {
			ID:      "01955555-aaaa-bbbb-cccc-dddddddddddd",
			Name:    "Codex subprocess thread",
			Status:  state.StatusRunning,
			Preview: "review diff",
		},
	}

	res, ok := m.cmdRefresh(true)().(refreshResultMsg)
	if !ok {
		t.Fatalf("expected refreshResultMsg")
	}
	if len(res.groups) != 1 || len(res.groups[0].Panes) != 2 {
		t.Fatalf("expected 2 panes in 1 repo group, got %+v", res.groups)
	}

	byID := map[string]PaneItem{}
	for _, p := range res.groups[0].Panes {
		byID[p.PaneID] = p
	}

	// %1 must stay Claude (codex daemon thread mapping & subprocess --yolo must not hijack it).
	p1 := byID["%1"]
	if p1.State.Agent != state.AgentClaude || p1.State.SessionID != "claude-1" || p1.State.Prompt != "investigate issue" || p1.State.PermissionMode != state.PermDefault {
		t.Fatalf("pane %%1 should remain Claude without codex takeover: %+v", p1.State)
	}

	// %2 had stale codex state while claude is highest live process -> reconciled to Claude.
	p2 := byID["%2"]
	if p2.State.Agent != state.AgentClaude || p2.State.SessionID != "" || p2.State.Prompt != "" {
		t.Fatalf("pane %%2 should be reconciled to highest live agent (Claude): %+v", p2.State)
	}
}
