// Package remote reads the files telepane maintains about agent sessions running on
// the user's other machines: the per-host pane lists and the mirrored tmux-agents state.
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
	Cwd         string
	State       state.PaneState
	Activity    []state.ActivityEntry
}

// Target returns the "host:pane" identifier understood by `telepane open`.
func (p Pane) Target() string { return p.Host.Name + ":" + p.PaneID }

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
	Command     string            `json:"command"`
	Path        string            `json:"path"`
	Dead        bool              `json:"dead"`
	Options     map[string]string `json:"options"`
}

// Load reads every host file and the mirrored agent state and returns the remote agent
// panes plus the known hosts. A missing runtime directory yields no panes and no error.
func Load(dir string) ([]Pane, []Host, error) {
	entries, err := os.ReadDir(filepath.Join(dir, "hosts"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	var panes []Pane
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
		panes = append(panes, loadHostPanes(dir, stem, host, hf)...)
	}
	slices.SortStableFunc(hosts, func(a, b Host) int { return strings.Compare(a.Name, b.Name) })
	slices.SortStableFunc(panes, func(a, b Pane) int { return strings.Compare(a.Host.Name, b.Host.Name) })
	return panes, hosts, nil
}

type mirroredPane struct {
	ps          state.PaneState
	serverDir   string
	activityEnc string
}

func loadHostPanes(dir, stem string, host Host, hf hostFile) []Pane {
	root := filepath.Join(dir, "mirror", stem, mirrorName)
	servers, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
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

	var out []Pane
	for _, hp := range hf.Panes {
		m, ok := best[hp.ID]
		if !ok || hp.Dead || hp.Options[tmux.OptPaneRole] == tmux.RoleSidebar {
			continue
		}
		if m.ps.Agent != state.AgentClaude && tmux.IsShellCommand(hp.Command) {
			continue
		}
		cwd := state.ResolveWorkspaceCwd(hp.Path, m.ps.Cwd, m.ps.WorkspacePaths)
		if cwd == "" {
			cwd = hp.Path
		}
		entries, _ := state.ReadActivityFile(filepath.Join(m.serverDir, "activity", m.activityEnc+".jsonl"))
		out = append(out, Pane{
			Host:        host,
			PaneID:      hp.ID,
			SessionName: hp.Session,
			WindowName:  hp.Window,
			Cwd:         cwd,
			State:       m.ps,
			Activity:    entries,
		})
	}
	return out
}
