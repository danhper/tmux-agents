package tmux

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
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

func TestListPanesReadsWindowAndPaneNumbers(t *testing.T) {
	numbered := strings.Join([]string{"s1", "@1", "dev", "1", "%1", "1", "11", "fish", "/repo", "", "0", "", "0", "1", "", "3", "2"}, fieldSep)
	// Output without the two trailing fields, as an older format produced.
	bare := strings.Join([]string{"s1", "@2", "dev", "0", "%2", "1", "22", "fish", "/repo", "", "0", "", "0"}, fieldSep)
	c := &Client{Runner: &fakeRunner{responses: map[string]string{"list-panes -a": numbered + "\n" + bare}}}
	panes, err := c.ListPanes(context.Background())
	if err != nil || len(panes) != 2 {
		t.Fatalf("ListPanes: %v %+v", err, panes)
	}
	if panes[0].WindowIndex != 3 || panes[0].PaneIndex != 2 {
		t.Errorf("numbers = %d.%d, want 3.2", panes[0].WindowIndex, panes[0].PaneIndex)
	}
	if panes[1].WindowIndex != -1 || panes[1].PaneIndex != -1 {
		t.Errorf("missing numbers = %d.%d, want -1.-1", panes[1].WindowIndex, panes[1].PaneIndex)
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
		"list-panes -t @1": "%1" + fieldSep + "",
		"show-options -g":  "@sidebar_position left\n@sidebar_width 28\n",
		"split-window":     "%9",
	}}
	c := &Client{Runner: r}
	if err := c.Toggle(context.Background(), ToggleOptions{WindowID: "@1", BinaryPath: "/bin/tmux-agents"}); err != nil {
		t.Fatalf("Toggle create: %v", err)
	}
	sawSplit := false
	sawRole := false
	for _, call := range r.calls {
		joined := strings.Join(call, " ")
		if strings.HasPrefix(joined, "split-window -d -h -f -b -t @1 -l 28") {
			sawSplit = true
		}
		if joined == "set-option -p -t %9 @pane_role sidebar" {
			sawRole = true
		}
		if call[0] == "select-pane" {
			t.Fatalf("unexpected select-pane call when using split-window -d: %v", call)
		}
	}
	if !sawSplit || !sawRole {
		t.Fatalf("missing expected calls: split=%v role=%v calls=%v", sawSplit, sawRole, r.calls)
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

	if len(r.calls) < 2 {
		t.Fatalf("expected at least 2 tmux calls, got %d: %v", len(r.calls), r.calls)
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

type isolatedTmuxRunner struct {
	socket string
}

func (r isolatedTmuxRunner) Run(ctx context.Context, args ...string) (string, error) {
	fullArgs := append([]string{"-L", r.socket}, args...)
	cmd := exec.CommandContext(ctx, "tmux", fullArgs...)
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "TMUX=") {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("tmux %s: %w (%s)", strings.Join(fullArgs, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSuffix(stdout.String(), "\n"), nil
}

func TestInitPreservesWindowNameOnSidebarFocus(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}

	ctx := context.Background()
	r := isolatedTmuxRunner{socket: fmt.Sprintf("tmux-agents-test-%d-%d", os.Getpid(), time.Now().UnixNano())}
	c := &Client{Runner: r}
	t.Cleanup(func() {
		_, _ = r.Run(ctx, "kill-server")
	})

	if _, err := r.Run(ctx, "-f", "/dev/null", "new-session", "-d", "-s", "main", "-c", "/tmp", "sleep 30"); err != nil {
		t.Fatalf("start isolated tmux server: %v", err)
	}

	defaultFmt, err := r.Run(ctx, "show-option", "-gwv", "automatic-rename-format")
	if err != nil {
		t.Fatalf("read default automatic-rename-format: %v", err)
	}

	if err := c.Init(ctx, "/bin/true"); err != nil {
		t.Fatalf("Init: %v", err)
	}

	orig, err := r.Run(ctx, "show-option", "-gv", "@sidebar_orig_rename_format")
	if err != nil {
		t.Fatalf("read @sidebar_orig_rename_format: %v", err)
	}
	if orig != defaultFmt {
		t.Fatalf("@sidebar_orig_rename_format = %q, want %q", orig, defaultFmt)
	}

	// Reloading Init must be idempotent and not overwrite @sidebar_orig_rename_format with the wrapper.
	if err := c.Init(ctx, "/bin/true"); err != nil {
		t.Fatalf("second Init: %v", err)
	}
	if origAfterReload, err := r.Run(ctx, "show-option", "-gv", "@sidebar_orig_rename_format"); err != nil || origAfterReload != defaultFmt {
		t.Fatalf("after reload @sidebar_orig_rename_format = %q (err=%v), want %q", origAfterReload, err, defaultFmt)
	}

	// Create a sidebar pane running `cat` (distinct from pane 0's `sleep`).
	sidebarPane, err := r.Run(ctx, "split-window", "-d", "-h", "-P", "-F", "#{pane_id}", "cat")
	if err != nil {
		t.Fatalf("split-window: %v", err)
	}
	if err := c.SetPaneOption(ctx, sidebarPane, OptPaneRole, RoleSidebar); err != nil {
		t.Fatalf("set @pane_role: %v", err)
	}

	// Wait for pane 0 to rename the window to "sleep".
	waitForWindowName := func(want string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			name, err := r.Run(ctx, "display-message", "-p", "#{window_name}")
			if err == nil && name == want {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		got, _ := r.Run(ctx, "display-message", "-p", "#{window_name}")
		t.Fatalf("window_name = %q, want %q", got, want)
	}

	_, _ = r.Run(ctx, "select-pane", "-t", sidebarPane)
	_, _ = r.Run(ctx, "select-pane", "-t", ":.0")
	waitForWindowName("sleep")

	// Focusing the sidebar pane must keep the window name as "sleep" (not "cat").
	if _, err := r.Run(ctx, "select-pane", "-t", sidebarPane); err != nil {
		t.Fatalf("select sidebar pane: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if got, err := r.Run(ctx, "display-message", "-p", "#{window_name}"); err != nil || got != "sleep" {
		t.Fatalf("window_name while sidebar focused = %q (err=%v), want %q", got, err, "sleep")
	}

	// Custom user automatic-rename-format (including literal comma and quotes) must also be preserved.
	customFmt := `#{pane_current_command},"#{b:pane_current_path}"`
	if _, err := r.Run(ctx, "set-option", "-gw", "automatic-rename-format", customFmt); err != nil {
		t.Fatalf("set custom automatic-rename-format: %v", err)
	}
	if err := c.Init(ctx, "/bin/true"); err != nil {
		t.Fatalf("Init after custom format: %v", err)
	}
	if origCustom, err := r.Run(ctx, "show-option", "-gv", "@sidebar_orig_rename_format"); err != nil || origCustom != customFmt {
		t.Fatalf("custom @sidebar_orig_rename_format = %q (err=%v), want %q", origCustom, err, customFmt)
	}

	_, _ = r.Run(ctx, "select-pane", "-t", ":.0")
	waitForWindowName(`sleep,"tmp"`)

	// Also verify @sidebar_pid preserves the window name even without @pane_role.
	if err := c.SetPaneOption(ctx, sidebarPane, OptPaneRole, ""); err != nil {
		t.Fatalf("clear @pane_role: %v", err)
	}
	if err := c.SetPaneOption(ctx, sidebarPane, OptSidebarPID, "99999"); err != nil {
		t.Fatalf("set @sidebar_pid: %v", err)
	}
	if _, err := r.Run(ctx, "select-pane", "-t", sidebarPane); err != nil {
		t.Fatalf("select sidebar pane (pid only): %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if got, err := r.Run(ctx, "display-message", "-p", "#{window_name}"); err != nil || got != `sleep,"tmp"` {
		t.Fatalf("window_name while @sidebar_pid pane focused = %q (err=%v), want %q", got, err, `sleep,"tmp"`)
	}
}

func TestOptionEnabled(t *testing.T) {
	const name = "@sidebar_jump_remote_panes"
	for value, want := range map[string]bool{
		"": true, "on": true, "1": true, "yes": true, "anything": true,
		"off": false, "OFF": false, " false ": false, "no": false, "0": false,
	} {
		if got := OptionEnabled(map[string]string{name: value}, name); got != want {
			t.Errorf("%q: enabled = %v, want %v", value, got, want)
		}
	}
	if !OptionEnabled(nil, name) {
		t.Error("an unset option must count as on")
	}
}

func TestListPanesTelepaneTargetPaneAndWindowScope(t *testing.T) {
	row := func(winID, paneID, pid, cmd, role, sidebarPID, target string) string {
		return strings.Join([]string{
			"main", winID, "w", "1", paneID, "0", pid, cmd, "/repo", "", "0", role, sidebarPID, "1", target, "0", "0",
		}, fieldSep)
	}
	out := strings.Join([]string{
		// Window @1: split window with pane-level @telepane_target on %1 only.
		row("@1", "%1", "101", "telepane", "", "", "atlas:%12"),
		row("@1", "%2", "102", "claude", "", "", ""),
		row("@1", "%3", "103", "tmux-agents", RoleSidebar, "103", ""),
		// Window @2: single non-sidebar pane + sidebar with window-level @telepane_target.
		row("@2", "%4", "104", "sleep", "", "", "studio:%9"),
		row("@2", "%5", "105", "tmux-agents", RoleSidebar, "105", "studio:%9"),
		// Window @3: split window inheriting window-level @telepane_target (telepane + sibling local claude + sidebar).
		row("@3", "%6", "106", "telepane", "", "", "atlas:%20"),
		row("@3", "%7", "107", "claude", "", "", "atlas:%20"),
		row("@3", "%8", "108", "tmux-agents", RoleSidebar, "108", "atlas:%20"),
	}, "\n")

	c := &Client{Runner: &fakeRunner{responses: map[string]string{"list-panes -a": out}}}
	panes, err := c.ListPanes(context.Background())
	if err != nil {
		t.Fatalf("ListPanes: %v", err)
	}
	byID := make(map[string]LivePane, len(panes))
	for _, p := range panes {
		byID[p.PaneID] = p
	}

	wantTargets := map[string]string{
		"%1": "atlas:%12",
		"%2": "",
		"%3": "",
		"%4": "studio:%9",
		"%5": "",
		"%6": "atlas:%20",
		"%7": "",
		"%8": "",
	}
	for id, want := range wantTargets {
		if got := byID[id].TelepaneTarget; got != want {
			t.Errorf("pane %s TelepaneTarget = %q, want %q", id, got, want)
		}
	}
	if !byID["%1"].IsTelepaneViewer() || !byID["%4"].IsTelepaneViewer() || !byID["%6"].IsTelepaneViewer() {
		t.Fatalf("expected %%1, %%4, %%6 to be telepane viewers: %+v", byID)
	}
	for _, id := range []string{"%2", "%3", "%5", "%7", "%8"} {
		if byID[id].IsTelepaneViewer() {
			t.Errorf("pane %s should not be a telepane viewer: %+v", id, byID[id])
		}
	}
}

func TestListPanesTelepaneTargetRealTmux(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}

	ctx := context.Background()
	r := isolatedTmuxRunner{socket: fmt.Sprintf("tmux-agents-tp-target-%d-%d", os.Getpid(), time.Now().UnixNano())}
	c := &Client{Runner: r}
	t.Cleanup(func() {
		_, _ = r.Run(ctx, "kill-server")
	})

	if _, err := r.Run(ctx, "-f", "/dev/null", "new-session", "-d", "-s", "work", "sleep 30"); err != nil {
		t.Fatalf("new-session: %v", err)
	}
	// Window 1 (split): pane1 gets pane-level @telepane_target; sibling pane2 and sidebar must stay empty.
	pane1, err := r.Run(ctx, "display-message", "-p", "-t", "work", "#{pane_id}")
	if err != nil {
		t.Fatalf("pane1: %v", err)
	}
	pane2, err := r.Run(ctx, "split-window", "-d", "-h", "-t", "work", "-P", "-F", "#{pane_id}", "sleep 30")
	if err != nil {
		t.Fatalf("pane2: %v", err)
	}
	sidebar1, err := r.Run(ctx, "split-window", "-d", "-h", "-b", "-t", "work", "-P", "-F", "#{pane_id}", "sleep 30")
	if err != nil {
		t.Fatalf("sidebar1: %v", err)
	}
	if err := c.SetPaneOption(ctx, sidebar1, OptPaneRole, RoleSidebar); err != nil {
		t.Fatalf("set sidebar1 role: %v", err)
	}
	if err := c.SetPaneOption(ctx, pane1, OptTelepaneTarget, "atlas:%12"); err != nil {
		t.Fatalf("set pane1 @telepane_target: %v", err)
	}

	// Window 2 (single non-sidebar pane + sidebar): window-level @telepane_target tags only the content pane.
	win2, err := r.Run(ctx, "new-window", "-d", "-t", "work", "-P", "-F", "#{window_id}", "sleep 30")
	if err != nil {
		t.Fatalf("new-window: %v", err)
	}
	pane3, err := r.Run(ctx, "display-message", "-p", "-t", win2, "#{pane_id}")
	if err != nil {
		t.Fatalf("pane3: %v", err)
	}
	sidebar2, err := r.Run(ctx, "split-window", "-d", "-h", "-b", "-t", win2, "-P", "-F", "#{pane_id}", "sleep 30")
	if err != nil {
		t.Fatalf("sidebar2: %v", err)
	}
	if err := c.SetPaneOption(ctx, sidebar2, OptPaneRole, RoleSidebar); err != nil {
		t.Fatalf("set sidebar2 role: %v", err)
	}
	if _, err := r.Run(ctx, "set-option", "-w", "-t", win2, OptTelepaneTarget, "studio:%9"); err != nil {
		t.Fatalf("set win2 @telepane_target: %v", err)
	}

	panes, err := c.ListPanes(ctx)
	if err != nil {
		t.Fatalf("ListPanes: %v", err)
	}
	byID := make(map[string]LivePane, len(panes))
	for _, p := range panes {
		byID[p.PaneID] = p
	}
	if got := byID[pane1].TelepaneTarget; got != "atlas:%12" {
		t.Errorf("pane1 TelepaneTarget = %q, want %q", got, "atlas:%12")
	}
	if got := byID[pane2].TelepaneTarget; got != "" {
		t.Errorf("sibling pane2 TelepaneTarget = %q, want empty", got)
	}
	if got := byID[sidebar1].TelepaneTarget; got != "" {
		t.Errorf("sidebar1 TelepaneTarget = %q, want empty", got)
	}
	if got := byID[pane3].TelepaneTarget; got != "studio:%9" {
		t.Errorf("single-pane win2 pane3 TelepaneTarget = %q, want %q", got, "studio:%9")
	}
	if got := byID[sidebar2].TelepaneTarget; got != "" {
		t.Errorf("sidebar2 TelepaneTarget = %q, want empty", got)
	}
}
