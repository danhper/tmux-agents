// Package termfocus brings the terminal window (and tab, where supported)
// hosting a tmux client to the foreground.
//
// Given a target tmux client (PID and TTY) and optionally the originating
// client, Focuser walks the target client's ancestor processes and:
//
//  1. selects the terminal tab/pane when the terminal supports it (kitty via
//     remote control, WezTerm via CLI, iTerm2 and Terminal.app on macOS via
//     AppleScript by TTY, Herdr via herdr-app);
//  2. raises the OS window (Hyprland via hyprctl, Sway via swaymsg, Niri via
//     niri msg, X11 via xdotool or wmctrl, macOS via NSRunningApplication /
//     open).
//
// It supports Linux and macOS (pure Go, CGO_ENABLED=0).
package termfocus

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxAncestors   = 24
	commandTimeout = 5 * time.Second
	herdrCore      = "herdr-core"
	iTermBundle    = "com.googlecode.iterm2"
)

// Process identifies a running OS process in an ancestor chain.
type Process struct {
	PID  int
	Name string
}

// Client identifies an attached tmux client process and its terminal device.
type Client struct {
	PID int
	TTY string
}

// Runner executes a command with extra environment variables and returns stdout.
type Runner func(ctx context.Context, env []string, name string, args ...string) ([]byte, error)

// Focuser brings a tmux client's terminal window forward. The zero value works
// on the local system; exported fields are seams for deterministic tests.
type Focuser struct {
	Run        Runner
	GOOS       string
	Getenv     func(string) string
	Process    func(pid int) (Process, int, bool)
	ProcessEnv func(pid int) map[string]string
	Executable func(pid int) string
	LookPath   func(name string) (string, error)
}

func runCommand(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	out, err := cmd.Output()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok && len(exitErr.Stderr) > 0 {
		return out, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(exitErr.Stderr)))
	}
	return out, err
}

func (f *Focuser) run(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	if f.Run != nil {
		return f.Run(ctx, env, name, args...)
	}
	return runCommand(ctx, env, name, args...)
}

func (f *Focuser) goos() string {
	if f.GOOS != "" {
		return f.GOOS
	}
	return runtime.GOOS
}

func (f *Focuser) getenv(name string) string {
	if f.Getenv != nil {
		return f.Getenv(name)
	}
	return os.Getenv(name)
}

func (f *Focuser) process(pid int) (Process, int, bool) {
	if f.Process != nil {
		return f.Process(pid)
	}
	return readProcess(pid)
}

func (f *Focuser) processEnv(pid int) map[string]string {
	if f.ProcessEnv != nil {
		return f.ProcessEnv(pid)
	}
	return readProcessEnv(pid)
}

func (f *Focuser) executable(pid int) string {
	if f.Executable != nil {
		return f.Executable(pid)
	}
	return executable(pid)
}

func (f *Focuser) lookPath(name string) (string, error) {
	if f.LookPath != nil {
		return f.LookPath(name)
	}
	return exec.LookPath(name)
}

func (f *Focuser) supported() bool {
	switch f.goos() {
	case "linux", "darwin":
		return true
	default:
		return false
	}
}

func (f *Focuser) chain(pid int) []Process {
	var out []Process
	seen := make(map[int]bool, 8)
	for pid > 1 && len(out) < maxAncestors && !seen[pid] {
		seen[pid] = true
		p, parent, ok := f.process(pid)
		if !ok {
			break
		}
		out = append(out, p)
		pid = parent
	}
	return out
}

// FocusClient focuses the terminal window (and tab, when supported) running target.
// If current is non-nil, FocusClient avoids claiming success when target shares
// the same terminal process/window as current and no tab switch was possible.
func (f *Focuser) FocusClient(ctx context.Context, target Client, current *Client) bool {
	if f == nil || !f.supported() || target.PID <= 1 {
		return false
	}
	chain := f.chain(target.PID)
	if len(chain) == 0 {
		return false
	}

	var currentPIDs map[int]bool
	currentHasITerm := false
	if current != nil && current.PID > 1 {
		curChain := f.chain(current.PID)
		if len(curChain) > 0 {
			currentPIDs = make(map[int]bool, len(curChain))
			for _, p := range curChain {
				currentPIDs[p.PID] = true
				if iTermProcess(p.Name) {
					currentHasITerm = true
				}
			}
		}
	}

	clientEnv := f.processEnv(target.PID)
	env := f.displayEnvironment(clientEnv)

	tab := f.selectTab(ctx, chain, target.TTY, clientEnv)
	outer := chain
	if len(tab.window) > 0 {
		outer = tab.window
	}
	if tab.activated {
		return true
	}
	if f.raise(ctx, outer, env, currentPIDs, currentHasITerm, tab.selected) {
		return true
	}
	// If tab selection succeeded inside the same terminal process hosting the
	// already-focused client (e.g. kitty/WezTerm/Herdr tabs on a compositor
	// that cannot raise windows), the target tab is now visible.
	return tab.selected && tab.terminalPID > 1 && currentPIDs[tab.terminalPID]
}

var displayEnvKeys = []string{
	"DISPLAY",
	"WAYLAND_DISPLAY",
	"XDG_SESSION_TYPE",
	"HYPRLAND_INSTANCE_SIGNATURE",
	"SWAYSOCK",
	"NIRI_SOCKET",
	"XDG_RUNTIME_DIR",
}

func (f *Focuser) displayEnvironment(clientEnv map[string]string) map[string]string {
	env := make(map[string]string, len(displayEnvKeys))
	for _, name := range displayEnvKeys {
		if v := clientEnv[name]; v != "" {
			env[name] = v
		} else if v := f.getenv(name); v != "" {
			env[name] = v
		}
	}
	return env
}

func envPairs(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for _, name := range displayEnvKeys {
		if v, ok := env[name]; ok && v != "" {
			out = append(out, name+"="+v)
		}
	}
	return out
}

func hyprland(env map[string]string) bool { return env["HYPRLAND_INSTANCE_SIGNATURE"] != "" }
func sway(env map[string]string) bool     { return env["SWAYSOCK"] != "" }
func niri(env map[string]string) bool     { return env["NIRI_SOCKET"] != "" }

// x11 reports an X11 session. XWayland sets DISPLAY under Wayland too, where
// xdotool/wmctrl cannot raise native Wayland windows.
func x11(env map[string]string) bool {
	return env["DISPLAY"] != "" && env["WAYLAND_DISPLAY"] == "" && env["XDG_SESSION_TYPE"] != "wayland"
}

type tabResult struct {
	selected    bool
	activated   bool
	terminalPID int
	window      []Process
}

func (f *Focuser) selectTab(ctx context.Context, chain []Process, tty string, clientEnv map[string]string) tabResult {
	for i, p := range chain {
		switch {
		case p.Name == "kitty":
			return f.kittyTab(ctx, chain, i, clientEnv)
		case p.Name == "wezterm-gui" || p.Name == "wezterm-mux-server":
			return f.weztermTab(ctx, p.PID, clientEnv)
		case f.goos() == "darwin" && iTermProcess(p.Name):
			return f.appleScriptTab(ctx, iTermScript, tty)
		case f.goos() == "darwin" && p.Name == "Terminal":
			return f.appleScriptTab(ctx, terminalScript, tty)
		case p.Name == herdrCore:
			return f.herdrTab(ctx, chain, i)
		}
	}
	if clientEnv["WEZTERM_PANE"] != "" {
		return f.weztermTab(ctx, 0, clientEnv)
	}
	return tabResult{}
}

func (f *Focuser) kittyTab(ctx context.Context, chain []Process, i int, clientEnv map[string]string) tabResult {
	kitty := chain[i]
	kittyPID := strconv.Itoa(kitty.PID)

	socket := ""
	if clientEnv["KITTY_LISTEN_ON"] != "" && (clientEnv["KITTY_PID"] == "" || clientEnv["KITTY_PID"] == kittyPID) {
		socket = clientEnv["KITTY_LISTEN_ON"]
	} else if f.getenv("KITTY_LISTEN_ON") != "" && f.getenv("KITTY_PID") == kittyPID {
		socket = f.getenv("KITTY_LISTEN_ON")
	}
	if socket == "" {
		return tabResult{}
	}

	var match string
	switch {
	case i > 0:
		match = "pid:" + strconv.Itoa(chain[i-1].PID)
	case clientEnv["KITTY_WINDOW_ID"] != "":
		match = "id:" + clientEnv["KITTY_WINDOW_ID"]
	default:
		return tabResult{}
	}

	kitten := f.siblingCommand("kitten", kitty.PID)
	if _, err := f.run(ctx, nil, kitten, "@", "--to", socket, "focus-window", "--match", match); err != nil {
		return tabResult{}
	}
	return tabResult{selected: true, terminalPID: kitty.PID}
}

func (f *Focuser) weztermTab(ctx context.Context, pid int, clientEnv map[string]string) tabResult {
	paneID := clientEnv["WEZTERM_PANE"]
	if paneID == "" {
		return tabResult{}
	}
	wezterm := f.siblingCommand("wezterm", pid)
	var extraEnv []string
	if sock := clientEnv["WEZTERM_UNIX_SOCKET"]; sock != "" {
		extraEnv = []string{"WEZTERM_UNIX_SOCKET=" + sock}
	}
	if _, err := f.run(ctx, extraEnv, wezterm, "cli", "activate-pane", "--pane-id", paneID); err != nil {
		return tabResult{}
	}
	return tabResult{selected: true, terminalPID: pid}
}

func (f *Focuser) herdrTab(ctx context.Context, chain []Process, i int) tabResult {
	out, err := f.run(ctx, nil, "pgrep", "-n", "-x", "herdr-app")
	if err != nil {
		return tabResult{}
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	if pid <= 1 {
		return tabResult{}
	}
	window := f.chain(pid)
	address := ""
	if i > 0 {
		address = f.herdrTerminal(ctx, f.command(herdrCore, chain[i].PID), chain[i-1].PID)
	}
	if address == "" {
		return tabResult{window: window}
	}
	if _, err := f.run(ctx, nil, f.command("herdr-app", pid), "do", "agent.focus", "--terminal", address); err != nil {
		return tabResult{window: window}
	}
	return tabResult{selected: true, terminalPID: chain[i].PID, window: window}
}

func (f *Focuser) herdrTerminal(ctx context.Context, hc string, pid int) string {
	type terminal struct {
		Address string `json:"address"`
		PID     int    `json:"pid"`
	}
	out, err := f.run(ctx, nil, hc, "ls", "--json")
	var list struct {
		Terminals []terminal `json:"terminals"`
	}
	if err != nil || json.Unmarshal(out, &list) != nil {
		return ""
	}
	for _, t := range list.Terminals {
		if t.Address == "" || strings.Contains(t.Address, "/") {
			continue
		}
		out, err := f.run(ctx, nil, hc, "get", t.Address, "--json")
		var got terminal
		if err == nil && json.Unmarshal(out, &got) == nil && got.PID == pid {
			return t.Address
		}
	}
	return ""
}

func (f *Focuser) command(name string, pid int) string {
	if _, err := f.lookPath(name); err == nil {
		return name
	}
	if pid > 0 {
		if exe := strings.TrimSuffix(f.executable(pid), " (deleted)"); exe != "" {
			return exe
		}
	}
	return name
}

func (f *Focuser) siblingCommand(name string, pid int) string {
	if _, err := f.lookPath(name); err == nil {
		return name
	}
	if pid > 0 {
		if exe := strings.TrimSuffix(f.executable(pid), " (deleted)"); exe != "" {
			return filepath.Join(filepath.Dir(exe), name)
		}
	}
	return name
}

func iTermProcess(name string) bool {
	return name == "iTerm2" || strings.HasPrefix(name, "iTermServer")
}

var iTermScript = []string{
	`on run argv`,
	`set wanted to item 1 of argv`,
	`tell application "iTerm2"`,
	`repeat with w in windows`,
	`repeat with t in tabs of w`,
	`repeat with s in sessions of t`,
	`if tty of s is wanted then`,
	`select w`,
	`select t`,
	`select s`,
	`activate`,
	`return "found"`,
	`end if`,
	`end repeat`,
	`end repeat`,
	`end repeat`,
	`end tell`,
	`return "missing"`,
	`end run`,
}

var terminalScript = []string{
	`on run argv`,
	`set wanted to item 1 of argv`,
	`tell application "Terminal"`,
	`repeat with w in windows`,
	`repeat with t in tabs of w`,
	`if tty of t is wanted then`,
	`set selected tab of w to t`,
	`set index of w to 1`,
	`activate`,
	`return "found"`,
	`end if`,
	`end repeat`,
	`end repeat`,
	`end tell`,
	`return "missing"`,
	`end run`,
}

func (f *Focuser) appleScriptTab(ctx context.Context, script []string, tty string) tabResult {
	if tty == "" {
		return tabResult{}
	}
	args := make([]string, 0, 2*len(script)+1)
	for _, line := range script {
		args = append(args, "-e", line)
	}
	out, err := f.run(ctx, nil, "osascript", append(args, tty)...)
	if err != nil || strings.TrimSpace(string(out)) != "found" {
		return tabResult{}
	}
	return tabResult{selected: true, activated: true}
}

func (f *Focuser) raise(ctx context.Context, chain []Process, env map[string]string, currentPIDs map[int]bool, currentHasITerm, tabSelected bool) bool {
	switch {
	case f.goos() == "darwin":
		return f.raiseApp(ctx, chain, currentPIDs, currentHasITerm, tabSelected)
	case hyprland(env):
		return f.raiseHyprland(ctx, chain, env, currentPIDs, tabSelected)
	case sway(env):
		return f.raiseSway(ctx, chain, env, currentPIDs, tabSelected)
	case niri(env):
		return f.raiseNiri(ctx, chain, env, currentPIDs, tabSelected)
	case x11(env):
		return f.raiseX11(ctx, chain, env, currentPIDs, tabSelected)
	default:
		return false
	}
}

const activateScript = `function run(argv) {
	ObjC.import("AppKit");
	const app = $.NSRunningApplication.runningApplicationWithProcessIdentifier(Number(argv[0]));
	return !app.isNil() && app.activateWithOptions($.NSApplicationActivateAllWindows);
}`

func (f *Focuser) raiseApp(ctx context.Context, chain []Process, currentPIDs map[int]bool, currentHasITerm, tabSelected bool) bool {
	for _, p := range chain {
		isITerm := iTermProcess(p.Name)
		app := ""
		if !isITerm {
			app = appBundle(f.executable(p.PID))
			if app == "" {
				continue
			}
		}
		// Raising the same macOS application process that already hosts the
		// current client without a tab switch will not bring another tab/window
		// forward.
		if !tabSelected && (currentPIDs[p.PID] || (isITerm && currentHasITerm)) {
			return false
		}
		if !isITerm {
			out, err := f.run(ctx, nil, "osascript", "-l", "JavaScript", "-e", activateScript, strconv.Itoa(p.PID))
			if err == nil && strings.TrimSpace(string(out)) == "true" {
				return true
			}
			_, err = f.run(ctx, nil, "open", "-a", app)
			return err == nil
		}
		_, err := f.run(ctx, nil, "open", "-b", iTermBundle)
		return err == nil
	}
	return false
}

func appBundle(exe string) string {
	i := strings.Index(exe, ".app/")
	if i < 0 {
		return ""
	}
	return exe[:i+len(".app")]
}

type hyprClient struct {
	Address        string        `json:"address"`
	PID            int           `json:"pid"`
	FocusHistoryID int           `json:"focusHistoryID"`
	Workspace      hyprWorkspace `json:"workspace"`
}

type hyprWorkspace struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func (f *Focuser) hyprShowWorkspace(ctx context.Context, vars []string, w hyprWorkspace) {
	if w.ID == 0 || w.Name == "" || strings.HasPrefix(w.Name, "special:") {
		return
	}
	out, err := f.run(ctx, vars, "hyprctl", "-j", "monitors")
	if err != nil {
		return
	}
	var monitors []struct {
		ActiveWorkspace hyprWorkspace `json:"activeWorkspace"`
	}
	if json.Unmarshal(out, &monitors) != nil {
		return
	}
	for _, m := range monitors {
		if m.ActiveWorkspace.ID == w.ID {
			return
		}
	}
	target, lua := strconv.Itoa(w.ID), strconv.Itoa(w.ID)
	if w.ID < 0 {
		target = "name:" + w.Name
		lua = strconv.Quote(target)
	}
	_, _ = f.hyprDispatch(ctx, vars, "hl.dsp.focus({ workspace = "+lua+" })", "workspace", target)
}

func (f *Focuser) hyprDispatch(ctx context.Context, vars []string, lua string, dispatcher ...string) (string, error) {
	out, err := f.run(ctx, vars, "hyprctl", append([]string{"dispatch"}, dispatcher...)...)
	if answer := strings.TrimSpace(string(out)); answer == "ok" || !strings.Contains(answer, "hl.dispatch") {
		return answer, err
	}
	out, err = f.run(ctx, vars, "hyprctl", "dispatch", lua)
	return strings.TrimSpace(string(out)), err
}

func (f *Focuser) raiseHyprland(ctx context.Context, chain []Process, env map[string]string, currentPIDs map[int]bool, tabSelected bool) bool {
	vars := envPairs(env)
	out, err := f.run(ctx, vars, "hyprctl", "-j", "clients")
	if err != nil {
		return false
	}
	var clients []hyprClient
	if json.Unmarshal(out, &clients) != nil {
		return false
	}
	for _, p := range chain {
		var matches []hyprClient
		for _, c := range clients {
			if c.PID == p.PID && c.Address != "" {
				matches = append(matches, c)
			}
		}
		if len(matches) == 0 {
			continue
		}
		var best *hyprClient
		if !tabSelected && currentPIDs[p.PID] {
			var others []hyprClient
			for _, c := range matches {
				if c.FocusHistoryID != 0 {
					others = append(others, c)
				}
			}
			// If the single-instance terminal has exactly one non-focused OS
			// window alongside the current one, focus it; otherwise we cannot
			// switch tabs or disambiguate among 3+ windows safely.
			if len(others) != 1 {
				return false
			}
			best = &others[0]
		} else {
			for i := range matches {
				if best == nil || matches[i].FocusHistoryID < best.FocusHistoryID {
					best = &matches[i]
				}
			}
		}
		f.hyprShowWorkspace(ctx, vars, best.Workspace)
		window := "address:" + best.Address
		answer, err := f.hyprDispatch(ctx, vars, "hl.dsp.focus({ window = "+strconv.Quote(window)+" })", "focuswindow", window)
		return err == nil && answer == "ok"
	}
	return false
}

type swayNode struct {
	ID            int64      `json:"id"`
	PID           int        `json:"pid"`
	Focused       bool       `json:"focused"`
	Nodes         []swayNode `json:"nodes"`
	FloatingNodes []swayNode `json:"floating_nodes"`
}

func collectSwayNodes(n swayNode, pid int, out *[]swayNode) {
	if n.PID == pid && n.ID != 0 {
		*out = append(*out, n)
	}
	for _, child := range n.Nodes {
		collectSwayNodes(child, pid, out)
	}
	for _, child := range n.FloatingNodes {
		collectSwayNodes(child, pid, out)
	}
}

func (f *Focuser) raiseSway(ctx context.Context, chain []Process, env map[string]string, currentPIDs map[int]bool, tabSelected bool) bool {
	if _, err := f.lookPath("swaymsg"); err != nil {
		return false
	}
	vars := envPairs(env)
	out, err := f.run(ctx, vars, "swaymsg", "-t", "get_tree")
	if err != nil {
		return false
	}
	var root swayNode
	if json.Unmarshal(out, &root) != nil {
		return false
	}
	for _, p := range chain {
		var matches []swayNode
		collectSwayNodes(root, p.PID, &matches)
		if len(matches) == 0 {
			continue
		}
		var target swayNode
		if !tabSelected && currentPIDs[p.PID] {
			var others []swayNode
			for _, m := range matches {
				if !m.Focused {
					others = append(others, m)
				}
			}
			if len(others) != 1 {
				return false
			}
			target = others[0]
		} else {
			target = matches[0]
		}
		_, err := f.run(ctx, vars, "swaymsg", fmt.Sprintf("[con_id=%d] focus", target.ID))
		return err == nil
	}
	return false
}

type niriWindow struct {
	ID        uint64 `json:"id"`
	PID       int    `json:"pid"`
	IsFocused bool   `json:"is_focused"`
}

func (f *Focuser) raiseNiri(ctx context.Context, chain []Process, env map[string]string, currentPIDs map[int]bool, tabSelected bool) bool {
	if _, err := f.lookPath("niri"); err != nil {
		return false
	}
	vars := envPairs(env)
	out, err := f.run(ctx, vars, "niri", "msg", "-j", "windows")
	if err != nil {
		return false
	}
	var windows []niriWindow
	if json.Unmarshal(out, &windows) != nil {
		return false
	}
	for _, p := range chain {
		var matches []niriWindow
		for _, w := range windows {
			if w.PID == p.PID && w.ID != 0 {
				matches = append(matches, w)
			}
		}
		if len(matches) == 0 {
			continue
		}
		var target niriWindow
		if !tabSelected && currentPIDs[p.PID] {
			var others []niriWindow
			for _, m := range matches {
				if !m.IsFocused {
					others = append(others, m)
				}
			}
			if len(others) != 1 {
				return false
			}
			target = others[0]
		} else {
			target = matches[0]
		}
		_, err := f.run(ctx, vars, "niri", "msg", "action", "focus-window", "--id", strconv.FormatUint(target.ID, 10))
		return err == nil
	}
	return false
}

func (f *Focuser) raiseX11(ctx context.Context, chain []Process, env map[string]string, currentPIDs map[int]bool, tabSelected bool) bool {
	vars := envPairs(env)
	if _, err := f.lookPath("xdotool"); err == nil {
		for _, visible := range []bool{true, false} {
			for _, p := range chain {
				args := []string{"search", "--pid", strconv.Itoa(p.PID)}
				if visible {
					args = []string{"search", "--onlyvisible", "--pid", strconv.Itoa(p.PID)}
				}
				out, err := f.run(ctx, vars, "xdotool", args...)
				if err != nil {
					continue
				}
				ids := strings.Fields(string(out))
				if len(ids) == 0 {
					continue
				}
				targetID := ids[len(ids)-1]
				if !tabSelected && currentPIDs[p.PID] {
					activeOut, err := f.run(ctx, vars, "xdotool", "getactivewindow")
					if err != nil {
						return false
					}
					activeID := strings.TrimSpace(string(activeOut))
					others := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == activeID })
					if len(others) != 1 {
						return false
					}
					targetID = others[0]
				}
				_, err = f.run(ctx, vars, "xdotool", "windowactivate", targetID)
				return err == nil
			}
		}
		return false
	}
	if _, err := f.lookPath("wmctrl"); err != nil {
		return false
	}
	out, err := f.run(ctx, vars, "wmctrl", "-lp")
	if err != nil {
		return false
	}
	for _, p := range chain {
		pidStr := strconv.Itoa(p.PID)
		var ids []string
		for line := range strings.SplitSeq(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 3 && fields[2] == pidStr {
				ids = append(ids, fields[0])
			}
		}
		if len(ids) == 0 {
			continue
		}
		if !tabSelected && currentPIDs[p.PID] {
			return false
		}
		_, err := f.run(ctx, vars, "wmctrl", "-i", "-a", ids[0])
		return err == nil
	}
	return false
}

// parseNullEnv parses a NUL-separated KEY=VALUE environment block (such as
// Linux /proc/<pid>/environ).
func parseNullEnv(data []byte) map[string]string {
	if len(data) == 0 {
		return nil
	}
	env := make(map[string]string)
	for entry := range strings.SplitSeq(string(data), "\x00") {
		if k, v, ok := strings.Cut(entry, "="); ok && k != "" {
			env[k] = v
		}
	}
	if len(env) == 0 {
		return nil
	}
	return env
}

// parseProcArgs2 parses macOS kern.procargs2 bytes into executable path and
// process environment variables.
func parseProcArgs2(buf []byte) (string, map[string]string) {
	if len(buf) < 4 {
		return "", nil
	}
	argc := int(binary.LittleEndian.Uint32(buf[:4]))
	pos := 4

	end := pos
	for end < len(buf) && buf[end] != 0 {
		end++
	}
	execPath := string(buf[pos:end])
	pos = end

	// Skip NUL padding between exec_path and argv[0].
	for pos < len(buf) && buf[pos] == 0 {
		pos++
	}

	// Skip argc NUL-terminated argv strings.
	for i := 0; i < argc && pos < len(buf); i++ {
		for pos < len(buf) && buf[pos] != 0 {
			pos++
		}
		if pos < len(buf) {
			pos++
		}
	}

	// Remaining NUL-terminated strings up to an empty entry are envp.
	var env map[string]string
	for pos < len(buf) {
		if buf[pos] == 0 {
			break
		}
		start := pos
		for pos < len(buf) && buf[pos] != 0 {
			pos++
		}
		entry := string(buf[start:pos])
		if pos < len(buf) {
			pos++
		}
		if k, v, ok := strings.Cut(entry, "="); ok && k != "" {
			if env == nil {
				env = make(map[string]string)
			}
			env[k] = v
		}
	}
	return execPath, env
}
