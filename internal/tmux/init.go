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
	return nil
}
