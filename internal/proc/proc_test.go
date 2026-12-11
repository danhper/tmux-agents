package proc

import (
	"slices"
	"testing"

	"github.com/danhper/tmux-agents/internal/state"
)

func TestSnapshotAgentDetectionAndClaudeRC(t *testing.T) {
	ps := `
100 1 zsh -zsh
101 100 claude claude rc
200 1 zsh -zsh
201 200 claude claude --resume
202 201 claude claude rc
300 1 zsh -zsh
301 300 MainThread /usr/local/bin/cursor-agent --auto-review
400 1 zsh -zsh
401 400 agy agy --mode plan --mode accept-edits
500 1 zsh -zsh
501 500 codex codex --full-auto
600 1 zsh -zsh
601 600 codex codex --no-daemon
`
	snap := ParsePS(ps)

	if got := snap.DetectAgent(100); got != state.AgentUnknown {
		t.Fatalf("claude rc should not register as active agent, got %q", got)
	}
	if !snap.HasClaudeRemoteControl(100) {
		t.Fatal("expected HasClaudeRemoteControl(100) == true")
	}

	// Interactive claude spawning rc child should NOT be flagged as rc-only.
	if got := snap.DetectAgent(200); got != state.AgentClaude {
		t.Fatalf("expected interactive claude, got %q", got)
	}
	if snap.HasClaudeRemoteControl(200) {
		t.Fatal("interactive claude ancestor should stop rc detection")
	}

	if got := snap.DetectAgent(300); got != state.AgentCursor {
		t.Fatalf("expected cursor via argv[0], got %q", got)
	}
	if mode := snap.InferPermissionMode(300, state.AgentCursor); mode != state.PermAuto {
		t.Fatalf("expected auto mode for cursor, got %q", mode)
	}

	if got := snap.DetectAgent(400); got != state.AgentAgy {
		t.Fatalf("expected agy, got %q", got)
	}
	if mode := snap.InferPermissionMode(400, state.AgentAgy); mode != state.PermAcceptEdits {
		t.Fatalf("expected last --mode flag (acceptEdits) for agy, got %q", mode)
	}

	if !snap.HasCodexDaemonClient(500) {
		t.Fatal("expected codex daemon client for 500")
	}
	if snap.HasCodexDaemonClient(600) {
		t.Fatal("expected --no-daemon excluded from codex daemon client")
	}
	if mode := snap.InferPermissionMode(500, state.AgentCodex); mode != state.PermAuto {
		t.Fatalf("expected full-auto -> auto, got %q", mode)
	}

	if !snap.IsDescendant(100, 101) || snap.IsDescendant(200, 101) {
		t.Fatal("IsDescendant mismatch")
	}
}

func TestParseLsofPortsAndPanePorts(t *testing.T) {
	ps := `
10 1 zsh -zsh
11 10 node node server.js
12 11 python python -m http.server 8000
13 10 claude claude
14 13 node node mcp-helper.js
`
	lsof := "p11\nn*:3000\nn127.0.0.1:3000\np12\nn[::1]:8000\np13\nn127.0.0.1:9999\np14\nn127.0.0.1:44935\n"
	snap := ParsePS(ps)
	byPID := ParseLsofPorts(lsof)
	got := snap.PanePorts(10, byPID)
	want := []int{3000, 8000}
	if !slices.Equal(got, want) {
		t.Fatalf("PanePorts = %v, want %v", got, want)
	}
}
