package setup

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/danhper/tmux-agents/internal/state"
)

// TelepaneMirrorName is the name of the telepane [[mirror]] that carries tmux-agents state.
const TelepaneMirrorName = "tmux-agents"

// TelepaneMirrorBlock returns the telepane config block that makes this machine share its
// tmux-agents state (pane state and activity logs) with its peers.
func TelepaneMirrorBlock(opts Options) string {
	_, getenv, _ := opts.resolve()
	root := filepath.Dir(state.DefaultDir(getenv))
	return fmt.Sprintf("[[mirror]]\nname = %q\npath = %q\ninclude = [\"*/panes/*.json\", \"*/activity/*.jsonl\"]\n", TelepaneMirrorName, root)
}

// TelepaneConfigPath resolves the telepane config file: $TELEPANE_CONFIG, else
// $XDG_CONFIG_HOME/telepane/config.toml, else ~/.config/telepane/config.toml.
func TelepaneConfigPath(opts Options) string {
	home, getenv, _ := opts.resolve()
	if p := strings.TrimSpace(getenv("TELEPANE_CONFIG")); p != "" {
		return p
	}
	if x := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); x != "" {
		return filepath.Join(x, "telepane", "config.toml")
	}
	return filepath.Join(home, ".config", "telepane", "config.toml")
}

// InstallTelepane adds the tmux-agents mirror to the telepane config file unless a mirror
// of that name is already declared. It creates the file and its directory when needed,
// keeps a .bak of an existing file, and never touches other content. It returns the config
// path and whether the file was modified.
func InstallTelepane(opts Options) (path string, changed bool, err error) {
	path = TelepaneConfigPath(opts)
	existing, err := readFileOrEmpty(path)
	if err != nil {
		return path, false, err
	}
	var doc struct {
		Mirror []struct {
			Name string `toml:"name"`
		} `toml:"mirror"`
	}
	if err := toml.Unmarshal([]byte(existing), &doc); err != nil {
		return path, false, fmt.Errorf("parse %s: %w", path, err)
	}
	for _, m := range doc.Mirror {
		if m.Name == TelepaneMirrorName {
			return path, false, nil
		}
	}
	updated := existing
	if strings.TrimSpace(updated) != "" {
		if !strings.HasSuffix(updated, "\n") {
			updated += "\n"
		}
		updated += "\n"
	}
	updated += TelepaneMirrorBlock(opts)
	if err := replaceFileWithBackup(path, existing, updated); err != nil {
		return path, false, err
	}
	return path, true, nil
}
