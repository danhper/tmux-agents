package tmux

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ToggleOptions controls sidebar creation/toggling behavior.
type ToggleOptions struct {
	CreateOnly bool
	Inherit    bool
	WindowID   string
	PanePath   string
	BinaryPath string
}

// Toggle opens or closes the sidebar pane in opts.WindowID.
func (c *Client) Toggle(ctx context.Context, opts ToggleOptions) error {
	windowID := strings.TrimSpace(opts.WindowID)
	if windowID == "" {
		var err error
		windowID, err = c.Runner.Run(ctx, "display-message", "-p", "#{window_id}")
		if err != nil {
			return fmt.Errorf("resolve current window: %w", err)
		}
		windowID = strings.TrimSpace(windowID)
	}
	if windowID == "" {
		return fmt.Errorf("empty window id")
	}

	out, err := c.Runner.Run(ctx, "list-panes", "-t", windowID, "-F", "#{pane_id}"+fieldSep+"#{@pane_role}")
	if err != nil {
		return err
	}

	var sidebarPanes []string
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, fieldSep)
		if len(parts) < 2 {
			continue
		}
		if parts[1] == RoleSidebar {
			sidebarPanes = append(sidebarPanes, parts[0])
		}
	}

	if len(sidebarPanes) > 0 {
		if opts.CreateOnly {
			return nil
		}
		for _, id := range sidebarPanes {
			_, _ = c.Runner.Run(ctx, "kill-pane", "-t", id)
		}
		return nil
	}

	if opts.Inherit && !c.previousWindowHasSidebar(ctx, windowID) {
		return nil
	}

	globalOpts := c.GlobalOptions(ctx)
	position := strings.ToLower(strings.TrimSpace(globalOpts[OptSidebarPosition]))
	if position == "" {
		position = "left"
	}
	size := sizeArgs(strings.TrimSpace(globalOpts[OptSidebarWidth]))
	windowWidth := 0
	if out, err := c.Runner.Run(ctx, "display-message", "-p", "-t", windowID, "#{window_width}"); err == nil {
		windowWidth, _ = strconv.Atoi(strings.TrimSpace(out))
	}
	if cols := c.targetWidth(ctx, globalOpts, windowWidth); cols > 0 {
		size = []string{"-l", strconv.Itoa(cols)}
	}

	bin := strings.TrimSpace(opts.BinaryPath)
	if bin == "" {
		bin = strings.TrimSpace(globalOpts[OptSidebarBin])
	}
	if bin == "" {
		if exe, err := os.Executable(); err == nil {
			bin = exe
		} else {
			bin = "tmux-agents"
		}
	}

	args := []string{"split-window", "-d", "-h", "-f"}
	if position != "right" {
		args = append(args, "-b")
	}
	args = append(args, "-t", windowID)
	args = append(args, size...)
	if opts.PanePath != "" {
		args = append(args, "-c", opts.PanePath)
	}
	args = append(args, "-P", "-F", "#{pane_id}", bin)

	newPaneID, err := c.Runner.Run(ctx, args...)
	if err != nil {
		return fmt.Errorf("split sidebar pane: %w", err)
	}
	newPaneID = strings.TrimSpace(newPaneID)
	if newPaneID != "" {
		_ = c.SetPaneOption(ctx, newPaneID, OptPaneRole, RoleSidebar)
	}
	return nil
}

func (c *Client) previousWindowHasSidebar(ctx context.Context, windowID string) bool {
	sessionID, err := c.Runner.Run(ctx, "display-message", "-p", "-t", windowID, "#{session_id}")
	if err != nil {
		return false
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false
	}
	rolesOut, err := c.Runner.Run(ctx, "list-panes", "-t", sessionID+":!", "-F", "#{@pane_role}")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(rolesOut, "\n") {
		if strings.TrimSpace(line) == RoleSidebar {
			return true
		}
	}
	return false
}

func sizeArgs(width string) []string {
	if strings.HasSuffix(width, "%") {
		pct := strings.TrimSuffix(width, "%")
		if n, err := strconv.Atoi(pct); err == nil && n > 0 && n < 100 {
			return []string{"-l", width}
		}
		return []string{"-l", "15%"}
	}
	if n, err := strconv.Atoi(width); err == nil && n > 0 {
		return []string{"-l", strconv.Itoa(n)}
	}
	return []string{"-l", "15%"}
}

// ToggleAll kills all sidebar panes globally if any exist; otherwise creates a sidebar in every window.
func (c *Client) ToggleAll(ctx context.Context, binaryPath string) error {
	panes, err := c.ListPanes(ctx)
	if err != nil {
		return err
	}
	var sidebars []string
	windowPaths := make(map[string]string)
	var windowOrder []string
	for _, p := range panes {
		if p.IsSidebar() {
			sidebars = append(sidebars, p.PaneID)
		}
		if _, seen := windowPaths[p.WindowID]; !seen {
			windowPaths[p.WindowID] = p.CurrentPath
			windowOrder = append(windowOrder, p.WindowID)
		}
	}
	if len(sidebars) > 0 {
		for _, id := range sidebars {
			_, _ = c.Runner.Run(ctx, "kill-pane", "-t", id)
		}
		return nil
	}
	for _, wid := range windowOrder {
		_ = c.Toggle(ctx, ToggleOptions{
			CreateOnly: true,
			WindowID:   wid,
			PanePath:   windowPaths[wid],
			BinaryPath: binaryPath,
		})
	}
	return nil
}

// AutoClose kills windowID when only sidebar panes remain, guarding against closing a
// shared multi-client session's last window.
func (c *Client) AutoClose(ctx context.Context, windowID string) error {
	windowID = strings.TrimSpace(windowID)
	if windowID == "" {
		return nil
	}
	out, err := c.Runner.Run(ctx, "list-panes", "-t", windowID, "-F", "#{@pane_role}")
	if err != nil || strings.TrimSpace(out) == "" {
		return nil
	}
	roles := strings.Split(out, "\n")
	for _, r := range roles {
		if strings.TrimSpace(r) != RoleSidebar {
			return nil
		}
	}

	// Only sidebar pane(s) remain. Check session window count & attached clients.
	meta, err := c.Runner.Run(ctx, "display-message", "-p", "-t", windowID, "#{session_windows}"+fieldSep+"#{session_attached}")
	if err != nil {
		return nil
	}
	parts := strings.Split(strings.TrimSpace(meta), fieldSep)
	if len(parts) < 2 {
		return nil
	}
	sessionWindows, err1 := strconv.Atoi(parts[0])
	sessionAttached, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return nil
	}
	if sessionWindows > 1 || (sessionWindows == 1 && sessionAttached <= 1) {
		_, err = c.Runner.Run(ctx, "kill-window", "-t", windowID)
		return err
	}
	return nil
}
