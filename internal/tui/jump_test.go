package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/danhper/tmux-agents/internal/state"
)

func TestSortAndFilterJumpItemsRanksAgentsFirst(t *testing.T) {
	items := []JumpItem{
		{PaneID: "%10", SessionName: "0", WindowName: "baum-shell", RepoName: "baum-monorepo", Command: "fish", Title: "baum-shell (fish)", IsAgent: false},
		{PaneID: "%1", SessionName: "0", WindowName: "agy", RepoName: "tmux-agents", Branch: "main", Title: "Rewrite Project In Go", IsAgent: true, Agent: state.AgentAgy, Status: state.StatusIdle},
		{PaneID: "%2", SessionName: "0", WindowName: "agy", RepoName: "baum-monorepo", Branch: "main", Title: "Desktop App Code Cleanup", IsAgent: true, Agent: state.AgentAgy, Status: state.StatusRunning},
	}

	SortJumpItems(items)
	if items[0].PaneID != "%2" || items[1].PaneID != "%1" || items[2].PaneID != "%10" {
		t.Fatalf("expected running agent -> idle agent -> shell, got %+v", items)
	}

	// Query matching both agent and shell in baum-monorepo must rank agent first.
	filtered := FilterJumpItems(items, "baum")
	if len(filtered) != 2 || filtered[0].PaneID != "%2" || filtered[1].PaneID != "%10" {
		t.Fatalf("expected agent %%2 ranked ahead of shell %%10 for query 'baum', got %+v", filtered)
	}

	// Multi-token fuzzy query across repo + title.
	filtered = FilterJumpItems(items, "baum clean")
	if len(filtered) != 1 || filtered[0].PaneID != "%2" {
		t.Fatalf("expected %%2 for 'baum clean', got %+v", filtered)
	}

	// Can jump directly to non-agent shell pane too.
	filtered = FilterJumpItems(items, "fish")
	if len(filtered) != 1 || filtered[0].PaneID != "%10" {
		t.Fatalf("expected %%10 for 'fish', got %+v", filtered)
	}
}

func TestJumpModelInteractionAndSelection(t *testing.T) {
	items := []JumpItem{
		{PaneID: "%2", RepoName: "baum-monorepo", Branch: "main", Title: "Desktop App Code Cleanup", IsAgent: true, Agent: state.AgentAgy, Status: state.StatusRunning, Prompt: "Clean up desktop code"},
		{PaneID: "%1", RepoName: "tmux-agents", Branch: "main", Title: "Rewrite Project In Go", IsAgent: true, Agent: state.AgentAgy, Status: state.StatusIdle, Active: true},
		{PaneID: "%9", SessionName: "0", RepoName: "dotfiles", Command: "nvim", Title: "nvim", IsAgent: false},
	}
	m := NewJumpModel(items, nil)
	m.Width = 60
	m.Height = 10

	// Type "go" to narrow to Rewrite Project In Go.
	m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if len(m.Filtered) != 1 || m.Filtered[0].PaneID != "%1" {
		t.Fatalf("expected 1 match (%%1) for 'go', got %+v", m.Filtered)
	}

	plain := ansi.Strip(m.RenderString())
	if !strings.Contains(plain, "Rewrite Project In Go") || !strings.Contains(plain, "1/3") {
		t.Fatalf("unexpected jump render:\n%s", plain)
	}

	// Hit Enter to choose.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.Chosen == nil || m.Chosen.PaneID != "%1" {
		t.Fatalf("expected Chosen %%1, got %+v", m.Chosen)
	}
}

func TestJumpModelMultiLinePreview(t *testing.T) {
	items := []JumpItem{
		{
			PaneID:         "%1",
			RepoName:       "tmux-agents",
			Branch:         "main",
			Cwd:            "/home/daniel/workspace/organizations/danhper/tmux-agents",
			Title:          "Rewrite Project In Go",
			IsAgent:        true,
			Agent:          state.AgentAgy,
			Status:         state.StatusIdle,
			PromptSource:   "response",
			LatestResponse: "First sentence of a longer assistant response that wraps cleanly across multiple preview lines in the jump popup.",
		},
	}
	m := NewJumpModel(items, nil)
	m.Width = 50
	m.Height = 18

	plain := ansi.Strip(m.RenderString())
	if !strings.Contains(plain, "~/workspace/organizations/danhper/tmux-agents") {
		t.Fatalf("expected shortened cwd in preview, got:\n%s", plain)
	}
	if !strings.Contains(plain, "▷ First sentence") || !strings.Contains(plain, "multiple preview") || !strings.Contains(plain, "lines in the jump popup.") {
		t.Fatalf("expected multi-line wrapped response preview, got:\n%s", plain)
	}
}
