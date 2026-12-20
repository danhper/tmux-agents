package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/danhper/tmux-agents/internal/remote"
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

func TestRemotePanesWithoutAnAgentInThePicker(t *testing.T) {
	studio := remote.Host{Name: "studio", Connected: true}
	atlas := remote.Host{Name: "atlas", Connected: true}
	remoteItems := LoadRemoteOtherJumpItems([]remote.OtherPane{
		{Host: studio, PaneID: "%7", SessionName: "main", WindowName: "logs", WindowIndex: 4, PaneIndex: 1, Command: "tail", Cwd: "/Users/u/work/api"},
		{Host: atlas, PaneID: "%3", SessionName: "main", WindowName: "fish", Command: "fish", Title: "atlas", Cwd: "/home/u"},
		{Host: atlas, PaneID: "%4", Title: "only a title"},
		{Host: atlas, PaneID: "%5"},
	})
	if len(remoteItems) != 4 {
		t.Fatalf("items: %+v", remoteItems)
	}
	logs := remoteItems[0]
	if logs.IsAgent || logs.Title != "logs (tail)" || logs.RepoName != "api" || logs.Target() != "studio:%7" || logs.HostOffline {
		t.Fatalf("logs item: %+v", logs)
	}
	if remoteItems[1].Title != "fish" || remoteItems[2].Title != "only a title" || remoteItems[3].Title != "%5" {
		t.Fatalf("titles: %q %q %q", remoteItems[1].Title, remoteItems[2].Title, remoteItems[3].Title)
	}

	items := append([]JumpItem{
		{PaneID: "%10", SessionName: "z", Command: "fish", Title: "local shell"},
		{Host: "studio", PaneID: "%1", Title: "Remote agent", IsAgent: true, Agent: state.AgentCodex, Status: state.StatusIdle},
	}, remoteItems[:2]...)
	SortJumpItems(items)
	var order []string
	for _, it := range items {
		order = append(order, it.Host+it.PaneID)
	}
	// Agents, then this machine's panes, then each other machine's.
	if got, want := strings.Join(order, " "), "studio%1 %10 atlas%3 studio%7"; got != want {
		t.Fatalf("order %q, want %q", got, want)
	}

	if f := FilterJumpItems(items, "studio tail"); len(f) != 1 || f[0].PaneID != "%7" {
		t.Fatalf("filter by host and command: %+v", f)
	}

	m := NewJumpModel(items, nil)
	m.Width, m.Height = 90, 12
	if row := ansi.Strip(m.renderJumpRow(logs, 90, false)); !strings.Contains(row, "logs (tail)") || !strings.Contains(row, "api · main:4 · studio") {
		t.Fatalf("row: %q", row)
	}
}

// Two shells in the same session and directory used to produce identical rows.
func TestJumpRowsCarryTheTmuxAddress(t *testing.T) {
	shell := func(id string, window, pane int) JumpItem {
		return JumpItem{PaneID: id, SessionName: "8", WindowName: "fish", Command: "fish", RepoName: "api", Title: "fish",
			WindowIndex: window, PaneIndex: pane, Indexed: true}
	}
	items := []JumpItem{
		shell("%50", 5, 1),
		shell("%32", 3, 2), // shares window 3 with %31
		shell("%20", 2, 1),
		shell("%31", 3, 1),
		{PaneID: "%9", SessionName: "8", RepoName: "aaa", Title: "no numbers"},
	}
	SortJumpItems(items)
	var order []string
	for _, it := range items {
		order = append(order, it.PaneID)
	}
	// tmux's own order, and the item without numbers last.
	if got, want := strings.Join(order, " "), "%20 %31 %32 %50 %9"; got != want {
		t.Fatalf("order %q, want %q", got, want)
	}

	m := NewJumpModel(items, nil)
	meta := func(it JumpItem) string {
		row := strings.TrimSpace(ansi.Strip(m.renderJumpRow(it, 60, false)))
		return row[strings.LastIndex(row, "  ")+2:]
	}
	for i, want := range []string{"api · 8:2", "api · 8:3.1", "api · 8:3.2", "api · 8:5", "aaa · 8"} {
		if got := meta(items[i]); got != want {
			t.Errorf("row %d: %q, want %q", i, got, want)
		}
	}

	if f := FilterJumpItems(items, "8:5"); len(f) == 0 || f[0].PaneID != "%50" {
		t.Errorf("filter by address: %+v", f)
	}
}

func TestRemotePanesWithoutAnAgentCanBeTurnedOff(t *testing.T) {
	host := remote.Host{Name: "studio", Connected: true}
	agents := []remote.Pane{{Host: host, PaneID: "%1", State: state.PaneState{PaneID: "%1", Agent: state.AgentCodex}}}
	others := []remote.OtherPane{{Host: host, PaneID: "%2", Command: "fish"}}
	ids := func(opts map[string]string) string {
		var out []string
		for _, it := range RemoteJumpItems(agents, others, opts) {
			out = append(out, it.PaneID)
		}
		return strings.Join(out, " ")
	}
	const opt = "@sidebar_jump_remote_panes"
	if got := ids(nil); got != "%1 %2" {
		t.Errorf("unset: %q, want both panes", got)
	}
	if got := ids(map[string]string{opt: "on"}); got != "%1 %2" {
		t.Errorf("on: %q, want both panes", got)
	}
	if got := ids(map[string]string{opt: "off"}); got != "%1" {
		t.Errorf("off: %q, want the agent session only", got)
	}
	if got := ids(map[string]string{"@sidebar_remote": "off"}); got != "" {
		t.Errorf("@sidebar_remote off: %q, want no remote items", got)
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
