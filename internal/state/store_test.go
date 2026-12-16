package state

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestStoreReadWriteAndActivityTrim(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	ps, err := s.UpdatePane("%12", func(p *PaneState) {
		p.Agent = AgentClaude
		p.Status = StatusRunning
		p.Cwd = "/work/repo"
		p.Prompt = "fix tests"
	})
	if err != nil {
		t.Fatalf("UpdatePane: %v", err)
	}
	if ps.PaneID != "%12" || ps.Agent != AgentClaude {
		t.Fatalf("unexpected pane state: %+v", ps)
	}

	got, err := s.ReadPane("%12")
	if err != nil || got == nil {
		t.Fatalf("ReadPane: err=%v got=%v", err, got)
	}
	if got.Prompt != "fix tests" || got.Status != StatusRunning {
		t.Fatalf("unexpected persisted state: %+v", got)
	}

	all, err := s.ReadAllPanes()
	if err != nil || len(all) != 1 {
		t.Fatalf("ReadAllPanes: err=%v len=%d", err, len(all))
	}

	for i := range TrimActivityThreshold + 5 {
		if err := s.AppendActivity("%12", ActivityEntry{
			Timestamp: int64(1000 + i),
			Tool:      "Bash",
			Label:     fmt.Sprintf("cmd-%d", i),
		}); err != nil {
			t.Fatalf("AppendActivity %d: %v", i, err)
		}
	}
	entries, err := s.ReadActivity("%12")
	if err != nil {
		t.Fatalf("ReadActivity: %v", err)
	}
	if len(entries) > TrimActivityThreshold {
		t.Fatalf("expected activity trimmed to <= %d, got %d", TrimActivityThreshold, len(entries))
	}
	last := entries[len(entries)-1]
	if last.Label != fmt.Sprintf("cmd-%d", TrimActivityThreshold+4) {
		t.Fatalf("unexpected last entry: %+v", last)
	}

	if err := s.DeletePane("%12"); err != nil {
		t.Fatalf("DeletePane: %v", err)
	}
	if got, _ := s.ReadPane("%12"); got != nil {
		t.Fatalf("expected deleted pane to return nil, got %+v", got)
	}
}

func TestExtractTaskProgressRespectsReset(t *testing.T) {
	entries := []ActivityEntry{
		{Timestamp: 1, Tool: "TaskCreate", TaskID: "1", TaskSubject: "old", TaskStatus: "pending"},
		{Timestamp: 2, TaskReset: true},
		{Timestamp: 3, Tool: "TaskCreate", TaskID: "2", TaskSubject: "build", TaskStatus: "pending"},
		{Timestamp: 4, Tool: "TaskCreate", TaskID: "3", TaskSubject: "test", TaskStatus: "pending"},
		{Timestamp: 5, Tool: "TaskUpdate", TaskID: "2", TaskStatus: "completed"},
		{Timestamp: 6, Tool: "TaskUpdate", TaskID: "3", TaskStatus: "in_progress"},
	}
	tp := ExtractTaskProgress(entries)
	if tp == nil {
		t.Fatal("expected non-nil TaskProgress")
	}
	if tp.Completed != 1 || tp.InProgress != 1 || tp.Pending != 0 || len(tp.Tasks) != 2 {
		t.Fatalf("unexpected TaskProgress: %+v", tp)
	}
}

func TestWatcherNotifiesOnWrite(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	w, err := Watch(s)
	if err != nil {
		t.Fatalf("Watch: %v", err)
	}
	defer func() { _ = w.Close() }()

	if _, err := s.UpdatePane("%1", func(p *PaneState) {
		p.Status = StatusIdle
	}); err != nil {
		t.Fatalf("UpdatePane: %v", err)
	}

	select {
	case <-w.Events():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for fsnotify event")
	}
}

func TestResolveWorkspaceCwd(t *testing.T) {
	workspaces := []string{
		"/work/org/baum-monorepo",
		"/work/org/tmux-agents",
	}

	tests := []struct {
		name       string
		panePath   string
		hookCwd    string
		workspaces []string
		want       string
	}{
		{
			name:       "matches second workspace by exact pane path",
			panePath:   "/work/org/tmux-agents",
			hookCwd:    "/work/org/baum-monorepo",
			workspaces: workspaces,
			want:       "/work/org/tmux-agents",
		},
		{
			name:       "matches workspace containing pane subdirectory",
			panePath:   "/work/org/tmux-agents/internal/tui",
			hookCwd:    "/work/org/baum-monorepo",
			workspaces: workspaces,
			want:       "/work/org/tmux-agents",
		},
		{
			name:       "does not false-match sibling prefix",
			panePath:   "/work/org/tmux-agents-v2",
			hookCwd:    "/work/org/baum-monorepo",
			workspaces: workspaces,
			want:       "/work/org/baum-monorepo",
		},
		{
			name:       "prefers longest nested workspace",
			panePath:   "/work/mono/sub/pkg",
			hookCwd:    "/work/mono",
			workspaces: []string{"/work/mono", "/work/mono/sub"},
			want:       "/work/mono/sub",
		},
		{
			name:       "falls back to hookCwd when pane path is parent of workspace",
			panePath:   "/work",
			hookCwd:    "/work/org/baum-monorepo",
			workspaces: workspaces,
			want:       "/work/org/baum-monorepo",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveWorkspaceCwd(tc.panePath, tc.hookCwd, tc.workspaces); got != tc.want {
				t.Fatalf("ResolveWorkspaceCwd(%q, %q, %v) = %q, want %q", tc.panePath, tc.hookCwd, tc.workspaces, got, tc.want)
			}
		})
	}
}

func TestStoreConcurrentUpdatePaneSerializesSubagents(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	const count = 40
	var addWG sync.WaitGroup
	for i := range count {
		id := fmt.Sprintf("agent-%02d", i)
		addWG.Add(1)
		go func() {
			defer addWG.Done()
			if _, err := s.UpdatePane("%99", func(p *PaneState) {
				p.Subagents = append(p.Subagents, Subagent{ID: id, Type: "general-purpose"})
			}); err != nil {
				t.Errorf("add %s: %v", id, err)
			}
		}()
	}
	addWG.Wait()

	ps, err := s.ReadPane("%99")
	if err != nil || ps == nil {
		t.Fatalf("ReadPane after adds: err=%v ps=%v", err, ps)
	}
	if len(ps.Subagents) != count {
		t.Fatalf("expected %d subagents after concurrent adds, got %d", count, len(ps.Subagents))
	}

	var rmWG sync.WaitGroup
	for i := range count {
		id := fmt.Sprintf("agent-%02d", i)
		rmWG.Add(1)
		go func() {
			defer rmWG.Done()
			if _, err := s.UpdatePane("%99", func(p *PaneState) {
				next := p.Subagents[:0]
				for _, sa := range p.Subagents {
					if sa.ID != id {
						next = append(next, sa)
					}
				}
				p.Subagents = next
			}); err != nil {
				t.Errorf("remove %s: %v", id, err)
			}
		}()
	}
	rmWG.Wait()

	ps, err = s.ReadPane("%99")
	if err != nil || ps == nil {
		t.Fatalf("ReadPane after removes: err=%v ps=%v", err, ps)
	}
	if len(ps.Subagents) != 0 {
		t.Fatalf("expected 0 subagents after concurrent removes, got %+v", ps.Subagents)
	}
}

func TestStoreDeletePaneIfAndPruneDeadPanes(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := s.UpdatePane("%10", func(p *PaneState) {
		p.Subagents = []Subagent{{ID: "sa-1", Type: "general-purpose"}}
	}); err != nil {
		t.Fatalf("UpdatePane: %v", err)
	}

	deleted, err := s.DeletePaneIf("%10", func(ps *PaneState) bool {
		return ps == nil || len(ps.Subagents) == 0
	})
	if err != nil || deleted {
		t.Fatalf("expected DeletePaneIf to preserve pane with active subagent, got deleted=%v err=%v", deleted, err)
	}

	s.PruneDeadPanes(map[string]bool{"%20": true})
	if ps, _ := s.ReadPane("%10"); ps != nil {
		t.Fatalf("expected dead pane pruned, got %+v", ps)
	}
	if _, err := os.Stat(filepath.Join(dir, "locks", "_10.pane.lock")); !os.IsNotExist(err) {
		t.Fatalf("expected dead pane lock pruned, stat err=%v", err)
	}
}

func TestSetSessionTitle(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// A pane with no state gets none because of a title.
	if wrote, err := store.SetSessionTitle("%1", "s1", "Fix the login page"); err != nil || wrote {
		t.Fatalf("no state: wrote=%v err=%v", wrote, err)
	}
	if ps, _ := store.ReadPane("%1"); ps != nil {
		t.Fatalf("a state file was created: %+v", ps)
	}

	if err := store.WritePane(&PaneState{PaneID: "%1", Agent: AgentClaude, SessionID: "s1", Prompt: "fix it", UpdatedAt: 5}); err != nil {
		t.Fatal(err)
	}
	// A title found for another session is not this pane's.
	if wrote, _ := store.SetSessionTitle("%1", "s0", "Old session"); wrote {
		t.Fatal("the title of another session was stored")
	}
	if wrote, err := store.SetSessionTitle("%1", "s1", "Fix the login page"); err != nil || !wrote {
		t.Fatalf("first title: wrote=%v err=%v", wrote, err)
	}
	ps, _ := store.ReadPane("%1")
	if ps.SessionTitle != "Fix the login page" || ps.Prompt != "fix it" || ps.UpdatedAt <= 5 {
		t.Fatalf("after the first title: %+v", ps)
	}

	// The same title again leaves the file alone, so that many sidebars finding
	// the same title do not rewrite it in turn.
	before, err := os.Stat(store.panePath("%1"))
	if err != nil {
		t.Fatal(err)
	}
	if wrote, _ := store.SetSessionTitle("%1", "s1", "Fix the login page"); wrote {
		t.Fatal("an unchanged title was written again")
	}
	after, _ := os.Stat(store.panePath("%1"))
	if !os.SameFile(before, after) {
		t.Fatal("the state file was replaced for an unchanged title")
	}

	if wrote, _ := store.SetSessionTitle("%1", "s1", "Login page redesign"); !wrote {
		t.Fatal("a renamed session was not stored")
	}
	if ps, _ := store.ReadPane("%1"); ps.SessionTitle != "Login page redesign" {
		t.Fatalf("after the rename: %+v", ps)
	}
}
