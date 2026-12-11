package state

import (
	"fmt"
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
