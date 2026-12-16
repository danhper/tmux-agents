package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/danhper/tmux-agents/internal/remote"
	"github.com/danhper/tmux-agents/internal/state"
)

// titledTelepaneDir has one machine with two sessions: one whose sidebar stored a
// title, one without.
func titledTelepaneDir(t *testing.T, title string) string {
	t.Helper()
	dir := t.TempDir()
	writeTelepaneHost(t, dir, "atlas", true,
		tpPane{id: "%12", cmd: "claude", ps: state.PaneState{
			Agent: state.AgentClaude, Status: state.StatusRunning, Cwd: "/home/u/src/api", RepoName: "api",
			SessionID: "remote-1", SessionTitle: title,
		}},
		tpPane{id: "%13", cmd: "codex", ps: state.PaneState{
			Agent: state.AgentCodex, Status: state.StatusIdle, Cwd: "/home/u/src/web", RepoName: "web",
			SessionID: "remote-2",
		}},
	)
	return dir
}

func TestRemoteRowShowsTheTitleItsMachineStored(t *testing.T) {
	m := remoteTestModel(t, titledTelepaneDir(t, "Paginate the list endpoint"))
	m.Width = 60
	loadRemote(t, m)

	var titled, untitled PaneItem
	for _, p := range m.flatFilteredPanes() {
		switch p.PaneID {
		case "%12":
			titled = p
		case "%13":
			untitled = p
		}
	}
	if titled.SessionTitle != "Paginate the list endpoint" || untitled.SessionTitle != "" {
		t.Fatalf("titles: %q and %q", titled.SessionTitle, untitled.SessionTitle)
	}
	row := ansi.Strip(strings.Join(m.renderPaneRow(titled, 60, false), "\n"))
	if !strings.Contains(row, "Paginate the list endpoint") || !strings.Contains(row, "atlas") {
		t.Fatalf("row of the titled session:\n%s", row)
	}
	// Without a stored title the row is named after the agent, as before.
	row = ansi.Strip(strings.Join(m.renderPaneRow(untitled, 60, false), "\n"))
	if !strings.Contains(row, "codex") {
		t.Fatalf("row of the untitled session:\n%s", row)
	}
}

func TestRemoteTitleIsCleanedBeforeItIsShown(t *testing.T) {
	// The file comes from another machine: nothing in it may reach the terminal as
	// a control sequence, and it cannot be arbitrarily long.
	m := remoteTestModel(t, titledTelepaneDir(t, "Fix\x1b[2J the\nlogin\tpage "+strings.Repeat("x", 500)))
	loadRemote(t, m)
	var got string
	for _, p := range m.flatFilteredPanes() {
		if p.PaneID == "%12" {
			got = p.SessionTitle
		}
	}
	if !strings.HasPrefix(got, "Fix [2J the login page xxx") || strings.ContainsAny(got, "\x1b\n\t") {
		t.Fatalf("cleaned title: %q", got)
	}
	if n := len([]rune(got)); n > maxStoredTitle {
		t.Fatalf("cleaned title has %d characters, want at most %d", n, maxStoredTitle)
	}
}

func TestJumpNamesRemoteSessionsByTheirStoredTitle(t *testing.T) {
	panes, _, err := remote.Load(titledTelepaneDir(t, "Paginate the list endpoint"))
	if err != nil {
		t.Fatal(err)
	}
	items := LoadRemoteJumpItems(panes)
	if len(items) != 2 {
		t.Fatalf("items: %+v", items)
	}
	byPane := map[string]JumpItem{}
	for _, it := range items {
		byPane[it.PaneID] = it
	}
	if got := byPane["%12"].Title; got != "Paginate the list endpoint" {
		t.Fatalf("title of the titled session: %q", got)
	}
	if got := byPane["%13"].Title; got != "codex" {
		t.Fatalf("title of the untitled session: %q", got)
	}
	// The title can be typed into the filter.
	jm := NewJumpModel(items, nil)
	jm.Width, jm.Height = 80, 18
	jm.Query = "paginate"
	jm.refilter()
	if len(jm.Filtered) != 1 || jm.Filtered[0].PaneID != "%12" {
		t.Fatalf("filtered by title: %+v", jm.Filtered)
	}
}

func TestSidebarStoresTheTitlesOfThisMachinesSessions(t *testing.T) {
	// The remote pane has the same pane id as the local one and a session the scan
	// knows too: only this machine's pane may be written.
	dir := t.TempDir()
	writeTelepaneHost(t, dir, "atlas", true, tpPane{id: "%1", cmd: "claude", ps: state.PaneState{
		Agent: state.AgentClaude, Status: state.StatusIdle, Cwd: "/home/u/src/api", RepoName: "api", SessionID: "remote-1",
	}})
	m := remoteTestModel(t, dir)
	if _, err := m.Store.UpdatePane("%1", func(p *state.PaneState) { p.SessionID = "local-1" }); err != nil {
		t.Fatal(err)
	}
	loadRemote(t, m)

	scan := sessionsResultMsg{titles: map[string]string{"local-1": "Fix  pagination\n", "remote-1": "Not ours to store"}}
	_, cmd := m.Update(scan)
	if got := m.pendingTitles(); len(got) != 1 || got[0] != (storedTitle{"%1", "local-1", "Fix pagination"}) {
		t.Fatalf("pending titles: %+v", got)
	}
	if cmd == nil {
		t.Fatal("no command to store the title")
	}
	cmd()
	ps, err := m.Store.ReadPane("%1")
	if err != nil || ps == nil || ps.SessionTitle != "Fix pagination" || ps.SessionID != "local-1" {
		t.Fatalf("stored state: %+v (%v)", ps, err)
	}

	// Once the state is read again there is nothing left to write.
	m.Update(m.cmdRefresh(false)())
	if _, cmd := m.Update(scan); cmd != nil || len(m.pendingTitles()) != 0 {
		t.Fatalf("a stored title is pending again: %+v", m.pendingTitles())
	}
}
