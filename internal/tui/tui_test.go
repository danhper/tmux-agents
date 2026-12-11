package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/danhper/tmux-agents/internal/gitinfo"
	"github.com/danhper/tmux-agents/internal/goldentest"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/theme"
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
	m := makeTestModel(32, 12, nil)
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
		t.Fatalf("expected line1 prefix to be styled, got %q", line1)
	}
	// Every reset (\x1b[m) before the end of the line must immediately open another SGR sequence,
	// leaving no unstyled spaces (cutouts) in the selection background.
	trimmed := strings.TrimSuffix(line1, "\x1b[m")
	if strings.Contains(trimmed, "\x1b[m ") {
		t.Fatalf("found unstyled space cutout in selected row line1: %q", line1)
	}
	if !strings.Contains(line1, "48;5;236") {
		t.Fatalf("expected default SelectionBg (236) in line1, got %q", line1)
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
