// Package remote reads the files telepane maintains about the user's other machines:
// the per-host pane lists and the mirrored tmux-agents state of their agent sessions.
package remote

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
)

// Host describes another machine known to telepane.
type Host struct {
	Name      string
	Connected bool
	LastSeen  time.Time
	Error     string
}

// Pane is one remote agent pane, ready for the TUI.
type Pane struct {
	Host        Host
	PaneID      string // remote pane id, e.g. "%12"
	SessionName string
	WindowName  string
	WindowIndex int
	PaneIndex   int
	Cwd         string
	State       state.PaneState
	Activity    []state.ActivityEntry
}

// Target returns the "host:pane" identifier understood by `telepane open`.
func (p Pane) Target() string { return p.Host.Name + ":" + p.PaneID }

// OtherPane is a pane on another machine that runs no agent session tmux-agents knows
// about: a shell or any other program.
type OtherPane struct {
	Host        Host
	PaneID      string // remote pane id, e.g. "%12"
	SessionName string
	WindowName  string
	WindowIndex int
	PaneIndex   int
	Command     string
	Title       string
	Cwd         string
}

// Target returns the "host:pane" identifier understood by `telepane open`.
func (p OtherPane) Target() string { return p.Host.Name + ":" + p.PaneID }

// mirrorName is the telepane [[mirror]] name under which tmux-agents state is synced.
const mirrorName = "tmux-agents"

// Dir returns the telepane runtime directory, by telepane's own rule:
// $TELEPANE_RUNTIME_DIR, else $XDG_RUNTIME_DIR/telepane, else the user cache
// directory (~/Library/Caches/telepane on macOS), else a per-user temp directory.
func Dir(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if d := strings.TrimSpace(getenv("TELEPANE_RUNTIME_DIR")); d != "" {
		return filepath.Clean(d)
	}
	if x := strings.TrimSpace(getenv("XDG_RUNTIME_DIR")); x != "" {
		return filepath.Join(x, "telepane")
	}
	if c := userCacheDir(getenv); c != "" {
		return filepath.Join(c, "telepane")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("telepane-%d", os.Getuid()))
}

// userCacheDir follows os.UserCacheDir on macOS and Linux, reading the
// environment through getenv so tests can control it.
func userCacheDir(getenv func(string) string) string {
	home := strings.TrimSpace(getenv("HOME"))
	if runtime.GOOS == "darwin" {
		if home == "" {
			return ""
		}
		return filepath.Join(home, "Library", "Caches")
	}
	if c := strings.TrimSpace(getenv("XDG_CACHE_HOME")); c != "" && filepath.IsAbs(c) {
		return c
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".cache")
}

// ConfigPath returns telepane's config file path: $TELEPANE_CONFIG, else
// $XDG_CONFIG_HOME/telepane/config.toml, else ~/.config/telepane/config.toml.
// Returns "" when none of those can be resolved.
func ConfigPath(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if p := strings.TrimSpace(getenv("TELEPANE_CONFIG")); p != "" {
		return filepath.Clean(p)
	}
	if x := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); x != "" {
		return filepath.Join(x, "telepane", "config.toml")
	}
	if home := strings.TrimSpace(getenv("HOME")); home != "" {
		return filepath.Join(home, ".config", "telepane", "config.toml")
	}
	return ""
}

// Available reports whether telepane appears to be set up on this machine: either its
// runtime directory or its config file exists. Costs at most two stat calls.
func Available(getenv func(string) string) bool {
	if info, err := os.Stat(Dir(getenv)); err == nil && info.IsDir() {
		return true
	}
	if cfg := ConfigPath(getenv); cfg != "" {
		if info, err := os.Stat(cfg); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

type hostFile struct {
	Host      string     `json:"host"`
	Connected bool       `json:"connected"`
	LastSeen  int64      `json:"last_seen"`
	Error     string     `json:"error"`
	Panes     []hostPane `json:"panes"`
}

type hostPane struct {
	ID          string            `json:"id"`
	Session     string            `json:"session"`
	Window      string            `json:"window"`
	WindowIndex int               `json:"window_index"`
	Index       int               `json:"index"`
	Command     string            `json:"command"`
	Title       string            `json:"title"`
	Path        string            `json:"path"`
	Dead        bool              `json:"dead"`
	Options     map[string]string `json:"options"`
}

// Load reads every host file and the mirrored agent state and returns the remote agent
// panes plus the known hosts. A missing runtime directory yields no panes and no error.
func Load(dir string) ([]Pane, []Host, error) {
	panes, _, hosts, err := LoadAll(dir)
	return panes, hosts, err
}

// LoadAll is Load plus the panes of connected hosts that run no agent session. Sidebar
// panes and panes that are themselves telepane viewers are in neither list.
func LoadAll(dir string) ([]Pane, []OtherPane, []Host, error) {
	entries, err := os.ReadDir(filepath.Join(dir, "hosts"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil, nil
		}
		return nil, nil, nil, err
	}
	var panes []Pane
	var others []OtherPane
	var hosts []Host
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "hosts", name))
		if err != nil {
			continue
		}
		var hf hostFile
		if json.Unmarshal(data, &hf) != nil {
			continue
		}
		stem := strings.TrimSuffix(name, ".json")
		host := Host{Name: hf.Host, Connected: hf.Connected, Error: hf.Error}
		if host.Name == "" {
			host.Name = stem
		}
		if hf.LastSeen > 0 {
			host.LastSeen = time.Unix(hf.LastSeen, 0)
		}
		hosts = append(hosts, host)
		agents, rest := loadHostPanes(dir, stem, host, hf)
		panes = append(panes, agents...)
		others = append(others, rest...)
	}
	slices.SortStableFunc(hosts, func(a, b Host) int { return strings.Compare(a.Name, b.Name) })
	slices.SortStableFunc(panes, func(a, b Pane) int { return strings.Compare(a.Host.Name, b.Host.Name) })
	slices.SortStableFunc(others, func(a, b OtherPane) int { return strings.Compare(a.Host.Name, b.Host.Name) })
	return panes, others, hosts, nil
}

// isSidebar reports whether a remote pane is a tmux-agents sidebar. The role option is
// only known when the remote telepane publishes it (`tmux-agents setup telepane`), so the
// command is checked as well.
func (hp hostPane) isSidebar() bool {
	return hp.Options[tmux.OptPaneRole] == tmux.RoleSidebar || filepath.Base(hp.Command) == "tmux-agents"
}

// isViewer reports whether a remote pane is a telepane viewer: a window on the other
// machine that shows a pane living elsewhere, which is listed where it lives.
func (hp hostPane) isViewer() bool {
	return hp.Options[tmux.OptTelepaneTarget] != "" || filepath.Base(hp.Command) == "telepane"
}

type mirroredPane struct {
	ps          state.PaneState
	serverDir   string
	activityEnc string
}

// loadHostPanes splits the live panes of one host into agent panes, which have mirrored
// agent state, and the rest. The rest is only reported for a connected host: the panes
// of a host that cannot be reached are stale and cannot be opened.
func loadHostPanes(dir, stem string, host Host, hf hostFile) ([]Pane, []OtherPane) {
	root := filepath.Join(dir, "mirror", stem, mirrorName)
	servers, _ := os.ReadDir(root)
	// Several server-key directories can exist (some stale): keep the newest state per pane.
	best := map[string]mirroredPane{}
	for _, srv := range servers {
		if !srv.IsDir() {
			continue
		}
		serverDir := filepath.Join(root, srv.Name())
		files, err := os.ReadDir(filepath.Join(serverDir, "panes"))
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(serverDir, "panes", f.Name()))
			if err != nil {
				continue
			}
			var ps state.PaneState
			if json.Unmarshal(data, &ps) != nil || ps.PaneID == "" {
				continue
			}
			if cur, ok := best[ps.PaneID]; ok && cur.ps.UpdatedAt >= ps.UpdatedAt {
				continue
			}
			best[ps.PaneID] = mirroredPane{ps: ps, serverDir: serverDir, activityEnc: state.EncodePaneID(ps.PaneID)}
		}
	}

	var agents []Pane
	var others []OtherPane
	for _, hp := range hf.Panes {
		if hp.Dead || hp.isSidebar() {
			continue
		}
		m, ok := best[hp.ID]
		// State left behind by an agent that has exited does not make its shell an agent pane.
		if ok && (m.ps.Agent == state.AgentClaude || !tmux.IsShellCommand(hp.Command)) {
			cwd := state.ResolveWorkspaceCwd(hp.Path, m.ps.Cwd, m.ps.WorkspacePaths)
			if cwd == "" {
				cwd = hp.Path
			}
			entries, _ := state.ReadActivityFile(filepath.Join(m.serverDir, "activity", m.activityEnc+".jsonl"))
			agents = append(agents, Pane{
				Host:        host,
				PaneID:      hp.ID,
				SessionName: hp.Session,
				WindowName:  hp.Window,
				WindowIndex: hp.WindowIndex,
				PaneIndex:   hp.Index,
				Cwd:         cwd,
				State:       m.ps,
				Activity:    entries,
			})
			continue
		}
		if !host.Connected || hp.isViewer() {
			continue
		}
		others = append(others, OtherPane{
			Host:        host,
			PaneID:      hp.ID,
			SessionName: hp.Session,
			WindowName:  hp.Window,
			WindowIndex: hp.WindowIndex,
			PaneIndex:   hp.Index,
			Command:     hp.Command,
			Title:       hp.Title,
			Cwd:         hp.Path,
		})
	}
	return agents, others
}
