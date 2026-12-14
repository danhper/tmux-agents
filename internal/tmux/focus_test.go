package tmux

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/danhper/tmux-agents/internal/termfocus"
)

type fakeFocuser struct {
	results map[int]bool // keyed by target.PID
	calls   []struct {
		target  termfocus.Client
		current *termfocus.Client
	}
}

func (f *fakeFocuser) FocusClient(_ context.Context, target termfocus.Client, current *termfocus.Client) bool {
	var curCopy *termfocus.Client
	if current != nil {
		c := *current
		curCopy = &c
	}
	f.calls = append(f.calls, struct {
		target  termfocus.Client
		current *termfocus.Client
	}{target: target, current: curCopy})
	return f.results[target.PID]
}

func clientRow(tty, pid, sessID, sessName, activity, flags string) string {
	return strings.Join([]string{tty, pid, sessID, sessName, activity, flags}, fieldSep)
}

func TestFocusPaneFocusesOtherTerminalInsteadOfSwitchingClient(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{
		"list-clients": strings.Join([]string{
			clientRow("/dev/pts/0", "1001", "$0", "work", "100", "attached,focused,UTF-8"),
			clientRow("/dev/pts/3", "2002", "$1", "personal", "90", "attached,UTF-8"),
		}, "\n"),
		"display-message -p -t %10": "$0" + fieldSep + "work",
	}}
	foc := &fakeFocuser{results: map[int]bool{2002: true}}
	c := &Client{
		Runner:  r,
		Focuser: foc,
		Getenv:  func(string) string { return "" },
	}

	err := c.FocusPaneWithOptions(context.Background(), FocusOptions{
		SessionName:  "personal",
		WindowID:     "@5",
		PaneID:       "%7",
		SourcePaneID: "%10",
	})
	if err != nil {
		t.Fatalf("FocusPaneWithOptions: %v", err)
	}

	// Must select the target window/pane in session $1 and NEVER switch-client on /dev/pts/0.
	for _, call := range r.calls {
		if call[0] == "switch-client" {
			t.Fatalf("unexpected switch-client when focusing another terminal: %v", r.calls)
		}
	}
	wantSelects := [][]string{
		{"select-window", "-t", "$1:@5"},
		{"select-pane", "-t", "%7"},
	}
	gotSelects := r.calls[len(r.calls)-2:]
	if !reflect.DeepEqual(gotSelects, wantSelects) {
		t.Fatalf("select calls = %v, want %v", gotSelects, wantSelects)
	}
	if len(foc.calls) != 1 || foc.calls[0].target != (termfocus.Client{PID: 2002, TTY: "/dev/pts/3"}) {
		t.Fatalf("unexpected focuser calls: %+v", foc.calls)
	}
	if foc.calls[0].current == nil || *foc.calls[0].current != (termfocus.Client{PID: 1001, TTY: "/dev/pts/0"}) {
		t.Fatalf("expected current client passed to focuser, got %+v", foc.calls[0].current)
	}
}

func TestFocusPaneSameSessionDoesNotSwitchOrRaiseWindow(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{
		"list-clients": strings.Join([]string{
			clientRow("/dev/pts/0", "1001", "$0", "work", "100", "attached,focused,UTF-8"),
			clientRow("/dev/pts/3", "2002", "$1", "personal", "90", "attached,UTF-8"),
		}, "\n"),
		"display-message -p -t %10": "$0" + fieldSep + "work",
	}}
	foc := &fakeFocuser{results: map[int]bool{2002: true}}
	c := &Client{
		Runner:  r,
		Focuser: foc,
		Getenv:  func(string) string { return "" },
	}

	if err := c.FocusPaneWithOptions(context.Background(), FocusOptions{
		SessionName:  "work",
		WindowID:     "@2",
		PaneID:       "%4",
		SourcePaneID: "%10",
	}); err != nil {
		t.Fatalf("FocusPaneWithOptions: %v", err)
	}
	if len(foc.calls) != 0 {
		t.Fatalf("should not focus another terminal for same session, got %+v", foc.calls)
	}
	for _, call := range r.calls {
		if call[0] == "switch-client" {
			t.Fatalf("unexpected switch-client for same session: %v", r.calls)
		}
	}
	wantSelects := [][]string{
		{"select-window", "-t", "$0:@2"},
		{"select-pane", "-t", "%4"},
	}
	if got := r.calls[len(r.calls)-2:]; !reflect.DeepEqual(got, wantSelects) {
		t.Fatalf("select calls = %v, want %v", got, wantSelects)
	}
}

func TestFocusPaneFallsBackToSwitchClientWhenWindowFocusFails(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{
		"list-clients": strings.Join([]string{
			clientRow("/dev/pts/0", "1001", "$0", "work", "100", "attached,focused,UTF-8"),
			clientRow("/dev/pts/3", "2002", "$1", "personal", "90", "attached,UTF-8"),
		}, "\n"),
		"display-message -p -t %10": "$0" + fieldSep + "work",
	}}
	foc := &fakeFocuser{results: map[int]bool{}} // FocusClient returns false
	c := &Client{
		Runner:  r,
		Focuser: foc,
		Getenv:  func(string) string { return "" },
	}

	if err := c.FocusPaneWithOptions(context.Background(), FocusOptions{
		SessionName:  "personal",
		WindowID:     "@5",
		PaneID:       "%7",
		SourcePaneID: "%10",
	}); err != nil {
		t.Fatalf("FocusPaneWithOptions: %v", err)
	}
	if len(foc.calls) != 1 {
		t.Fatalf("expected 1 focus attempt, got %+v", foc.calls)
	}
	last := r.calls[len(r.calls)-1]
	wantSwitch := []string{"switch-client", "-c", "/dev/pts/0", "-t", "$1"}
	if !reflect.DeepEqual(last, wantSwitch) {
		t.Fatalf("last call = %v, want %v (all=%v)", last, wantSwitch, r.calls)
	}
}

func TestFocusPaneTriesMultipleTargetClientsByActivity(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{
		"list-clients": strings.Join([]string{
			clientRow("/dev/pts/0", "1001", "$0", "work", "200", "attached,focused,UTF-8"),
			clientRow("/dev/pts/2", "2001", "$1", "personal", "150", "attached,UTF-8"), // e.g. SSH client (newer)
			clientRow("/dev/pts/3", "2002", "$1", "personal", "120", "attached,UTF-8"), // local terminal
		}, "\n"),
		"display-message -p -t %10": "$0" + fieldSep + "work",
	}}
	foc := &fakeFocuser{results: map[int]bool{2001: false, 2002: true}}
	c := &Client{
		Runner:  r,
		Focuser: foc,
		Getenv:  func(string) string { return "" },
	}

	if err := c.FocusPaneWithOptions(context.Background(), FocusOptions{
		SessionName:  "personal",
		WindowID:     "@5",
		PaneID:       "%7",
		SourcePaneID: "%10",
	}); err != nil {
		t.Fatalf("FocusPaneWithOptions: %v", err)
	}
	if len(foc.calls) != 2 || foc.calls[0].target.PID != 2001 || foc.calls[1].target.PID != 2002 {
		t.Fatalf("expected attempts 2001 then 2002, got %+v", foc.calls)
	}
	for _, call := range r.calls {
		if call[0] == "switch-client" {
			t.Fatalf("unexpected switch-client when second client focus succeeded: %v", r.calls)
		}
	}
}

func TestFocusPaneDetachedSessionSwitchesCurrentClient(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{
		"list-clients":              clientRow("/dev/pts/0", "1001", "$0", "work", "100", "attached,focused,UTF-8"),
		"display-message -p -t %10": "$0" + fieldSep + "work",
	}}
	foc := &fakeFocuser{results: map[int]bool{1001: true}}
	c := &Client{
		Runner:  r,
		Focuser: foc,
		Getenv:  func(string) string { return "" },
	}

	if err := c.FocusPaneWithOptions(context.Background(), FocusOptions{
		SessionName:  "detached-bg",
		WindowID:     "@9",
		PaneID:       "%12",
		SourcePaneID: "%10",
	}); err != nil {
		t.Fatalf("FocusPaneWithOptions: %v", err)
	}
	if len(foc.calls) != 0 {
		t.Fatalf("should not invoke focuser for detached session, got %+v", foc.calls)
	}
	wantTail := [][]string{
		{"switch-client", "-c", "/dev/pts/0", "-t", "detached-bg"},
		{"select-window", "-t", "@9"},
		{"select-pane", "-t", "%12"},
	}
	if got := r.calls[len(r.calls)-3:]; !reflect.DeepEqual(got, wantTail) {
		t.Fatalf("calls = %v, want tail %v", r.calls, wantTail)
	}
}

func TestFocusPaneResolvesCurrentClientInPopupWithoutTMUXPane(t *testing.T) {
	// Case 1: focus-events on -> single focused client identifies current terminal.
	r := &fakeRunner{responses: map[string]string{
		"list-clients": strings.Join([]string{
			clientRow("/dev/pts/0", "1001", "$0", "work", "100", "attached,focused,UTF-8"),
			clientRow("/dev/pts/3", "2002", "$1", "personal", "200", "attached,UTF-8"),
		}, "\n"),
	}}
	foc := &fakeFocuser{results: map[int]bool{2002: true}}
	c := &Client{
		Runner:  r,
		Focuser: foc,
		Getenv: func(k string) string {
			if k == "TMUX" {
				return "/tmp/tmux-1000/default,999,0"
			}
			return ""
		},
	}

	if err := c.FocusPane(context.Background(), "personal", "@5", "%7"); err != nil {
		t.Fatalf("FocusPane: %v", err)
	}
	if len(foc.calls) != 1 || foc.calls[0].target.PID != 2002 || foc.calls[0].current == nil || foc.calls[0].current.PID != 1001 {
		t.Fatalf("expected target 2002 from focused current 1001, got %+v", foc.calls)
	}

	// Case 2: focus-events off -> both report focused -> falls back to display-message #{client_tty}.
	r.calls = nil
	foc.calls = nil
	r.responses["list-clients"] = strings.Join([]string{
		clientRow("/dev/pts/0", "1001", "$0", "work", "100", "attached,focused,UTF-8"),
		clientRow("/dev/pts/3", "2002", "$1", "personal", "200", "attached,focused,UTF-8"),
	}, "\n")
	r.responses["display-message -p #{client_tty}"] = "/dev/pts/0"

	if err := c.FocusPane(context.Background(), "personal", "@5", "%7"); err != nil {
		t.Fatalf("FocusPane (focus-events off): %v", err)
	}
	if len(foc.calls) != 1 || foc.calls[0].target.PID != 2002 || foc.calls[0].current == nil || foc.calls[0].current.PID != 1001 {
		t.Fatalf("expected target 2002 from display-message client 1001, got %+v", foc.calls)
	}
}

func TestFocusPaneOutsideTmuxFocusesAttachedClient(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{
		"list-clients": clientRow("/dev/pts/3", "2002", "$1", "personal", "200", "attached,UTF-8"),
	}}
	foc := &fakeFocuser{results: map[int]bool{2002: true}}
	c := &Client{
		Runner:  r,
		Focuser: foc,
		Getenv:  func(string) string { return "" }, // TMUX unset
	}

	if err := c.FocusPane(context.Background(), "personal", "@5", "%7"); err != nil {
		t.Fatalf("FocusPane outside tmux: %v", err)
	}
	if len(foc.calls) != 1 || foc.calls[0].target.PID != 2002 || foc.calls[0].current != nil {
		t.Fatalf("expected target 2002 with nil current client, got %+v", foc.calls)
	}
	for _, call := range r.calls {
		if call[0] == "switch-client" {
			t.Fatalf("unexpected switch-client outside tmux: %v", r.calls)
		}
	}
}

func TestSelectWindowAndPaneTargetsGroupedSessionWithoutDisturbingOther(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}

	ctx := context.Background()
	r := isolatedTmuxRunner{socket: fmt.Sprintf("tmux-agents-focus-%d-%d", os.Getpid(), time.Now().UnixNano())}
	c := &Client{Runner: r}
	t.Cleanup(func() {
		_, _ = r.Run(ctx, "kill-server")
	})

	if _, err := r.Run(ctx, "-f", "/dev/null", "new-session", "-d", "-s", "work.dot", "sleep 30"); err != nil {
		t.Fatalf("new-session: %v", err)
	}
	win0, err := r.Run(ctx, "display-message", "-p", "-t", "$0", "#{window_id}")
	if err != nil {
		t.Fatalf("win0: %v", err)
	}
	pane0, err := r.Run(ctx, "display-message", "-p", "-t", "$0", "#{pane_id}")
	if err != nil {
		t.Fatalf("pane0: %v", err)
	}
	win1, err := r.Run(ctx, "new-window", "-t", "$0", "-P", "-F", "#{window_id}", "sleep 30")
	if err != nil {
		t.Fatalf("new-window: %v", err)
	}
	// Group a second session $1 with $0; $0 currently views win1, $1 starts on win1 too.
	if _, err := r.Run(ctx, "new-session", "-d", "-t", "$0", "-s", "other"); err != nil {
		t.Fatalf("new grouped session: %v", err)
	}
	if _, err := r.Run(ctx, "select-window", "-t", "$0:"+win1); err != nil {
		t.Fatalf("select $0 win1: %v", err)
	}

	// Select win0/pane0 specifically in session $1; $0 must remain on win1.
	if err := c.selectWindowAndPane(ctx, "$1", win0, pane0); err != nil {
		t.Fatalf("selectWindowAndPane: %v", err)
	}

	active0, err := r.Run(ctx, "display-message", "-p", "-t", "$0", "#{window_id}")
	if err != nil || active0 != win1 {
		t.Fatalf("$0 active window = %q (err=%v), want %q", active0, err, win1)
	}
	active1, err := r.Run(ctx, "display-message", "-p", "-t", "$1", "#{window_id}")
	if err != nil || active1 != win0 {
		t.Fatalf("$1 active window = %q (err=%v), want %q", active1, err, win0)
	}
}
