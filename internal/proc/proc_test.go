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
