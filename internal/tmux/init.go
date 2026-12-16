package tmux

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// EmbeddedConfig is the canonical tmux configuration bundled inside the binary.
//
//go:embed tmux-agents.conf
var EmbeddedConfig []byte

// Init sets @agent_sidebar_bin and sources the embedded tmux configuration into
// the active tmux server. If binaryPath is empty, it defaults to the current
// executable path (falling back to "tmux-agents").
func (c *Client) Init(ctx context.Context, binaryPath string) error {
	bin := strings.TrimSpace(binaryPath)
	if bin == "" {
		if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
			bin = filepath.Clean(exe)
		} else {
			bin = "tmux-agents"
		}
	}

	if _, err := c.Runner.Run(ctx, "set-option", "-g", OptSidebarBin, bin); err != nil {
		return fmt.Errorf("set %s: %w", OptSidebarBin, err)
	}

	tmp, err := os.CreateTemp("", "tmux-agents-*.conf")
	if err != nil {
		return fmt.Errorf("create temp tmux config: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := tmp.Write(EmbeddedConfig); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp tmux config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp tmux config: %w", err)
	}

	if _, err := c.Runner.Run(ctx, "source-file", tmpPath); err != nil {
		return fmt.Errorf("source embedded tmux config: %w", err)
	}
	c.bindDragEnd(ctx)
	return nil
}

// dragEndKey ends a mouse drag of a pane border: tmux sends it when the button
// is released over a border.
const dragEndKey = "MouseDragEnd1Border"

// dragEndCommand clears the drag mark set by the after-resize-pane hook and
// applies the width the sidebar was dragged to to every sidebar.
const dragEndCommand = `if -F '#{` + OptSidebarDragging + `}' { set -gu ` + OptSidebarDragging +
	` ; run-shell -b '"#{` + OptSidebarBin + `}" sync-width' }`

// bindDragEnd binds dragEndKey unless the user already bound it to something
// else (it is unbound by default). Without it, a drag still ends at the next
// click via the after-select-pane hook.
func (c *Client) bindDragEnd(ctx context.Context) {
	if existing, err := c.Runner.Run(ctx, "list-keys", "-T", "root", dragEndKey); err == nil &&
		strings.TrimSpace(existing) != "" && !strings.Contains(existing, OptSidebarDragging) {
		return
	}
	_, _ = c.Runner.Run(ctx, "bind-key", "-n", dragEndKey, dragEndCommand)
}
