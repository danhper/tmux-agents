package setup

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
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

// TelepaneInventoryBlock returns the telepane config block that publishes each pane's
// role, which is how the other machines tell this machine's sidebar panes from its shells.
func TelepaneInventoryBlock() string {
	return fmt.Sprintf("[inventory]\noptions = [%q]\n", tmux.OptPaneRole)
}

// TelepaneInstall says what InstallTelepane did to the telepane config file.
type TelepaneInstall struct {
	Path           string
	AddedMirror    bool
	AddedInventory bool
	// ManualInventory is set when the file already has an [inventory] table that does
	// not publish the pane role. InstallTelepane leaves that table alone; the user has
	// to add the option to it.
	ManualInventory bool
}

// Changed reports whether the file was modified.
func (r TelepaneInstall) Changed() bool { return r.AddedMirror || r.AddedInventory }

// InstallTelepane adds what tmux-agents needs to the telepane config file: the
// tmux-agents mirror, unless a mirror of that name is already declared, and an
// [inventory] table that publishes the pane role, unless the file has an [inventory]
// table already. It creates the file and its directory when needed, keeps a .bak of an
// existing file, and never touches other content.
func InstallTelepane(opts Options) (TelepaneInstall, error) {
	res := TelepaneInstall{Path: TelepaneConfigPath(opts)}
	existing, err := readFileOrEmpty(res.Path)
	if err != nil {
		return res, err
	}
	var doc struct {
		Mirror []struct {
			Name string `toml:"name"`
		} `toml:"mirror"`
		Inventory *struct {
			Options []string `toml:"options"`
		} `toml:"inventory"`
	}
	if err := toml.Unmarshal([]byte(existing), &doc); err != nil {
		return res, fmt.Errorf("parse %s: %w", res.Path, err)
	}
	var blocks []string
	switch {
	case doc.Inventory == nil:
		blocks = append(blocks, TelepaneInventoryBlock())
		res.AddedInventory = true
	case !slices.Contains(doc.Inventory.Options, tmux.OptPaneRole):
		res.ManualInventory = true
	}
	hasMirror := slices.ContainsFunc(doc.Mirror, func(m struct {
		Name string `toml:"name"`
	}) bool {
		return m.Name == TelepaneMirrorName
	})
	if !hasMirror {
		blocks = append(blocks, TelepaneMirrorBlock(opts))
		res.AddedMirror = true
	}
	if len(blocks) == 0 {
		return res, nil
	}
	updated := existing
	if strings.TrimSpace(updated) != "" && !strings.HasSuffix(updated, "\n") {
		updated += "\n"
	}
	for _, b := range blocks {
		if strings.TrimSpace(updated) != "" {
			updated += "\n"
		}
		updated += b
	}
	if err := replaceFileWithBackup(res.Path, existing, updated); err != nil {
		return TelepaneInstall{Path: res.Path}, err
	}
	return res, nil
}
