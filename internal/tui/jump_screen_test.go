package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type fakeScreens struct {
	mu    sync.Mutex
	rows  map[string][]string
	err   error
	calls []string
}

func (f *fakeScreens) load(_ context.Context, it JumpItem) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, it.screenKey())
	if f.err != nil {
		return nil, f.err
	}
	return f.rows[it.screenKey()], nil
}

func (f *fakeScreens) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func shellItem(host, pane string) JumpItem {
	return JumpItem{Host: host, PaneID: pane, SessionName: "main", WindowName: "fish", Title: "fish", Cwd: "/srv/app", Indexed: true}
}

// deliver runs cmd and feeds the screen messages it produces back into the model.
func deliver(t *testing.T, m *JumpModel, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case screenLoadedMsg:
		m.Update(msg)
	case tea.BatchMsg:
		for _, c := range msg {
			deliver(t, m, c)
		}
	}
}

func press(t *testing.T, m *JumpModel, key string) tea.Cmd {
	t.Helper()
	var msg tea.Msg
	switch key {
	case "down":
		msg = tea.KeyPressMsg{Code: tea.KeyDown}
	case "up":
		msg = tea.KeyPressMsg{Code: tea.KeyUp}
	default:
		t.Fatalf("unknown key %q", key)
	}
	_, cmd := m.Update(msg)
	return cmd
}

func screenModel(f *fakeScreens, items ...JumpItem) *JumpModel {
	m := NewJumpModel(items, nil)
	m.Width, m.Height = 60, 18
	if f != nil {
		m.ScreenLoader = f.load
	}
	return m
}

func TestJumpPreviewShowsLocalScreenAfterLoad(t *testing.T) {
	f := &fakeScreens{rows: map[string][]string{"local:%1": {"$ make build", "", "ok  built in 2s", "$ "}}}
	m := screenModel(f, shellItem("", "%1"))

	before := ansi.Strip(m.RenderString())
	deliver(t, m, m.Init())
	if f.count() != 1 {
		t.Fatalf("loader calls = %d, want 1", f.count())
	}
	after := ansi.Strip(m.RenderString())
	if before == after {
		t.Fatal("preview did not change after the load")
	}
	for _, want := range []string{"/srv/app", "$ make build", "ok  built in 2s"} {
		if !strings.Contains(after, want) {
			t.Errorf("preview lacks %q:\n%s", want, after)
		}
	}
	if strings.Index(after, "/srv/app") > strings.Index(after, "$ make build") {
		t.Errorf("the screen must follow the working directory:\n%s", after)
	}
}

func TestJumpPreviewKeepsOnlyTheLastRowsThatFit(t *testing.T) {
	rows := []string{"r1", "r2", "r3", "r4", "r5", "r6", "r7"}
	f := &fakeScreens{rows: map[string][]string{"local:%1": rows}}
	m := screenModel(f, shellItem("", "%1"))
	deliver(t, m, m.Init())
	out := ansi.Strip(m.RenderString()) // height 18: 5 preview lines, 1 for the directory
	for _, gone := range []string{"r1", "r2", "r3"} {
		if strings.Contains(out, gone) {
			t.Errorf("%s should not fit:\n%s", gone, out)
		}
	}
	for _, kept := range []string{"r4", "r5", "r6", "r7"} {
		if !strings.Contains(out, kept) {
			t.Errorf("%s missing:\n%s", kept, out)
		}
	}
	if got := len(strings.Split(out, "\n")); got != m.Height {
		t.Errorf("frame has %d lines, want %d", got, m.Height)
	}
}

func TestJumpScreenIsCachedPerItem(t *testing.T) {
	f := &fakeScreens{rows: map[string][]string{"local:%1": {"one"}, "local:%2": {"two"}}}
	m := screenModel(f, shellItem("", "%1"), shellItem("", "%2"))
	deliver(t, m, m.Init())
	deliver(t, m, press(t, m, "down"))
	if f.count() != 2 {
		t.Fatalf("loader calls = %d, want 2", f.count())
	}
	deliver(t, m, press(t, m, "up"))
	deliver(t, m, press(t, m, "down"))
	if f.count() != 2 {
		t.Errorf("cached items were loaded again: %v", f.calls)
	}
	if !strings.Contains(ansi.Strip(m.RenderString()), "two") {
		t.Errorf("cached screen not shown:\n%s", ansi.Strip(m.RenderString()))
	}
}

func TestJumpScreenNotLoadedWhenThereIsAPromptOrResponse(t *testing.T) {
	f := &fakeScreens{rows: map[string][]string{}}
	withPrompt := shellItem("", "%1")
	withPrompt.Prompt = "fix the build"
	withResponse := shellItem("", "%2")
	withResponse.LatestResponse = "done"
	withResponse.PromptSource = "response"
	m := screenModel(f, withPrompt, withResponse)
	deliver(t, m, m.Init())
	deliver(t, m, press(t, m, "down"))
	if f.count() != 0 {
		t.Errorf("loaded %v for items that have something to preview", f.calls)
	}
}

func TestJumpScreenErrorsAndEmptyScreensLeaveThePreviewAlone(t *testing.T) {
	for name, f := range map[string]*fakeScreens{
		"error": {err: errors.New("telepane too old")},
		"empty": {rows: map[string][]string{"local:%1": {"", "  ", "\x1b[0m"}}},
	} {
		t.Run(name, func(t *testing.T) {
			m := screenModel(nil, shellItem("", "%1"))
			want := m.RenderString()
			m.ScreenLoader = f.load
			deliver(t, m, m.Init())
			if f.count() != 1 {
				t.Fatalf("loader calls = %d", f.count())
			}
			if got := m.RenderString(); got != want {
				t.Errorf("preview changed:\n%s\nwas:\n%s", ansi.Strip(got), ansi.Strip(want))
			}
			// A failure is not retried when the selection comes back.
			m.lastKey = ""
			deliver(t, m, m.screenCmd())
			if f.count() != 1 {
				t.Errorf("retried: %v", f.calls)
			}
		})
	}
}

func TestJumpWithoutLoaderPreviewIsUnchanged(t *testing.T) {
	m := screenModel(nil, shellItem("", "%1"))
	if cmd := m.Init(); cmd != nil {
		t.Error("a nil loader must not produce commands")
	}
	if !strings.Contains(ansi.Strip(m.RenderString()), "/srv/app") {
		t.Error("working directory missing")
	}
}

func TestJumpScreenRowsAreTruncatedAndCleaned(t *testing.T) {
	long := "x" + strings.Repeat("abcdefghij", 20)
	f := &fakeScreens{rows: map[string][]string{"local:%1": {
		long,
		"\x1b[31mred\x1b[0m\ttab\x07 bell \x1b]0;title\x07done",
	}}}
	m := screenModel(f, shellItem("", "%1"))
	m.Width = 40
	deliver(t, m, m.Init())
	out := m.RenderString()
	for i, line := range strings.Split(out, "\n") {
		if w := displayWidth(ansi.Strip(line)); w > m.Width {
			t.Errorf("line %d is %d wide: %q", i, w, ansi.Strip(line))
		}
	}
	plain := ansi.Strip(out)
	if !strings.Contains(plain, "…") {
		t.Errorf("long row not truncated:\n%s", plain)
	}
	if !strings.Contains(plain, "red tab bell done") {
		t.Errorf("row not cleaned:\n%s", plain)
	}
	for _, r := range cleanScreenRows(f.rows["local:%1"]) {
		for _, c := range r {
			if c < 0x20 || c == 0x7f {
				t.Errorf("control character %q in %q", c, r)
			}
		}
	}
}

func TestJumpRemoteScreenWaitsForTheSelectionToRest(t *testing.T) {
	f := &fakeScreens{rows: map[string][]string{"atlas:%1": {"atlas one"}, "studio:%2": {"studio two"}, "desk:%3": {"desk three"}}}
	m := screenModel(f, shellItem("atlas", "%1"), shellItem("studio", "%2"), shellItem("desk", "%3"))
	// The popup opens on atlas, then the arrow key is held down to desk.
	if cmd := m.Init(); cmd == nil {
		t.Fatal("no command for the item selected at start")
	}
	press(t, m, "down")
	press(t, m, "down")
	if f.count() != 0 {
		t.Fatalf("the loader ran before the selection rested: %v", f.calls)
	}
	// The timers of rows that were passed over find the selection elsewhere.
	for _, key := range []string{"atlas:%1", "studio:%2"} {
		if _, cmd := m.Update(screenDueMsg{key: key}); cmd != nil {
			t.Errorf("timer of %s started a load", key)
		}
	}
	_, cmd := m.Update(screenDueMsg{key: "desk:%3"})
	if cmd == nil {
		t.Fatal("the timer of the selected item did not start a load")
	}
	// A second timer for the same item, while the load is in flight, does nothing.
	if _, again := m.Update(screenDueMsg{key: "desk:%3"}); again != nil {
		t.Error("loaded twice")
	}
	deliver(t, m, cmd)
	if f.count() != 1 || f.calls[0] != "desk:%3" {
		t.Fatalf("calls = %v", f.calls)
	}
	if !strings.Contains(ansi.Strip(m.RenderString()), "desk three") {
		t.Errorf("screen not shown:\n%s", ansi.Strip(m.RenderString()))
	}
}

func TestJumpScreenLoadForAnItemYouLeftIsStillStored(t *testing.T) {
	f := &fakeScreens{rows: map[string][]string{"local:%1": {"first pane"}, "local:%2": {"second pane"}}}
	m := screenModel(f, shellItem("", "%1"), shellItem("", "%2"))
	first := m.Init()
	second := press(t, m, "down")
	deliver(t, m, second)
	deliver(t, m, first) // arrives late, for the item that is no longer selected
	out := ansi.Strip(m.RenderString())
	if !strings.Contains(out, "second pane") || strings.Contains(out, "first pane") {
		t.Errorf("wrong preview:\n%s", out)
	}
	press(t, m, "up")
	if !strings.Contains(ansi.Strip(m.RenderString()), "first pane") {
		t.Errorf("late result was lost:\n%s", ansi.Strip(m.RenderString()))
	}
	if f.count() != 2 {
		t.Errorf("calls = %v", f.calls)
	}
}
