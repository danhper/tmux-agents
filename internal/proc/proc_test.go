package proc

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"slices"
	"testing"
	"time"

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

func TestNestedAgentsKeepHighestInTree(t *testing.T) {
	ps := `
100 1 zsh -zsh
101 100 claude claude --resume
102 101 sh /bin/sh -c tmux-agents hook claude activity-log
103 102 tmux-agents tmux-agents hook claude activity-log
110 101 bash bash -c codex --yolo exec review
111 110 codex codex --yolo exec review
112 111 sh /bin/sh -c tmux-agents hook codex stop
113 112 tmux-agents tmux-agents hook codex stop
120 101 bash bash -c claude -p summarize
121 120 claude claude -p summarize
122 121 sh /bin/sh -c tmux-agents hook claude session-end
123 122 tmux-agents tmux-agents hook claude session-end
130 111 bash bash -c claude -p nested-again
131 130 claude claude -p nested-again
132 131 tmux-agents tmux-agents hook claude stop
200 1 zsh -zsh
201 200 codex codex
202 201 bash bash -c claude rc
203 202 claude claude rc
204 201 bash bash -c codex --yolo exec sub
205 204 codex codex --yolo exec sub
206 205 tmux-agents tmux-agents hook codex stop
300 1 fish /opt/homebrew/bin/fish
301 300 /opt/homebrew/Ca /opt/homebrew/Caskroom/antigravity-cli/1.5.31/antigravity --mode auto
302 301 zsh zsh -c claude -p test
303 302 claude claude -p test
304 303 tmux-agents tmux-agents hook claude user-prompt-submit
400 1 zsh -zsh
401 400 node node /usr/local/bin/codex --full-auto
402 401 codex codex --full-auto
403 402 sh /bin/sh -c tmux-agents hook codex stop
404 403 tmux-agents tmux-agents hook codex stop
405 402 bash bash -c codex exec inner
406 405 codex codex exec inner
407 406 tmux-agents tmux-agents hook codex stop
500 1 zsh -zsh
501 500 codex codex --no-daemon
502 501 bash bash -c codex exec child
503 502 codex codex exec child
600 1 zsh -zsh
601 600 claude claude
602 601 tmux tmux new-session
603 602 zsh -zsh
604 603 codex codex
605 604 tmux-agents tmux-agents hook codex stop
`
	snap := ParsePS(ps)

	// 1. Claude launching codex & nested claude: claude stays highest; codex daemon & permission ignored.
	if got := snap.DetectAgent(100); got != state.AgentClaude {
		t.Fatalf("DetectAgent(100) = %q, want claude", got)
	}
	if snap.HasCodexDaemonClient(100) {
		t.Fatal("HasCodexDaemonClient(100) should be false when claude is highest")
	}
	if mode := snap.InferPermissionMode(100, state.AgentCodex); mode != state.PermDefault {
		t.Fatalf("InferPermissionMode(100, codex) = %q, want default", mode)
	}
	if snap.IsNestedAgent(100, 103, state.AgentClaude) {
		t.Fatal("top-level claude hook 103 should not be flagged nested")
	}
	if !snap.IsNestedAgent(100, 113, state.AgentCodex) {
		t.Fatal("codex subprocess hook 113 under claude must be flagged nested")
	}
	if !snap.IsNestedAgent(100, 123, state.AgentClaude) {
		t.Fatal("nested claude -p hook 123 under claude must be flagged nested")
	}
	if !snap.IsNestedAgent(100, 132, state.AgentClaude) {
		t.Fatal("3-level claude->codex->claude hook 132 must be flagged nested")
	}

	// 2. Codex launching claude rc & nested codex --yolo: codex stays highest, no RC exclusion, no child --yolo leak.
	if got := snap.DetectAgent(200); got != state.AgentCodex {
		t.Fatalf("DetectAgent(200) = %q, want codex", got)
	}
	if snap.HasClaudeRemoteControl(200) {
		t.Fatal("HasClaudeRemoteControl(200) should be false when codex is above claude rc")
	}
	if !snap.HasCodexDaemonClient(200) {
		t.Fatal("HasCodexDaemonClient(200) should be true for top-level codex")
	}
	if mode := snap.InferPermissionMode(200, state.AgentCodex); mode != state.PermDefault {
		t.Fatalf("InferPermissionMode(200, codex) = %q, want default (must ignore nested --yolo)", mode)
	}
	if !snap.IsNestedAgent(200, 206, state.AgentCodex) {
		t.Fatal("nested codex hook 206 under codex must be flagged nested")
	}

	// 3. Homebrew cask `antigravity` binary classified as agy and stays highest over subprocess claude.
	if got := snap.DetectAgent(300); got != state.AgentAgy {
		t.Fatalf("DetectAgent(300) = %q, want agy", got)
	}
	if mode := snap.InferPermissionMode(300, state.AgentAgy); mode != state.PermAuto {
		t.Fatalf("InferPermissionMode(300, agy) = %q, want auto", mode)
	}
	if !snap.IsNestedAgent(300, 304, state.AgentClaude) {
		t.Fatal("claude subprocess hook 304 under antigravity must be flagged nested")
	}

	// 4. Direct wrapper (`node /usr/local/bin/codex` -> `codex`) counts as ONE top-level instance,
	// while a subprocess `codex exec` launched via bash below it is nested.
	if got := snap.DetectAgent(400); got != state.AgentCodex {
		t.Fatalf("DetectAgent(400) = %q, want codex", got)
	}
	if !snap.HasCodexDaemonClient(400) {
		t.Fatal("HasCodexDaemonClient(400) should be true for wrapped codex")
	}
	if mode := snap.InferPermissionMode(400, state.AgentCodex); mode != state.PermAuto {
		t.Fatalf("InferPermissionMode(400, codex) = %q, want auto", mode)
	}
	if snap.IsNestedAgent(400, 404, state.AgentCodex) {
		t.Fatal("wrapped top-level codex hook 404 must NOT be flagged nested")
	}
	if !snap.IsNestedAgent(400, 407, state.AgentCodex) {
		t.Fatal("subprocess codex hook 407 below wrapped codex must be flagged nested")
	}

	// 5. Top-level `codex --no-daemon` launching a child `codex` without `--no-daemon` stays non-daemon.
	if snap.HasCodexDaemonClient(500) {
		t.Fatal("HasCodexDaemonClient(500) should ignore nested codex under codex --no-daemon")
	}

	// 6. Nested tmux server stops ancestor walk so an outer claude does not block inner codex.
	if snap.IsNestedAgent(0, 605, state.AgentCodex) {
		t.Fatal("codex inside a nested tmux server should not be flagged nested by outer claude")
	}
}

func TestReadAncestorsSelf(t *testing.T) {
	chain := ReadAncestors(os.Getpid())
	if len(chain) == 0 {
		t.Fatal("expected non-empty ancestor chain for current process")
	}
	if last := chain[len(chain)-1]; last.PID != os.Getpid() {
		t.Fatalf("last entry PID = %d, want %d", last.PID, os.Getpid())
	}
	for _, e := range chain {
		if isTmuxProcess(e) {
			t.Fatalf("ReadAncestors should stop before tmux server, got %+v", chain)
		}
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

type fakeFileInfo struct {
	name string
	mode fs.FileMode
	dir  bool
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.dir }
func (f fakeFileInfo) Sys() any           { return nil }

func TestResolveLsofBinary(t *testing.T) {
	notFound := func(string) (string, error) { return "", errors.New("not found") }
	noStat := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }

	// Prefers PATH when present.
	got := resolveLsofBinary(func(string) (string, error) { return "/custom/lsof", nil }, noStat)
	if got != "/custom/lsof" {
		t.Fatalf("resolveLsofBinary (in PATH) = %q, want /custom/lsof", got)
	}

	// Falls back to /usr/sbin/lsof when PATH omits sbin (e.g. macOS tmux).
	got = resolveLsofBinary(notFound, func(p string) (os.FileInfo, error) {
		if p == "/usr/sbin/lsof" {
			return fakeFileInfo{name: "lsof", mode: 0o755}, nil
		}
		return nil, os.ErrNotExist
	})
	if got != "/usr/sbin/lsof" {
		t.Fatalf("resolveLsofBinary (fallback) = %q, want /usr/sbin/lsof", got)
	}

	// Skips directories and non-executable files.
	got = resolveLsofBinary(notFound, func(p string) (os.FileInfo, error) {
		switch p {
		case "/usr/sbin/lsof":
			return fakeFileInfo{name: "lsof", mode: 0o755, dir: true}, nil
		case "/sbin/lsof":
			return fakeFileInfo{name: "lsof", mode: 0o644}, nil
		case "/usr/bin/lsof":
			return fakeFileInfo{name: "lsof", mode: 0o755}, nil
		}
		return nil, os.ErrNotExist
	})
	if got != "/usr/bin/lsof" {
		t.Fatalf("resolveLsofBinary (skip non-exec/dir) = %q, want /usr/bin/lsof", got)
	}

	// Returns empty string when lsof is unavailable everywhere.
	if got := resolveLsofBinary(notFound, noStat); got != "" {
		t.Fatalf("resolveLsofBinary (missing) = %q, want empty", got)
	}
}

func TestListeningPortsByPIDWithoutSbinInPATH(t *testing.T) {
	if _, err := os.Stat("/usr/sbin/lsof"); err != nil {
		t.Skip("/usr/sbin/lsof not present on this host")
	}
	t.Setenv("PATH", "/bin:/usr/bin")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	port := ln.Addr().(*net.TCPAddr).Port

	byPID := ListeningPortsByPID(context.Background())
	if !slices.Contains(byPID[os.Getpid()], port) {
		t.Fatalf("ListeningPortsByPID()[%d] = %v, want it to contain %d", os.Getpid(), byPID[os.Getpid()], port)
	}
}
