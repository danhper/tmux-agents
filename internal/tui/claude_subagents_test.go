package tui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
)

func TestReconcileClaudeSubagentsViaTranscriptAndFallback(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	cfgDir := t.TempDir()
	cwd := "/Users/daniel/workspace/organizations/danhper/isess"
	sessionID := "99208758-f439-43d7-8385-6d0c46e47e2b"
	projDir := filepath.Join(cfgDir, "projects", encodeClaudeProjectDir(cwd))
	subagentsDir := filepath.Join(projDir, sessionID, "subagents")
	if err := os.MkdirAll(subagentsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	writeMeta := func(id, content string, mtime time.Time) {
		t.Helper()
		p := filepath.Join(subagentsDir, "agent-"+id+".meta.json")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	t0 := time.Unix(1_700_000_000, 0)
	// Legacy stuck subagent (StartedAt == 0) finished on disk.
	writeMeta("aff0dee75c9b1ea09", `{"agentType":"general-purpose","finished":true}`, t0)
	// Subagent with StartedAt <= mtime finished on disk.
	writeMeta("ab401a3042c80802b", `{"agentType":"general-purpose","finished":true}`, t0.Add(10*time.Second))
	// Resumed subagent whose old meta.json predates its new StartedAt must NOT be pruned.
	writeMeta("aresumed123456789", `{"agentType":"general-purpose","finished":true}`, t0)
	// Active subagent with finished: false must NOT be pruned.
	writeMeta("aactive0123456789", `{"agentType":"general-purpose","finished":false}`, t0.Add(20*time.Second))

	ps, err := store.UpdatePane("%251", func(p *state.PaneState) {
		p.Agent = state.AgentClaude
		p.Status = state.StatusRunning
		p.Cwd = cwd
		p.ClaudeConfigDir = cfgDir
		p.SessionID = sessionID
		p.StartedAt = t0.Unix()
		p.ParentRunning = false
		p.Subagents = []state.Subagent{
			{ID: "aff0dee75c9b1ea09", Type: "general-purpose"},
			{ID: "ab401a3042c80802b", Type: "general-purpose", StartedAt: t0.Unix()},
			{ID: "aresumed123456789", Type: "general-purpose", StartedAt: t0.Add(30 * time.Second).Unix()},
			{ID: "aactive0123456789", Type: "general-purpose", StartedAt: t0.Unix()},
			{ID: "anometa0123456789", Type: "general-purpose", StartedAt: t0.Unix()},
		}
	})
	if err != nil {
		t.Fatal(err)
	}

	reconcileClaudeSubagents(store, "%251", ps)

	if ps.Status != state.StatusRunning {
		t.Fatalf("expected pane still running with 3 remaining subagents, got %+v", ps)
	}
	if len(ps.Subagents) != 3 {
		t.Fatalf("expected 3 remaining subagents, got %+v", ps.Subagents)
	}
	wantRemaining := []string{"aresumed123456789", "aactive0123456789", "anometa0123456789"}
	for i, want := range wantRemaining {
		if ps.Subagents[i].ID != want {
			t.Fatalf("remaining[%d] = %q, want %q (all: %+v)", i, ps.Subagents[i].ID, want, ps.Subagents)
		}
	}

	// Now finish the remaining three and use TranscriptPath lookup; pane should transition to idle.
	tFinish := t0.Add(60 * time.Second)
	for _, id := range wantRemaining {
		writeMeta(id, `{"agentType":"general-purpose","finished":true}`, tFinish)
	}
	ps, err = store.UpdatePane("%251", func(p *state.PaneState) {
		p.TranscriptPath = filepath.Join(projDir, sessionID+".jsonl")
		p.ClaudeConfigDir = "/nonexistent"
		p.PendingWorktreeRemove = true
		p.Worktree = &state.WorktreeMeta{Name: "wt"}
	})
	if err != nil {
		t.Fatal(err)
	}

	reconcileClaudeSubagents(store, "%251", ps)

	if len(ps.Subagents) != 0 || ps.Status != state.StatusIdle || ps.StartedAt != 0 || ps.Worktree != nil || ps.PendingWorktreeRemove {
		t.Fatalf("expected pane idle with subagents & worktree cleared, got %+v", ps)
	}
	stored, _ := store.ReadPane("%251")
	if stored == nil || len(stored.Subagents) != 0 || stored.Status != state.StatusIdle {
		t.Fatalf("expected persisted pane state updated to idle, got %+v", stored)
	}
}
