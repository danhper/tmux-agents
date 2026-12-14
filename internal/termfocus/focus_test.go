package termfocus

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type fakeProc struct {
	name   string
	parent int
	exe    string
	env    map[string]string
}

type fakeAnswer struct {
	out string
	err error
}

type fakeSystem struct {
	procs   map[int]fakeProc
	answers map[string]fakeAnswer
	paths   map[string]bool
	calls   []string
	envs    [][]string
}

func (s *fakeSystem) focuser(goos string, env map[string]string) *Focuser {
	return &Focuser{
		GOOS:   goos,
		Getenv: func(name string) string { return env[name] },
		Run: func(_ context.Context, extraEnv []string, name string, args ...string) ([]byte, error) {
			call := strings.Join(append([]string{name}, args...), " ")
			s.calls = append(s.calls, call)
			s.envs = append(s.envs, extraEnv)
			if a, ok := s.answers[call]; ok {
				return []byte(a.out), a.err
			}
			for prefix, a := range s.answers {
				if strings.HasPrefix(call, prefix) {
					return []byte(a.out), a.err
				}
			}
			return nil, nil
		},
		Process: func(pid int) (Process, int, bool) {
			p, ok := s.procs[pid]
			if !ok {
				return Process{}, 0, false
			}
			return Process{PID: pid, Name: p.name}, p.parent, true
		},
		ProcessEnv: func(pid int) map[string]string {
			if p, ok := s.procs[pid]; ok {
				return p.env
			}
			return nil
		},
		Executable: func(pid int) string {
			if p, ok := s.procs[pid]; ok {
				return p.exe
			}
			return ""
		},
		LookPath: func(name string) (string, error) {
			if s.paths[name] {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
	}
}

var hyprEnv = map[string]string{
	"HYPRLAND_INSTANCE_SIGNATURE": "sig-live",
	"WAYLAND_DISPLAY":             "wayland-1",
}

func twoKittiesHyprland() *fakeSystem {
	return &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 300},
			201: {name: "tmux: client", parent: 400},
			300: {name: "kitty", parent: 10},
			400: {name: "kitty", parent: 10},
			10:  {name: "Hyprland", parent: 1},
		},
		answers: map[string]fakeAnswer{
			"hyprctl -j clients": {out: `[
				{"address":"0xold","pid":300,"focusHistoryID":4,"workspace":{"id":4,"name":"2-4"}},
				{"address":"0xcur","pid":400,"focusHistoryID":0,"workspace":{"id":2,"name":"2-2"}},
				{"address":"0xnew","pid":300,"focusHistoryID":2,"workspace":{"id":4,"name":"2-4"}}
			]`},
			"hyprctl -j monitors": {out: `[{"activeWorkspace":{"id":2,"name":"2-2"}}]`},
			"hyprctl dispatch":    {out: "ok"},
		},
	}
}

func TestFocusClientHyprlandSwitchesWorkspaceAndFocusesWindow(t *testing.T) {
	s := twoKittiesHyprland()
	ok := s.focuser("linux", hyprEnv).FocusClient(
		context.Background(),
		Client{PID: 200, TTY: "/dev/pts/4"},
		&Client{PID: 201, TTY: "/dev/pts/9"},
	)
	if !ok {
		t.Fatalf("expected FocusClient to succeed, calls=%v", s.calls)
	}
	want := []string{
		"hyprctl -j clients",
		"hyprctl -j monitors",
		"hyprctl dispatch workspace 4",
		"hyprctl dispatch focuswindow address:0xnew",
	}
	if !reflect.DeepEqual(s.calls, want) {
		t.Fatalf("calls = %v, want %v", s.calls, want)
	}
}

func TestFocusClientHyprlandWorkspaceVariants(t *testing.T) {
	cases := []struct {
		name      string
		workspace string
		want      []string
	}{
		{"hidden", `{"id":10,"name":"2-10"}`, []string{"hyprctl -j monitors", "hyprctl dispatch workspace 10"}},
		{"named", `{"id":-98,"name":"notes"}`, []string{"hyprctl -j monitors", "hyprctl dispatch workspace name:notes"}},
		{"shown", `{"id":13,"name":"1-3"}`, []string{"hyprctl -j monitors"}},
		{"special", `{"id":-99,"name":"special:term"}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := twoKittiesHyprland()
			s.answers["hyprctl -j clients"] = fakeAnswer{out: `[{"address":"0xk","pid":300,"focusHistoryID":2,"workspace":` + tc.workspace + `}]`}
			s.answers["hyprctl -j monitors"] = fakeAnswer{out: `[{"activeWorkspace":{"id":2,"name":"2-2"}},{"activeWorkspace":{"id":13,"name":"1-3"}}]`}
			ok := s.focuser("linux", hyprEnv).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201})
			if !ok {
				t.Fatalf("expected FocusClient true, calls=%v", s.calls)
			}
			want := append(append([]string{"hyprctl -j clients"}, tc.want...), "hyprctl dispatch focuswindow address:0xk")
			if !reflect.DeepEqual(s.calls, want) {
				t.Fatalf("calls = %v, want %v", s.calls, want)
			}
		})
	}
}

func TestFocusClientHyprlandLuaDispatchFallback(t *testing.T) {
	s := twoKittiesHyprland()
	refused := fakeAnswer{
		out: "error: [string \"return hl.dispatch(focuswindow address:0xnew)\"]:1: ')' expected\n → Note: dispatch in lua is a shorthand for hl.dispatch(...)",
		err: errors.New("exit status 7"),
	}
	delete(s.answers, "hyprctl dispatch")
	s.answers["hyprctl dispatch workspace"] = refused
	s.answers["hyprctl dispatch focuswindow"] = refused
	s.answers["hyprctl dispatch hl."] = fakeAnswer{out: "ok\n"}

	ok := s.focuser("linux", hyprEnv).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201})
	if !ok {
		t.Fatalf("expected FocusClient true on Lua Hyprland, calls=%v", s.calls)
	}
	want := []string{
		"hyprctl -j clients",
		"hyprctl -j monitors",
		"hyprctl dispatch workspace 4",
		`hyprctl dispatch hl.dsp.focus({ workspace = 4 })`,
		"hyprctl dispatch focuswindow address:0xnew",
		`hyprctl dispatch hl.dsp.focus({ window = "address:0xnew" })`,
	}
	if !reflect.DeepEqual(s.calls, want) {
		t.Fatalf("calls = %v, want %v", s.calls, want)
	}
}

func TestFocusClientHyprlandPrefersTargetClientEnv(t *testing.T) {
	s := twoKittiesHyprland()
	s.procs[200] = fakeProc{
		name:   "tmux: client",
		parent: 300,
		env:    map[string]string{"HYPRLAND_INSTANCE_SIGNATURE": "sig-new", "WAYLAND_DISPLAY": "wayland-1"},
	}
	ok := s.focuser("linux", map[string]string{"HYPRLAND_INSTANCE_SIGNATURE": "sig-stale"}).FocusClient(
		context.Background(), Client{PID: 200}, &Client{PID: 201},
	)
	if !ok {
		t.Fatal("expected FocusClient true")
	}
	if len(s.envs) == 0 || !slices.Contains(s.envs[0], "HYPRLAND_INSTANCE_SIGNATURE=sig-new") {
		t.Fatalf("expected target client HYPRLAND_INSTANCE_SIGNATURE=sig-new, got %v", s.envs)
	}
}

func TestFocusClientHyprlandSamePIDGuards(t *testing.T) {
	// Single window shared by two tabs without tab IPC -> must return false so tmux falls back.
	s := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 300},
			201: {name: "tmux: client", parent: 300},
			300: {name: "ghostty", parent: 1},
		},
		answers: map[string]fakeAnswer{
			"hyprctl -j clients": {out: `[{"address":"0xonly","pid":300,"focusHistoryID":0}]`},
			"hyprctl dispatch":   {out: "ok"},
		},
	}
	if s.focuser("linux", hyprEnv).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected false for 2 tabs in 1 window without tab IPC, calls=%v", s.calls)
	}

	// Single-instance terminal with exactly 2 OS windows -> focuses the non-focused window.
	s.calls = nil
	s.answers["hyprctl -j clients"] = fakeAnswer{out: `[
		{"address":"0xcur","pid":300,"focusHistoryID":0},
		{"address":"0xother","pid":300,"focusHistoryID":3}
	]`}
	if !s.focuser("linux", hyprEnv).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected true for 2-window single-instance terminal, calls=%v", s.calls)
	}
	if got := s.calls[len(s.calls)-1]; got != "hyprctl dispatch focuswindow address:0xother" {
		t.Fatalf("expected focuswindow 0xother, got %v", s.calls)
	}

	// Single-instance terminal with 3 OS windows -> ambiguous without tab IPC -> false.
	s.calls = nil
	s.answers["hyprctl -j clients"] = fakeAnswer{out: `[
		{"address":"0xcur","pid":300,"focusHistoryID":0},
		{"address":"0xa","pid":300,"focusHistoryID":1},
		{"address":"0xb","pid":300,"focusHistoryID":2}
	]`}
	if s.focuser("linux", hyprEnv).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected false for ambiguous 3-window single-instance terminal, calls=%v", s.calls)
	}
}

func TestFocusClientKittyTabRemoteControl(t *testing.T) {
	// Two tabs in the SAME kitty process on a Wayland compositor without window raising.
	s := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 250, env: map[string]string{"KITTY_LISTEN_ON": "unix:/tmp/kitty-300", "KITTY_PID": "300"}},
			250: {name: "fish", parent: 300},
			201: {name: "tmux: client", parent: 300},
			300: {name: "kitty", parent: 1},
		},
		paths: map[string]bool{"kitten": true},
	}
	gnomeWayland := map[string]string{"WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0"}
	if !s.focuser("linux", gnomeWayland).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected true when switching tabs inside same kitty on GNOME Wayland, calls=%v", s.calls)
	}
	if !slices.Contains(s.calls, "kitten @ --to unix:/tmp/kitty-300 focus-window --match pid:250") {
		t.Fatalf("expected kitten focus-window call, got %v", s.calls)
	}

	// Two SEPARATE kitty processes on GNOME Wayland (sharing parent systemd/compositor 10):
	// kitten succeeds inside the background kitty, but the OS window cannot be raised -> must return false.
	s2 := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 300, env: map[string]string{"KITTY_LISTEN_ON": "unix:/tmp/kitty-300", "KITTY_PID": "300"}},
			201: {name: "tmux: client", parent: 400},
			300: {name: "kitty", parent: 10},
			400: {name: "kitty", parent: 10},
			10:  {name: "gnome-shell", parent: 1},
		},
		paths: map[string]bool{"kitten": true},
	}
	if s2.focuser("linux", gnomeWayland).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected false when separate kitty window cannot be raised on GNOME Wayland, calls=%v", s2.calls)
	}
}

func TestFocusClientWezTermTabAndRaise(t *testing.T) {
	s := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 300, env: map[string]string{"WEZTERM_PANE": "7", "WEZTERM_UNIX_SOCKET": "/tmp/wez.sock"}},
			201: {name: "tmux: client", parent: 300},
			300: {name: "wezterm-gui", parent: 1},
		},
		paths: map[string]bool{"wezterm": true},
		answers: map[string]fakeAnswer{
			"hyprctl -j clients": {out: `[{"address":"0xwz","pid":300,"focusHistoryID":0}]`},
			"hyprctl dispatch":   {out: "ok"},
		},
	}
	if !s.focuser("linux", hyprEnv).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected true for WezTerm tab focus, calls=%v", s.calls)
	}
	if s.calls[0] != "wezterm cli activate-pane --pane-id 7" {
		t.Fatalf("unexpected first call: %v", s.calls)
	}
	if !slices.Contains(s.envs[0], "WEZTERM_UNIX_SOCKET=/tmp/wez.sock") {
		t.Fatalf("expected WEZTERM_UNIX_SOCKET env passed to wezterm, got %v", s.envs[0])
	}
}

func TestFocusClientSwayAndNiri(t *testing.T) {
	s := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 300},
			201: {name: "tmux: client", parent: 400},
			300: {name: "foot", parent: 1},
			400: {name: "foot", parent: 1},
		},
		paths: map[string]bool{"swaymsg": true, "niri": true},
		answers: map[string]fakeAnswer{
			"swaymsg -t get_tree": {out: `{"id":1,"nodes":[{"id":42,"pid":300,"focused":false},{"id":43,"pid":400,"focused":true}]}`},
			"niri msg -j windows": {out: `[{"id":99,"pid":300,"is_focused":false},{"id":100,"pid":400,"is_focused":true}]`},
		},
	}

	if !s.focuser("linux", map[string]string{"SWAYSOCK": "/run/user/1000/sway.sock"}).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected Sway focus to succeed, calls=%v", s.calls)
	}
	if !slices.Contains(s.calls, "swaymsg [con_id=42] focus") {
		t.Fatalf("expected swaymsg focus call, got %v", s.calls)
	}

	s.calls = nil
	if !s.focuser("linux", map[string]string{"NIRI_SOCKET": "/run/user/1000/niri.sock"}).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected Niri focus to succeed, calls=%v", s.calls)
	}
	if !slices.Contains(s.calls, "niri msg action focus-window --id 99") {
		t.Fatalf("expected niri focus-window call, got %v", s.calls)
	}
}

func TestFocusClientX11XdotoolAndWmctrl(t *testing.T) {
	x11Env := map[string]string{"DISPLAY": ":0"}
	s := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 300},
			201: {name: "tmux: client", parent: 400},
			300: {name: "alacritty", parent: 1},
			400: {name: "alacritty", parent: 1},
		},
		paths: map[string]bool{"xdotool": true},
		answers: map[string]fakeAnswer{
			"xdotool search --onlyvisible": {err: errors.New("exit status 1")},
			"xdotool search --pid 200":     {err: errors.New("exit status 1")},
			"xdotool search --pid 300":     {out: "1001\n1002\n"},
		},
	}
	if !s.focuser("linux", x11Env).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected xdotool minimized window focus to succeed, calls=%v", s.calls)
	}
	if got := s.calls[len(s.calls)-1]; got != "xdotool windowactivate 1002" {
		t.Fatalf("calls = %v", s.calls)
	}

	// wmctrl fallback
	s.calls = nil
	s.paths = map[string]bool{"wmctrl": true}
	s.answers = map[string]fakeAnswer{
		"wmctrl -lp": {out: "0x01 0 400 host alacritty\n0x02 0 300 host alacritty\n"},
	}
	if !s.focuser("linux", x11Env).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected wmctrl focus to succeed, calls=%v", s.calls)
	}
	if got := s.calls[len(s.calls)-1]; got != "wmctrl -i -a 0x02" {
		t.Fatalf("calls = %v", s.calls)
	}
}

func TestFocusClientDarwinAppAndTabSelection(t *testing.T) {
	kittyExe := "/Applications/kitty.app/Contents/MacOS/kitty"
	s := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 300},
			201: {name: "tmux: client", parent: 400},
			300: {name: "kitty", parent: 1, exe: kittyExe},
			400: {name: "kitty", parent: 1, exe: kittyExe},
		},
		answers: map[string]fakeAnswer{
			"osascript -l JavaScript": {out: "true\n"},
		},
	}
	if !s.focuser("darwin", nil).FocusClient(context.Background(), Client{PID: 200, TTY: "/dev/ttys002"}, &Client{PID: 201, TTY: "/dev/ttys001"}) {
		t.Fatalf("expected darwin kitty activation to succeed, calls=%v", s.calls)
	}
	if last := s.calls[len(s.calls)-1]; !strings.HasPrefix(last, "osascript -l JavaScript -e ") || !strings.HasSuffix(last, " 300") {
		t.Fatalf("expected JXA activation for pid 300, got %v", s.calls)
	}

	// Kitty bundle sibling kitten when remote control is set on macOS.
	s.calls = nil
	s.procs[200] = fakeProc{
		name:   "tmux: client",
		parent: 300,
		env:    map[string]string{"KITTY_LISTEN_ON": "unix:/tmp/kitty-300", "KITTY_PID": "300"},
	}
	if !s.focuser("darwin", nil).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected darwin kitty tab+activate to succeed, calls=%v", s.calls)
	}
	wantKitten := filepath.Join(filepath.Dir(kittyExe), "kitten") + " @ --to unix:/tmp/kitty-300 focus-window --match pid:200"
	if s.calls[0] != wantKitten {
		t.Fatalf("first call = %q, want %q", s.calls[0], wantKitten)
	}

	// Same macOS app PID without tab selection -> false.
	sSame := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 300},
			201: {name: "tmux: client", parent: 300},
			300: {name: "ghostty", parent: 1, exe: "/Applications/Ghostty.app/Contents/MacOS/ghostty"},
		},
	}
	if sSame.focuser("darwin", nil).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected false for same macOS app PID without tab switch, calls=%v", sSame.calls)
	}

	// iTerm2 AppleScript matches exact TTY even when both clients are in iTerm2.
	sITerm := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 301},
			201: {name: "tmux: client", parent: 302},
			301: {name: "iTermServer-3.5", parent: 1},
			302: {name: "iTermServer-3.5", parent: 1},
		},
		answers: map[string]fakeAnswer{"osascript": {out: "found\n"}},
	}
	if !sITerm.focuser("darwin", nil).FocusClient(context.Background(), Client{PID: 200, TTY: "/dev/ttys004"}, &Client{PID: 201, TTY: "/dev/ttys001"}) {
		t.Fatalf("expected iTerm2 AppleScript focus to succeed, calls=%v", sITerm.calls)
	}
	if len(sITerm.calls) != 1 || !strings.Contains(sITerm.calls[0], `tell application "iTerm2"`) || !strings.HasSuffix(sITerm.calls[0], " /dev/ttys004") {
		t.Fatalf("unexpected iTerm2 calls: %v", sITerm.calls)
	}

	// When iTerm2 AppleScript fails (e.g. Automation denied) and BOTH clients are in iTerm2 -> false.
	sITerm.calls = nil
	sITerm.answers["osascript"] = fakeAnswer{err: errors.New("-1743")}
	if sITerm.focuser("darwin", nil).FocusClient(context.Background(), Client{PID: 200, TTY: "/dev/ttys004"}, &Client{PID: 201, TTY: "/dev/ttys001"}) {
		t.Fatalf("expected false when iTerm2 AppleScript fails between two iTerm2 clients, calls=%v", sITerm.calls)
	}
}

func TestFocusClientHerdr(t *testing.T) {
	s := &fakeSystem{
		procs: map[int]fakeProc{
			200: {name: "tmux: client", parent: 60},
			201: {name: "tmux: client", parent: 400},
			60:  {name: "herdr-core", parent: 1, exe: "/opt/herdr/bin/herdr-core (deleted)"},
			70:  {name: "herdr-app", parent: 1, exe: "/opt/herdr/app/herdr-app"},
			400: {name: "kitty", parent: 1},
		},
		paths: map[string]bool{"xdotool": true},
		answers: map[string]fakeAnswer{
			"pgrep -n -x herdr-app":                   {out: "70\n"},
			"/opt/herdr/bin/herdr-core ls --json":     {out: `{"terminals":[{"address":"t1"},{"address":"t2"}]}`},
			"/opt/herdr/bin/herdr-core get t1 --json": {out: `{"address":"t1","pid":999}`},
			"/opt/herdr/bin/herdr-core get t2 --json": {out: `{"address":"t2","pid":200}`},
			"xdotool search --onlyvisible --pid 70":   {out: "58720257\n"},
		},
	}
	if !s.focuser("linux", map[string]string{"DISPLAY": ":0"}).FocusClient(context.Background(), Client{PID: 200}, &Client{PID: 201}) {
		t.Fatalf("expected Herdr focus to succeed, calls=%v", s.calls)
	}
	if !slices.Contains(s.calls, "/opt/herdr/app/herdr-app do agent.focus --terminal t2") ||
		s.calls[len(s.calls)-1] != "xdotool windowactivate 58720257" {
		t.Fatalf("unexpected Herdr calls: %v", s.calls)
	}
}

func TestFocusClientSSHClientReturnsFalse(t *testing.T) {
	s := twoKittiesHyprland()
	s.procs[500] = fakeProc{name: "tmux: client", parent: 501}
	s.procs[501] = fakeProc{name: "sshd", parent: 1}
	if s.focuser("linux", hyprEnv).FocusClient(context.Background(), Client{PID: 500}, &Client{PID: 201}) {
		t.Fatal("expected false for SSH tmux client without local GUI window")
	}
}

func TestParseNullEnvAndProcArgs2(t *testing.T) {
	env := parseNullEnv([]byte("FOO=bar\x00KITTY_LISTEN_ON=unix:/tmp/k=1\x00\x00INVALID\x00"))
	if env["FOO"] != "bar" || env["KITTY_LISTEN_ON"] != "unix:/tmp/k=1" || len(env) != 2 {
		t.Fatalf("unexpected parseNullEnv result: %+v", env)
	}

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(2))
	buf.WriteString("/Applications/kitty.app/Contents/MacOS/kitty")
	buf.Write([]byte{0, 0, 0, 0}) // padding
	buf.WriteString("kitty\x00")
	buf.WriteString("--single-instance\x00")
	buf.WriteString("KITTY_PID=300\x00")
	buf.WriteString("KITTY_LISTEN_ON=unix:/tmp/kitty-300\x00")
	buf.WriteByte(0)

	exe, parsedEnv := parseProcArgs2(buf.Bytes())
	if exe != "/Applications/kitty.app/Contents/MacOS/kitty" {
		t.Fatalf("exe = %q", exe)
	}
	if parsedEnv["KITTY_PID"] != "300" || parsedEnv["KITTY_LISTEN_ON"] != "unix:/tmp/kitty-300" {
		t.Fatalf("parsedEnv = %+v", parsedEnv)
	}
}
