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
