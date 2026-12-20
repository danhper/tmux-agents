package tui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/danhper/tmux-agents/internal/goldentest"
	"github.com/danhper/tmux-agents/internal/remote"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
)

func writeTestJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

type tpPane struct {
	id, cmd string
	ps      state.PaneState
	entries []state.ActivityEntry
}

// writeTelepaneHost lays out a telepane runtime directory entry for one host.
func writeTelepaneHost(t *testing.T, dir, host string, connected bool, panes ...tpPane) {
	t.Helper()
	var listed []map[string]any
	for _, p := range panes {
		listed = append(listed, map[string]any{"id": p.id, "session": "main", "window": "agent", "command": p.cmd, "path": p.ps.Cwd})
		p.ps.PaneID = p.id
		p.ps.UpdatedAt = 100
		base := filepath.Join(dir, "mirror", host, "tmux-agents", "k1")
		writeTestJSON(t, filepath.Join(base, "panes", state.EncodePaneID(p.id)+".json"), p.ps)
		if len(p.entries) > 0 {
			var b strings.Builder
			for _, e := range p.entries {
				line, _ := json.Marshal(e)
				b.Write(line)
				b.WriteByte('\n')
			}
			path := filepath.Join(base, "activity", state.EncodePaneID(p.id)+".jsonl")
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeTestJSON(t, filepath.Join(dir, "hosts", host+".json"), map[string]any{
		"host": host, "connected": connected, "last_seen": 1700000000, "panes": listed,
	})
}

func standardTelepaneDir(t *testing.T) string {
	dir := t.TempDir()
	writeTelepaneHost(t, dir, "atlas", true,
		tpPane{id: "%12", cmd: "claude", ps: state.PaneState{
			Agent: state.AgentClaude, Status: state.StatusRunning, Cwd: "/home/u/src/api",
			RepoKey: "/home/u/src/api", RepoName: "api", Branch: "feat/remote",
			StartedAt: 1700000060, Prompt: "Add pagination to the list endpoint", PromptSource: "user",
		}, entries: []state.ActivityEntry{{Timestamp: 1700000100, Tool: "Read", Label: "list.go"}}},
		tpPane{id: "%13", cmd: "codex", ps: state.PaneState{
			Agent: state.AgentCodex, Status: state.StatusWaiting, Attention: true, WaitReason: "permission_prompt",
			Cwd: "/home/u/src/web", RepoName: "web", Branch: "main",
		}},
	)
	writeTelepaneHost(t, dir, "oldbox", false,
		tpPane{id: "%3", cmd: "claude", ps: state.PaneState{
			Agent: state.AgentClaude, Status: state.StatusIdle, Cwd: "/srv/docs", Prompt: "Done.", PromptSource: "response",
		}},
	)
	return dir
}

// remoteTestModel builds a model whose refresh sees one local agent pane (%1 in repo "api")
// plus the remote panes found in dir.
func remoteTestModel(t *testing.T, dir string, extraListRows ...string) *Model {
	t.Helper()
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WritePane(&state.PaneState{
		PaneID: "%1", Agent: state.AgentClaude, Status: state.StatusIdle, Cwd: "/work/api",
		Prompt: "Fixed it.", PromptSource: "response",
	}); err != nil {
		t.Fatal(err)
	}
	rows := append([]string{
		strings.Join([]string{"main", "@1", "agent", "1", "%1", "1", "1001", "claude", "/work/api", "", "0", "", "", "1", ""}, "\x1f"),
		strings.Join([]string{"main", "@1", "agent", "1", "%10", "0", "1002", "tmux-agents", "/work/api", "", "0", "sidebar", "1002", "1", ""}, "\x1f"),
	}, extraListRows...)
	m := NewModel(store, &tmux.Client{Runner: fakeTmuxRunner{listPanesOut: strings.Join(rows, "\n")}}, "%10", "test")
	t.Cleanup(m.Close)
	m.Now = fixedNow
	m.Location = time.UTC
	m.RemoteDir = dir
	m.BottomHeight = 8
	m.Width, m.Height = 40, 26
	return m
}

func loadRemote(t *testing.T, m *Model) {
	t.Helper()
	msg := m.cmdLoadRemote()()
	loaded, ok := msg.(remoteLoadedMsg)
	if !ok {
		t.Fatalf("expected remoteLoadedMsg, got %T", msg)
	}
	m.Update(loaded)
	res := m.cmdRefresh(false)()
	m.Update(res)
}

func TestGoldenRemoteRows(t *testing.T) {
	m := remoteTestModel(t, standardTelepaneDir(t))
	loadRemote(t, m)
	m.SelectedIdx = 0
	out := m.RenderString()
	goldentest.AssertText(t, "sidebar_remote_rows", ansi.Strip(out))

	// Offline rows are dimmed; online remote rows are not.
	offline, online := m.renderPaneRow(m.paneByHost("oldbox"), 40, false), m.renderPaneRow(m.paneByHost("atlas"), 40, false)
	if !strings.Contains(strings.Join(offline, "\n"), "\x1b[2m") {
		t.Fatalf("offline row not dimmed: %q", offline)
	}
	if strings.Contains(strings.Join(online, "\n"), "\x1b[2m") {
		t.Fatalf("online row dimmed: %q", online)
	}
}

func (m *Model) paneByHost(host string) PaneItem {
	for _, p := range m.flatFilteredPanes() {
		if p.Host == host {
			return p
		}
	}
	return PaneItem{}
}

func TestRemoteGroupingJoinsByRepoNameAndLocalFirst(t *testing.T) {
	m := remoteTestModel(t, standardTelepaneDir(t))
	loadRemote(t, m)
	var api *RepoGroup
	names := []string{}
	for i := range m.Groups {
		names = append(names, m.Groups[i].Name)
		if m.Groups[i].Name == "api" {
			api = &m.Groups[i]
		}
	}
	if strings.Join(names, ",") != "api,docs,web" {
		t.Fatalf("groups: %v", names)
	}
	if len(api.Panes) != 2 || api.Panes[0].IsRemote() || !api.Panes[1].IsRemote() || api.Panes[1].Host != "atlas" || api.Panes[1].Branch != "feat/remote" {
		t.Fatalf("api group: %+v", api.Panes)
	}
	// Fallback repo name is the base name of the cwd when the hook recorded none.
	if m.paneByHost("oldbox").RepoName != "docs" {
		t.Fatalf("fallback repo name: %+v", m.paneByHost("oldbox"))
	}
}

func TestRemoteCountsAndRepoFilter(t *testing.T) {
	m := remoteTestModel(t, standardTelepaneDir(t))
	loadRemote(t, m)
	c := m.statusCounts()
	// local: 1 idle; remote: running, waiting, idle
	if c.all != 4 || c.running != 1 || c.waiting != 1 || c.idle != 2 {
		t.Fatalf("counts: %+v", c)
	}
	m.RepoFilter = "web"
	if c := m.statusCounts(); c.all != 1 || c.waiting != 1 {
		t.Fatalf("filtered counts: %+v", c)
	}
	if opts := m.repoPopupOptions(); strings.Join(opts, ",") != "All,api,docs,web" {
		t.Fatalf("repo options: %v", opts)
	}
}

func TestRemotePaneIDsDoNotCollideWithLocal(t *testing.T) {
	dir := t.TempDir()
	writeTelepaneHost(t, dir, "atlas", true, tpPane{id: "%1", cmd: "claude", ps: state.PaneState{
		Agent: state.AgentClaude, Status: state.StatusIdle, Cwd: "/home/u/api", RepoName: "api"}})
	m := remoteTestModel(t, dir)
	loadRemote(t, m)
	// Select the remote %1 and make sure a refresh keeps it selected (not the local %1).
	for i, p := range m.flatFilteredPanes() {
		if p.IsRemote() {
			m.SelectedIdx = i
		}
	}
	// Sidebar pane %10 is the active one, so the selection must be kept.
	sep := "\x1f"
	m.Tmux = &tmux.Client{Runner: fakeTmuxRunner{listPanesOut: strings.Join([]string{
		strings.Join([]string{"main", "@1", "agent", "1", "%1", "0", "1001", "claude", "/work/api", "", "0", "", "", "1", ""}, sep),
		strings.Join([]string{"main", "@1", "agent", "1", "%10", "1", "1002", "tmux-agents", "/work/api", "", "0", "sidebar", "1002", "1", ""}, sep),
	}, "\n")}}
	m.Update(m.cmdRefresh(false)())
	if p, ok := m.selectedPane(); !ok || !p.IsRemote() {
		t.Fatalf("selection jumped to %+v", p)
	}
}

type openCall struct{ bin, target string }

func openRecorder(calls *[]openCall, winID string, err error) OpenRemoteFunc {
	return func(_ context.Context, bin, target string) (string, error) {
		*calls = append(*calls, openCall{bin, target})
		return winID, err
	}
}

// run executes a command returned by Update and feeds its message back.
func runCmd(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if msg := cmd(); msg != nil {
		if _, isBatch := msg.(tea.BatchMsg); !isBatch {
			m.Update(msg)
		}
	}
}

func selectRemote(m *Model, host string) {
	for i, p := range m.flatFilteredPanes() {
		if p.Host == host {
			m.SelectedIdx = i
			return
		}
	}
}

func TestEnterOnRemoteRowRunsTelepaneAndFocusesPane(t *testing.T) {
	sep := "\x1f"
	m := remoteTestModel(t, standardTelepaneDir(t))
	loadRemote(t, m)
	m.SelfPaneID = "%20"
	runner := &recordingTmuxRunner{responses: map[string]string{
		"show-option -gv @sidebar_telepane_bin": "/opt/bin/telepane",
		"list-clients":                          strings.Join([]string{"/dev/pts/0", "1001", "$0", "main", "100", "attached,focused,UTF-8"}, sep),
		"display-message -p -t %20":             "$0" + sep + "main",
		"list-panes -a": strings.Join([]string{
			strings.Join([]string{"main", "@7", "atlas", "1", "%20", "1", "3002", "tmux-agents", "/home/d", "", "0", "sidebar", "3002", "1", "atlas:%12", "0", "0"}, sep),
			strings.Join([]string{"main", "@7", "atlas", "1", "%19", "0", "3001", "telepane", "/home/d", "", "0", "", "", "1", "atlas:%12", "0", "1"}, sep),
			strings.Join([]string{"main", "@8", "oldbox", "0", "%22", "1", "3004", "tmux-agents", "/home/d", "", "0", "sidebar", "3004", "1", "oldbox:%3", "1", "0"}, sep),
			strings.Join([]string{"main", "@8", "oldbox", "0", "%21", "0", "3003", "telepane", "/home/d", "", "0", "", "", "1", "oldbox:%3", "1", "1"}, sep),
		}, "\n"),
	}}
	m.Tmux = &tmux.Client{Runner: runner, Getenv: func(string) string { return "" }}
	var calls []openCall
	m.OpenRemote = openRecorder(&calls, "@7", nil)

	selectRemote(m, "atlas")
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runCmd(m, cmd)
	if len(calls) != 1 || calls[0].bin != "/opt/bin/telepane" || calls[0].target != "atlas:%12" {
		t.Fatalf("calls: %+v", calls)
	}
	wantTail := [][]string{
		{"select-window", "-t", "$0:@7"},
		{"select-pane", "-t", "%19"},
	}
	if len(runner.calls) < 2 || !slices.Equal(runner.calls[len(runner.calls)-2], wantTail[0]) || !slices.Equal(runner.calls[len(runner.calls)-1], wantTail[1]) {
		t.Fatalf("expected select-window @7 and select-pane %%19, got calls: %v", runner.calls)
	}
	if m.lastActivePaneID != "%19" {
		t.Fatalf("lastActivePaneID = %q, want %%19", m.lastActivePaneID)
	}

	// Default binary when the option is unset; a mouse click also focuses the telepane pane.
	delete(runner.responses, "show-option -gv @sidebar_telepane_bin")
	runner.calls = nil
	calls = nil
	m.OpenRemote = openRecorder(&calls, "@8", nil)
	_ = m.RenderString()
	var y int
	for _, h := range m.paneHits {
		if m.flatFilteredPanes()[h.paneIndex].Host == "oldbox" {
			y = h.yStart
		}
	}
	_, cmd = m.Update(tea.MouseClickMsg(tea.Mouse{Button: tea.MouseLeft, X: 3, Y: y}))
	runCmd(m, cmd)
	if len(calls) != 1 || calls[0].bin != "telepane" || calls[0].target != "oldbox:%3" {
		t.Fatalf("click calls: %+v", calls)
	}
	wantClickTail := [][]string{
		{"select-window", "-t", "$0:@8"},
		{"select-pane", "-t", "%21"},
	}
	if len(runner.calls) < 2 || !slices.Equal(runner.calls[len(runner.calls)-2], wantClickTail[0]) || !slices.Equal(runner.calls[len(runner.calls)-1], wantClickTail[1]) {
		t.Fatalf("expected click select-window @8 and select-pane %%21, got calls: %v", runner.calls)
	}
}

func TestRemoteOpenFailureShowsNoticeAndClearsIt(t *testing.T) {
	m := remoteTestModel(t, standardTelepaneDir(t))
	loadRemote(t, m)
	selectRemote(m, "atlas")
	var calls []openCall
	m.OpenRemote = openRecorder(&calls, "", errors.New("telepane: host unreachable"))
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	msg := cmd()
	_, tick := m.Update(msg)
	if !strings.Contains(ansi.Strip(m.RenderString()), "host unreachable") {
		t.Fatalf("notice not shown:\n%s", ansi.Strip(m.RenderString()))
	}
	if !m.sidebarFocused {
		t.Fatal("expected sidebarFocused restored on remote open failure")
	}
	if tick == nil {
		t.Fatal("expected a timer to clear the notice")
	}
	m.Update(clearNoticeMsg{seq: m.noticeSeq})
	if m.notice != "" || strings.Contains(ansi.Strip(m.RenderString()), "host unreachable") {
		t.Fatal("notice not cleared")
	}

	// A missing binary points at the tmux option.
	m.OpenRemote = openRecorder(&calls, "", remote.ErrBinaryNotFound)
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(cmd())
	if !strings.Contains(m.notice, "not found") || !strings.Contains(m.notice, "@sidebar_telepane_bin") {
		t.Fatalf("notice: %q", m.notice)
	}
}

func TestActiveRemoteRowFromTelepaneTarget(t *testing.T) {
	sep := "\x1f"
	// The sidebar (%20) lives in window @7, which telepane opened for atlas:%12.
	rows := []string{
		strings.Join([]string{"main", "@7", "atlas", "1", "%19", "1", "3001", "telepane", "/home/d", "", "0", "", "", "1", "atlas:%12"}, sep),
		strings.Join([]string{"main", "@7", "atlas", "1", "%20", "0", "3002", "tmux-agents", "/home/d", "", "0", "sidebar", "3002", "1", "atlas:%12"}, sep),
	}
	m := remoteTestModel(t, standardTelepaneDir(t), rows...)
	m.SelfPaneID = "%20"
	loadRemote(t, m)

	p, ok := m.selectedPane()
	if !ok || p.Host != "atlas" || p.PaneID != "%12" || !p.Active {
		t.Fatalf("expected active remote atlas:%%12 selected, got %+v ok=%v", p, ok)
	}
	for _, other := range m.flatFilteredPanes() {
		if other.Key() != "atlas:%12" && other.Active {
			t.Fatalf("unexpected active row %+v", other)
		}
	}
	if !strings.Contains(m.RenderString(), "┃") {
		t.Fatal("expected active marker")
	}
}

func TestListPanesParsesTelepaneTarget(t *testing.T) {
	sep := "\x1f"
	out := strings.Join([]string{"s", "@1", "w", "1", "%1", "1", "11", "zsh", "/p", "", "0", "", "", "1", "atlas:%12"}, sep) + "\n" +
		strings.Join([]string{"s", "@2", "w", "0", "%2", "1", "12", "zsh", "/p", "", "0", "", "", "1"}, sep) // older 14-field row
	panes, err := (&tmux.Client{Runner: fakeTmuxRunner{listPanesOut: out}}).ListPanes(context.Background())
	if err != nil || len(panes) != 2 || panes[0].TelepaneTarget != "atlas:%12" || panes[1].TelepaneTarget != "" {
		t.Fatalf("panes=%+v err=%v", panes, err)
	}
}

func TestRemoteBottomPanel(t *testing.T) {
	m := remoteTestModel(t, standardTelepaneDir(t))
	loadRemote(t, m)
	selectRemote(m, "atlas")
	if m.ActiveTab() != TabActivity {
		t.Fatalf("remote row default tab = %v", m.ActiveTab())
	}
	if out := ansi.Strip(m.RenderString()); !strings.Contains(out, "Read list.go") {
		t.Fatalf("remote activity missing:\n%s", out)
	}
	m.setActiveTab(TabGit)
	if cmd := m.cmdPollGit(); cmd != nil {
		t.Fatal("remote rows must not poll local git")
	}
	if out := ansi.Strip(m.RenderString()); !strings.Contains(out, "remote session on atlas") {
		t.Fatalf("git note missing:\n%s", out)
	}
}

func TestRemoteLabelTruncatesInNarrowSidebar(t *testing.T) {
	p := PaneItem{Host: "a-very-long-hostname", HostOffline: true, PaneID: "%1", Branch: "main",
		SessionTitle: "t", State: state.PaneState{Agent: state.AgentClaude, Status: state.StatusIdle}}
	m := makeTestModel(20, 10, nil)
	for _, w := range []int{40, 24, 16, 8} {
		for _, line := range m.renderPaneRow(p, w, false) {
			if got := displayWidth(ansi.Strip(line)); got > w {
				t.Fatalf("width %d: line %q is %d wide", w, ansi.Strip(line), got)
			}
		}
	}
	wide := ansi.Strip(m.renderPaneRow(p, 60, false)[1])
	if !strings.Contains(wide, "claude · a-very-long-hostname (offline)") {
		t.Fatalf("wide label: %q", wide)
	}
}

func TestNoRemoteDirIsInert(t *testing.T) {
	m := remoteTestModel(t, filepath.Join(t.TempDir(), "missing"))
	if cmd := m.ensureRemote(); cmd != nil || m.remoteWatcher != nil {
		t.Fatal("expected no watcher without a telepane directory")
	}
	m.RemoteDir = ""
	if m.ensureRemote() != nil || m.cmdLoadRemote() != nil {
		t.Fatal("expected no work without a remote dir")
	}
	m.Update(m.cmdRefresh(false)())
	if len(m.Groups) != 1 || m.statusCounts().all != 1 {
		t.Fatalf("groups: %+v", m.Groups)
	}
}

func TestEnsureRemoteStartsWatcherAndReloads(t *testing.T) {
	dir := standardTelepaneDir(t)
	m := remoteTestModel(t, dir)
	if cmd := m.ensureRemote(); cmd == nil || m.remoteWatcher == nil {
		t.Fatal("expected watcher for an existing directory")
	}
	if cmd := m.ensureRemote(); cmd != nil {
		t.Fatal("watcher must start only once")
	}
	// A change under the directory surfaces on the watcher channel.
	writeTelepaneHost(t, dir, "atlas", false)
	<-m.remoteWatcher.Events()
	_, cmd := m.Update(remoteChangedMsg{})
	if cmd == nil {
		t.Fatal("expected reload command")
	}
}

func TestJumpListsRemoteSessions(t *testing.T) {
	dir := standardTelepaneDir(t)
	panes, _, err := remote.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	items := LoadRemoteJumpItems(panes)
	if len(items) != 3 {
		t.Fatalf("items: %+v", items)
	}
	local := JumpItem{PaneID: "%1", SessionName: "main", RepoName: "api", IsAgent: true, Agent: state.AgentClaude, Status: state.StatusIdle, Title: "local"}
	all := append([]JumpItem{local}, items...)
	SortJumpItems(all)

	jm := NewJumpModel(all, nil)
	jm.Width, jm.Height = 80, 18
	out := ansi.Strip(jm.RenderString())
	if !strings.Contains(out, "atlas") || !strings.Contains(out, "oldbox (offline)") {
		t.Fatalf("host labels missing:\n%s", out)
	}
	// Host names are searchable, and Enter yields a remote target.
	jm.Query = "oldbox"
	jm.refilter()
	if len(jm.Filtered) != 1 {
		t.Fatalf("filtered: %+v", jm.Filtered)
	}
	jm.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if jm.Chosen == nil || jm.Chosen.Target() != "oldbox:%3" {
		t.Fatalf("chosen: %+v", jm.Chosen)
	}
	if local.Target() != "" {
		t.Fatal("local items have no telepane target")
	}
}

func TestNewModelRespectsSidebarRemoteOff(t *testing.T) {
	t.Setenv("TMUX_AGENTS_NO_UPDATE_CHECK", "1")
	tc := &tmux.Client{Runner: &recordingTmuxRunner{
		responses: map[string]string{
			"show-options -g": "@sidebar_remote off\n",
		},
	}}
	m := NewModel(nil, tc, "%1", "dev")
	defer m.Close()
	if m.RemoteDir != "" {
		t.Fatalf("expected empty RemoteDir when @sidebar_remote is off, got %q", m.RemoteDir)
	}
}
