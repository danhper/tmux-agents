package tmux

import (
	"context"
	"strings"
	"testing"
)

func TestResolveWidth(t *testing.T) {
	cases := []struct {
		spec  string
		width int
		want  int
	}{
		{"30", 200, 30},
		{"15%", 200, 30},
		{"15%", 0, 0},
		{"1%", 50, 1},
		{"bogus", 200, 30},
		{"150%", 200, 30},
		{"", 100, 15},
	}
	for _, tc := range cases {
		if got := resolveWidth(tc.spec, tc.width); got != tc.want {
			t.Errorf("resolveWidth(%q, %d) = %d, want %d", tc.spec, tc.width, got, tc.want)
		}
	}
}

func TestTargetWidthKeepsStoredWidthUntilSpecChanges(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{}}
	c := &Client{Runner: r}

	opts := map[string]string{OptSidebarWidth: "15%", OptSidebarWidthCols: "42", OptSidebarWidthFrom: "15%"}
	if got := c.targetWidth(context.Background(), opts, 300); got != 42 {
		t.Fatalf("stored width: got %d, want 42", got)
	}
	if len(r.calls) != 0 {
		t.Fatalf("expected no tmux calls when the stored width is current, got %v", r.calls)
	}

	opts[OptSidebarWidth] = "20%"
	if got := c.targetWidth(context.Background(), opts, 300); got != 60 {
		t.Fatalf("changed spec: got %d, want 60", got)
	}
	want := []string{
		"set-option -g @sidebar_width_cols 60",
		"set-option -g @sidebar_width_from 20%",
	}
	if len(r.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", r.calls, want)
	}
	for i, call := range r.calls {
		if got := strings.Join(call, " "); got != want[i] {
			t.Fatalf("call %d = %q, want %q", i, got, want[i])
		}
	}
}

func syncLine(win, width, zoomed, layout, synced, pane, paneWidth, role string) string {
	return strings.Join([]string{win, width, zoomed, layout, synced, pane, paneWidth, role}, fieldSep)
}

func resizeCalls(calls [][]string) []string {
	var out []string
	for _, call := range calls {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "resize-pane") {
			out = append(out, joined)
		}
	}
	return out
}

func TestSyncWidthResizesDriftedSidebars(t *testing.T) {
	out := strings.Join([]string{
		syncLine("@1", "200", "0", "L1", "", "%1", "41", "sidebar"),
		syncLine("@1", "200", "0", "L1", "", "%2", "158", ""),
		syncLine("@2", "200", "0", "L2", "", "%3", "30", "sidebar"),  // already right
		syncLine("@3", "200", "1", "L3", "", "%4", "200", "sidebar"), // zoomed
		syncLine("@4", "200", "0", "L4", "", "%5", "10", "sidebar"),  // excluded
		syncLine("@1", "200", "0", "L1", "", "%1", "41", "sidebar"),  // grouped session duplicate
	}, "\n")
	r := &fakeRunner{responses: map[string]string{
		"list-panes -a":   out,
		"show-options -g": "@sidebar_width 15%\n@sidebar_width_cols 30\n@sidebar_width_from 15%\n",
	}}
	c := &Client{Runner: r}
	if err := c.SyncWidth(context.Background(), "", "@4"); err != nil {
		t.Fatalf("SyncWidth: %v", err)
	}
	got := resizeCalls(r.calls)
	want := "set-option -g @sidebar_syncing 1 ; resize-pane -t %1 -x 30 ; set-option -gu @sidebar_syncing ; set-option -wF -t @1 @sidebar_synced_layout 30:#{window_layout}"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("resize calls = %v, want [%q]", got, want)
	}
}

func TestSyncWidthSkipsLayoutItAlreadySynced(t *testing.T) {
	// The window is too narrow to reach 30 columns: after one attempt the
	// layout is remembered and the hook-triggered re-run must not resize again.
	r := &fakeRunner{responses: map[string]string{
		"list-panes -t @1": syncLine("@1", "30", "0", "L1", "30:L1", "%1", "26", "sidebar"),
		"show-options -g":  "@sidebar_width 30\n@sidebar_width_cols 30\n@sidebar_width_from 30\n",
	}}
	c := &Client{Runner: r}
	if err := c.SyncWidth(context.Background(), "@1", ""); err != nil {
		t.Fatalf("SyncWidth: %v", err)
	}
	if got := resizeCalls(r.calls); len(got) != 0 {
		t.Fatalf("expected no resize for an already-synced layout, got %v", got)
	}

	// A new target makes the memo stale.
	r.calls = nil
	r.responses["show-options -g"] = "@sidebar_width 30\n@sidebar_width_cols 28\n@sidebar_width_from 30\n"
	if err := c.SyncWidth(context.Background(), "@1", ""); err != nil {
		t.Fatalf("SyncWidth: %v", err)
	}
	if got := resizeCalls(r.calls); len(got) != 1 {
		t.Fatalf("expected one resize after the target changed, got %v", got)
	}
}

func TestToggleUsesStoredSidebarWidth(t *testing.T) {
	r := &fakeRunner{responses: map[string]string{
		"list-panes -t @1":         "%1" + fieldSep + "",
		"show-options -g":          "@sidebar_width 15%\n@sidebar_width_cols 37\n@sidebar_width_from 15%\n",
		"display-message -p -t @1": "250",
		"split-window":             "%9",
	}}
	c := &Client{Runner: r}
	if err := c.Toggle(context.Background(), ToggleOptions{WindowID: "@1", BinaryPath: "/bin/tmux-agents"}); err != nil {
		t.Fatalf("Toggle: %v", err)
	}
	for _, call := range r.calls {
		if call[0] == "split-window" {
			if joined := strings.Join(call, " "); !strings.Contains(joined, " -l 37 ") {
				t.Fatalf("expected split with stored width 37, got %q", joined)
			}
			return
		}
	}
	t.Fatalf("no split-window call: %v", r.calls)
}

func TestBindDragEndRespectsUserBinding(t *testing.T) {
	bound := func(r *fakeRunner) bool {
		for _, call := range r.calls {
			if call[0] == "bind-key" {
				return true
			}
		}
		return false
	}

	// Unbound (tmux reports an error): bind it.
	r := &fakeRunner{responses: map[string]string{}}
	(&Client{Runner: r}).bindDragEnd(context.Background())
	if !bound(r) {
		t.Fatalf("expected bind-key when %s is unbound, calls=%v", dragEndKey, r.calls)
	}

	// Already ours (config reload): rebind.
	r = &fakeRunner{responses: map[string]string{
		"list-keys": "bind-key -T root MouseDragEnd1Border if-shell -F #{@sidebar_dragging} ...",
	}}
	(&Client{Runner: r}).bindDragEnd(context.Background())
	if !bound(r) {
		t.Fatalf("expected our own binding to be refreshed, calls=%v", r.calls)
	}

	// The user's own binding: leave it.
	r = &fakeRunner{responses: map[string]string{
		"list-keys": "bind-key -T root MouseDragEnd1Border display-message hi",
	}}
	(&Client{Runner: r}).bindDragEnd(context.Background())
	if bound(r) {
		t.Fatalf("expected the user's binding to be kept, calls=%v", r.calls)
	}
}
