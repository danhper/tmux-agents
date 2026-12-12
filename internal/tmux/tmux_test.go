package tmux

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

type fakeRunner struct {
	responses map[string]string
	calls     [][]string
	onRun     func(args []string)
}

func (f *fakeRunner) Run(_ context.Context, args ...string) (string, error) {
	cp := append([]string(nil), args...)
	f.calls = append(f.calls, cp)
	if f.onRun != nil {
		f.onRun(cp)
	}
	key := strings.Join(args, " ")
	if resp, ok := f.responses[key]; ok {
		return resp, nil
	}
	for prefix, resp := range f.responses {
		if strings.HasPrefix(key, prefix) {
			return resp, nil
		}
	}
	return "", nil
}

func TestListPanesDeduplicatesGroupedSessions(t *testing.T) {
	line1 := strings.Join([]string{"s1", "@1", "dev", "0", "%1", "0", "1234", "claude", "/repo", "title", "0", "", "0"}, fieldSep)
	line2 := strings.Join([]string{"s2", "@1", "dev", "1", "%1", "1", "1234", "claude", "/repo", "title", "0", "", "0"}, fieldSep)
	line3 := strings.Join([]string{"s2", "@1", "dev", "1", "%2", "0", "5678", "tmux-agents", "/repo", "", "0", "sidebar", "5678"}, fieldSep)

	r := &fakeRunner{responses: map[string]string{
		"list-panes -a": strings.Join([]string{line1, line2, line3}, "\n"),
	}}
	c := &Client{Runner: r}
	panes, err := c.ListPanes(context.Background())
	if err != nil {
		t.Fatalf("ListPanes: %v", err)
	}
	if len(panes) != 2 {
		t.Fatalf("expected 2 deduplicated panes, got %d: %+v", len(panes), panes)
	}
	if panes[0].SessionName != "s2" || !panes[0].PaneActive {
		t.Fatalf("expected active grouped pane kept, got %+v", panes[0])
	}
	if !panes[1].IsSidebar() || panes[1].SidebarPID != 5678 {
		t.Fatalf("expected sidebar pane, got %+v", panes[1])
	}
}

func TestAutoCloseGuardsSharedMultiClientSession(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{
		"list-panes -t @1":      "sidebar",
		"display-message -p -t": "1" + fieldSep + "2",
	}}
	c := &Client{Runner: r}
	if err := c.AutoClose(context.Background(), "@1"); err != nil {
		t.Fatalf("AutoClose: %v", err)
	}
	for _, call := range r.calls {
		if call[0] == "kill-window" {
			t.Fatalf("should not kill single window with 2 attached clients")
		}
	}

	// Single attached client -> should kill window.
	r.calls = nil
	r.responses["display-message -p -t"] = "1" + fieldSep + "1"
	if err := c.AutoClose(context.Background(), "@1"); err != nil {
		t.Fatalf("AutoClose: %v", err)
	}
	killed := false
	for _, call := range r.calls {
		if call[0] == "kill-window" {
			killed = true
		}
	}
	if !killed {
		t.Fatal("expected kill-window when single attached client and only sidebar remains")
	}
}

func TestToggleCreatesAndKillsSidebar(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{
		"list-panes -t @1": "%1" + fieldSep + "" + fieldSep + "1",
		"show-options -g":  "@sidebar_position left\n@sidebar_width 28\n",
		"split-window":     "%9",
	}}
	c := &Client{Runner: r}
	if err := c.Toggle(context.Background(), ToggleOptions{WindowID: "@1", BinaryPath: "/bin/tmux-agents"}); err != nil {
		t.Fatalf("Toggle create: %v", err)
	}
	sawSplit := false
	sawRole := false
	sawRestore := false
	for _, call := range r.calls {
		joined := strings.Join(call, " ")
		if strings.HasPrefix(joined, "split-window -h -f -b -t @1 -l 28") {
			sawSplit = true
		}
		if joined == "set-option -p -t %9 @pane_role sidebar" {
			sawRole = true
		}
		if joined == "select-pane -t %1" {
			sawRestore = true
		}
	}
	if !sawSplit || !sawRole || !sawRestore {
		t.Fatalf("missing expected calls: split=%v role=%v restore=%v calls=%v", sawSplit, sawRole, sawRestore, r.calls)
	}
}

func TestToggleInheritChecksPreviousWindow(t *testing.T) {
	// Previous window has NO sidebar -> should not split.
	r := &fakeRunner{responses: map[string]string{
		"list-panes -t @2":         "%5" + fieldSep + "" + fieldSep + "1",
		"display-message -p -t @2": "$0",
		"list-panes -t $0:!":       "\n",
	}}
	c := &Client{Runner: r}
	if err := c.Toggle(context.Background(), ToggleOptions{CreateOnly: true, Inherit: true, WindowID: "@2", BinaryPath: "/bin/tmux-agents"}); err != nil {
		t.Fatalf("Toggle inherit (absent): %v", err)
	}
	for _, call := range r.calls {
		if call[0] == "split-window" {
			t.Fatalf("expected no split-window when previous window lacks sidebar, calls=%v", r.calls)
		}
	}

	// Previous window HAS sidebar -> should split.
	r.calls = nil
	r.responses["list-panes -t $0:!"] = "sidebar\n\n"
	r.responses["show-options -g"] = "@sidebar_position left\n@sidebar_width 28\n"
	r.responses["split-window"] = "%10"
	if err := c.Toggle(context.Background(), ToggleOptions{CreateOnly: true, Inherit: true, WindowID: "@2", BinaryPath: "/bin/tmux-agents"}); err != nil {
		t.Fatalf("Toggle inherit (present): %v", err)
	}
	sawSplit := false
	for _, call := range r.calls {
		if call[0] == "split-window" {
			sawSplit = true
		}
	}
	if !sawSplit {
		t.Fatalf("expected split-window when previous window has sidebar, calls=%v", r.calls)
	}
}

func TestInitSetsBinaryAndSourcesEmbeddedConfig(t *testing.T) {
	if len(EmbeddedConfig) == 0 {
		t.Fatal("expected non-empty EmbeddedConfig")
	}

	var sourcedPath string
	var sourcedBytes []byte
	r := &fakeRunner{
		onRun: func(args []string) {
			if len(args) == 2 && args[0] == "source-file" {
				sourcedPath = args[1]
				data, err := os.ReadFile(sourcedPath)
				if err != nil {
					t.Errorf("read temp config during source-file: %v", err)
				}
				sourcedBytes = data
			}
		},
	}

	c := &Client{Runner: r}
	if err := c.Init(context.Background(), "/opt/bin/tmux-agents"); err != nil {
		t.Fatalf("Init: %v", err)
	}

	if len(r.calls) != 2 {
		t.Fatalf("expected 2 tmux calls, got %d: %v", len(r.calls), r.calls)
	}
	if got := strings.Join(r.calls[0], " "); got != "set-option -g @agent_sidebar_bin /opt/bin/tmux-agents" {
		t.Fatalf("unexpected first call: %q", got)
	}
	if r.calls[1][0] != "source-file" || sourcedPath == "" {
		t.Fatalf("expected source-file call, got %v", r.calls[1])
	}
	if !bytes.Equal(sourcedBytes, EmbeddedConfig) {
		t.Fatalf("sourced config did not match EmbeddedConfig")
	}
	if _, err := os.Stat(sourcedPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp config %s to be removed after Init, stat err=%v", sourcedPath, err)
	}
}
