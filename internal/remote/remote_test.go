package remote

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
)

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, path, string(data))
}

func writeRaw(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

type pane = map[string]any

func hostDoc(name string, connected bool, panes ...pane) map[string]any {
	return map[string]any{"host": name, "connected": connected, "last_seen": 1797350000, "panes": panes}
}

func hp(id, cmd, path string, extra map[string]any) pane {
	p := pane{"id": id, "session": "main", "window": "api", "command": cmd, "path": path}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func mirrorPane(t *testing.T, dir, host, server string, ps state.PaneState, entries ...state.ActivityEntry) {
	t.Helper()
	base := filepath.Join(dir, "mirror", host, "tmux-agents", server)
	writeJSON(t, filepath.Join(base, "panes", state.EncodePaneID(ps.PaneID)+".json"), ps)
	for _, e := range entries {
		data, _ := json.Marshal(e)
		path := filepath.Join(base, "activity", state.EncodePaneID(ps.PaneID)+".jsonl")
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			if os.IsNotExist(err) {
				_ = os.MkdirAll(filepath.Dir(path), 0o755)
				f, err = os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		_, _ = f.Write(append(data, '\n'))
		_ = f.Close()
	}
}

func TestDir(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := Dir(env(map[string]string{"TELEPANE_RUNTIME_DIR": "/x/tp/", "XDG_RUNTIME_DIR": "/run/u"})); got != "/x/tp" {
		t.Fatalf("override: %q", got)
	}
	if got := Dir(env(map[string]string{"XDG_RUNTIME_DIR": "/run/u"})); got != "/run/u/telepane" {
		t.Fatalf("xdg: %q", got)
	}
	// Without a runtime directory telepane uses the user cache directory, so
	// that TMPDIR, which differs between a service and an ssh login on macOS,
	// has no say.
	wantCache := "/home/u/.cache/telepane"
	if runtime.GOOS == "darwin" {
		wantCache = "/home/u/Library/Caches/telepane"
	}
	if got := Dir(env(map[string]string{"HOME": "/home/u", "TMPDIR": "/elsewhere"})); got != wantCache {
		t.Fatalf("cache dir: %q, want %q", got, wantCache)
	}
	if got := Dir(env(nil)); filepath.Dir(got) != filepath.Clean(os.TempDir()) || filepath.Base(got) == "telepane" {
		t.Fatalf("fallback: %q", got)
	}
}

func TestLoadMissingDir(t *testing.T) {
	panes, hosts, err := Load(filepath.Join(t.TempDir(), "nope"))
	if err != nil || panes != nil || hosts != nil {
		t.Fatalf("got %v %v %v", panes, hosts, err)
	}
}

func TestLoadRules(t *testing.T) {
	dir := t.TempDir()
	writeJSON(t, filepath.Join(dir, "hosts", "atlas.json"), hostDoc("atlas", true,
		hp("%1", "claude", "/home/u/api", nil),
		hp("%2", "node", "/home/u/web", nil),                                                                      // codex, listed
		hp("%3", "zsh", "/home/u/shell", nil),                                                                     // codex back at a shell: skipped
		hp("%4", "zsh", "/home/u/claude-shell", nil),                                                              // claude at a shell: kept
		hp("%5", "claude", "/home/u/dead", map[string]any{"dead": true}),                                          // dead: skipped
		hp("%6", "claude", "/home/u/side", map[string]any{"options": map[string]string{"@pane_role": "sidebar"}}), // sidebar
		hp("%7", "claude", "/home/u/nostate", nil),                                                                // no mirrored state
		hp("%9", "claude", "/home/u/multi", nil),                                                                  // stale + fresh server keys
	))
	writeJSON(t, filepath.Join(dir, "hosts", "gone.json"), map[string]any{
		"host": "gone", "connected": false, "error": "dial tcp: refused", "last_seen": 1797340000,
		"panes": []pane{hp("%1", "claude", "/home/u/old", nil)},
	})
	writeRaw(t, filepath.Join(dir, "hosts", "broken.json"), "{not json")
	writeRaw(t, filepath.Join(dir, "hosts", "README.txt"), "ignored")

	ps := func(id string, agent state.AgentType, updated int64, cwd string) state.PaneState {
		return state.PaneState{PaneID: id, Agent: agent, Status: state.StatusRunning, Cwd: cwd, UpdatedAt: updated, RepoName: "api"}
	}
	mirrorPane(t, dir, "atlas", "k1", ps("%1", state.AgentClaude, 10, "/home/u/api"),
		state.ActivityEntry{Timestamp: 1, Tool: "Read", Label: "a.go"}, state.ActivityEntry{Timestamp: 2, Tool: "Bash", Label: "ls"})
	mirrorPane(t, dir, "atlas", "k1", ps("%2", state.AgentCodex, 10, "/home/u/web"))
	mirrorPane(t, dir, "atlas", "k1", ps("%3", state.AgentCodex, 10, "/home/u/shell"))
	mirrorPane(t, dir, "atlas", "k1", ps("%4", state.AgentClaude, 10, "/home/u/claude-shell"))
	mirrorPane(t, dir, "atlas", "k1", ps("%5", state.AgentClaude, 10, "/home/u/dead"))
	mirrorPane(t, dir, "atlas", "k1", ps("%6", state.AgentClaude, 10, "/home/u/side"))
	mirrorPane(t, dir, "atlas", "stale", ps("%9", state.AgentClaude, 5, "/home/u/old-cwd"), state.ActivityEntry{Timestamp: 1, Tool: "Old"})
	mirrorPane(t, dir, "atlas", "fresh", ps("%9", state.AgentClaude, 50, "/home/u/multi"), state.ActivityEntry{Timestamp: 9, Tool: "New"})
	writeRaw(t, filepath.Join(dir, "mirror", "atlas", "tmux-agents", "k1", "panes", "bad.json"), "{{")
	mirrorPane(t, dir, "gone", "k1", ps("%1", state.AgentClaude, 10, "/home/u/old"))

	panes, hosts, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != 2 || hosts[0].Name != "atlas" || !hosts[0].Connected || hosts[1].Name != "gone" || hosts[1].Connected || hosts[1].Error == "" {
		t.Fatalf("hosts: %+v", hosts)
	}
	if !hosts[1].LastSeen.Equal(time.Unix(1797340000, 0)) {
		t.Fatalf("last seen: %v", hosts[1].LastSeen)
	}
	got := map[string]Pane{}
	for _, p := range panes {
		got[p.Host.Name+p.PaneID] = p
	}
	for _, want := range []string{"atlas%1", "atlas%2", "atlas%4", "atlas%9", "gone%1"} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing %s; have %v", want, keys(got))
		}
	}
	if len(got) != 5 {
		t.Errorf("unexpected panes: %v", keys(got))
	}
	p1 := got["atlas%1"]
	if p1.Target() != "atlas:%1" || p1.SessionName != "main" || p1.WindowName != "api" || p1.Cwd != "/home/u/api" || len(p1.Activity) != 2 || p1.State.RepoName != "api" {
		t.Errorf("pane %%1: %+v", p1)
	}
	p9 := got["atlas%9"]
	if p9.Cwd != "/home/u/multi" || len(p9.Activity) != 1 || p9.Activity[0].Tool != "New" {
		t.Errorf("newest server key not used: %+v", p9)
	}
	if g := got["gone%1"]; g.Host.Connected || g.Host.Error == "" {
		t.Errorf("offline host not propagated: %+v", g.Host)
	}
}

func TestLoadAllListsPanesWithoutAnAgent(t *testing.T) {
	dir := t.TempDir()
	opt := func(k, v string) map[string]any { return map[string]any{"options": map[string]string{k: v}} }
	writeJSON(t, filepath.Join(dir, "hosts", "atlas.json"), hostDoc("atlas", true,
		hp("%1", "claude", "/home/u/api", nil), // agent
		hp("%2", "fish", "/home/u/proj", map[string]any{"title": "atlas", "window_index": 3, "index": 2}), // shell
		hp("%3", "zsh", "/home/u/shell", nil),                           // codex back at a shell
		hp("%4", "claude", "/home/u/nostate", nil),                      // agent tmux-agents has no state for
		hp("%5", "tmux-agents", "/home/u", nil),                         // sidebar, by command
		hp("%6", "fish", "/home/u", opt("@pane_role", "sidebar")),       // sidebar, by role
		hp("%7", "telepane", "/home/u", nil),                            // viewer, by command
		hp("%8", "fish", "/home/u", opt("@telepane_target", "desk:%3")), // viewer, by option
		hp("%9", "fish", "/home/u/dead", map[string]any{"dead": true}),  // dead
	))
	writeJSON(t, filepath.Join(dir, "hosts", "gone.json"), hostDoc("gone", false,
		hp("%1", "fish", "/home/u/old", nil), // host cannot be reached
	))
	// A host with no mirrored state at all still has its panes listed.
	writeJSON(t, filepath.Join(dir, "hosts", "plain.json"), hostDoc("plain", true, hp("%1", "vim", "/srv/www", nil)))
	mirrorPane(t, dir, "atlas", "k1", state.PaneState{PaneID: "%1", Agent: state.AgentClaude, UpdatedAt: 10})
	mirrorPane(t, dir, "atlas", "k1", state.PaneState{PaneID: "%3", Agent: state.AgentCodex, UpdatedAt: 10})

	agents, others, hosts, err := LoadAll(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || agents[0].PaneID != "%1" || len(hosts) != 3 {
		t.Fatalf("agents: %+v hosts: %+v", agents, hosts)
	}
	got := map[string]OtherPane{}
	for _, p := range others {
		got[p.Target()] = p
	}
	for _, want := range []string{"atlas:%2", "atlas:%3", "atlas:%4", "plain:%1"} {
		if _, ok := got[want]; !ok {
			t.Errorf("missing %s; have %+v", want, others)
		}
	}
	if len(got) != 4 {
		t.Errorf("unexpected panes: %+v", others)
	}
	want := OtherPane{Host: hosts[0], PaneID: "%2", SessionName: "main", WindowName: "api", WindowIndex: 3, PaneIndex: 2, Command: "fish", Title: "atlas", Cwd: "/home/u/proj"}
	if p := got["atlas:%2"]; p != want {
		t.Errorf("pane %%2: %+v, want %+v", p, want)
	}

	// Load is LoadAll without the second list.
	panes, _, err := Load(dir)
	if err != nil || len(panes) != 1 || panes[0].PaneID != "%1" {
		t.Errorf("Load: %+v %v", panes, err)
	}
}

func keys(m map[string]Pane) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestOpenRunsBinaryAndReportsFailures(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	okBin := filepath.Join(dir, "fake-telepane")
	writeRaw(t, okBin, "#!/bin/sh\necho \"$@\" > "+log+"\n")
	badBin := filepath.Join(dir, "bad-telepane")
	writeRaw(t, badBin, "#!/bin/sh\necho 'no such host' >&2\nexit 3\n")
	for _, b := range []string{okBin, badBin} {
		if err := os.Chmod(b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := Open(t.Context(), okBin, "atlas:%12"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(log); string(got) != "open atlas:%12\n" {
		t.Fatalf("args: %q", got)
	}
	if err := Open(t.Context(), badBin, "atlas:%12"); err == nil || !strings.Contains(err.Error(), "no such host") {
		t.Fatalf("expected stderr in error, got %v", err)
	}
	if err := Open(t.Context(), filepath.Join(dir, "missing"), "x:%1"); !errors.Is(err, ErrBinaryNotFound) {
		t.Fatalf("expected ErrBinaryNotFound, got %v", err)
	}
}

func TestCapturePaneRunsBinaryAndReturnsRows(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "args")
	okBin := filepath.Join(dir, "fake-telepane")
	writeRaw(t, okBin, "#!/bin/sh\necho \"$@\" > "+log+"\nprintf 'first\\n  indented\\n\\nlast\\n\\n\\n'\n")
	oldBin := filepath.Join(dir, "old-telepane")
	writeRaw(t, oldBin, "#!/bin/sh\necho 'unknown command \"capture\" for \"telepane\"' >&2\nexit 1\n")
	emptyBin := filepath.Join(dir, "empty-telepane")
	writeRaw(t, emptyBin, "#!/bin/sh\nexit 0\n")
	slowBin := filepath.Join(dir, "slow-telepane")
	writeRaw(t, slowBin, "#!/bin/sh\nexec sleep 30\n")
	for _, b := range []string{okBin, oldBin, emptyBin, slowBin} {
		if err := os.Chmod(b, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := CapturePane(t.Context(), okBin, "atlas:%12", 8)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"first", "  indented", "", "last"}; !slices.Equal(rows, want) {
		t.Fatalf("rows = %q, want %q", rows, want)
	}
	if got, _ := os.ReadFile(log); string(got) != "capture --lines 8 atlas:%12\n" {
		t.Fatalf("args: %q", got)
	}

	if _, err := CapturePane(t.Context(), oldBin, "atlas:%12", 8); err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("old telepane: err = %v", err)
	}
	if rows, err := CapturePane(t.Context(), emptyBin, "atlas:%12", 8); err != nil || len(rows) != 0 {
		t.Fatalf("empty screen: rows = %q, err = %v", rows, err)
	}
	if _, err := CapturePane(t.Context(), filepath.Join(dir, "missing"), "atlas:%12", 8); !errors.Is(err, ErrBinaryNotFound) {
		t.Fatalf("missing binary: err = %v", err)
	}

	start := time.Now()
	if _, err := CapturePane(t.Context(), slowBin, "atlas:%12", 8); err == nil {
		t.Fatal("a command that hangs must fail")
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("timeout not applied: took %s", took)
	}
}
