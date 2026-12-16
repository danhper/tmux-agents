package tmux

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// tmux rescales every pane proportionally when a window is resized (terminal
// resize, a differently sized client attaching, a background window catching
// up to the client size) and on layout commands such as select-layout, so a
// sidebar created at N columns slowly drifts, and differently in every window.
//
// To keep the sidebar at a fixed width, the width is resolved once into
// @sidebar_width_cols and re-applied by SyncWidth from the
// window-layout-changed hook. An explicit resize-pane (keyboard or mouse drag)
// updates @sidebar_width_cols from the after-resize-pane hook instead, which is
// skipped while @sidebar_syncing is set so our own resizes are not mistaken for
// the user's.

// defaultSidebarWidth is used when @sidebar_width is unset or invalid.
const defaultSidebarWidth = "15%"

// resolveWidth converts a @sidebar_width spec ("30" or "15%") into columns for
// a window windowWidth columns wide. It returns 0 when a percentage cannot be
// resolved because the window width is unknown.
func resolveWidth(spec string, windowWidth int) int {
	spec = strings.TrimSpace(spec)
	if pct, ok := strings.CutSuffix(spec, "%"); ok {
		n, err := strconv.Atoi(pct)
		if err != nil || n <= 0 || n >= 100 {
			n = 15
		}
		if windowWidth <= 0 {
			return 0
		}
		return max(1, windowWidth*n/100)
	}
	if n, err := strconv.Atoi(spec); err == nil && n > 0 {
		return n
	}
	return resolveWidth(defaultSidebarWidth, windowWidth)
}

// targetWidth returns the width, in columns, every sidebar is held at. The
// stored @sidebar_width_cols wins while it still derives from the current
// @sidebar_width; otherwise (first use, or @sidebar_width changed) the spec is
// resolved against windowWidth and stored. Returns 0 when it cannot be resolved.
func (c *Client) targetWidth(ctx context.Context, opts map[string]string, windowWidth int) int {
	spec := strings.TrimSpace(opts[OptSidebarWidth])
	if cols, err := strconv.Atoi(strings.TrimSpace(opts[OptSidebarWidthCols])); err == nil && cols > 0 &&
		strings.TrimSpace(opts[OptSidebarWidthFrom]) == spec {
		return cols
	}
	if spec == "" {
		spec = defaultSidebarWidth
	}
	cols := resolveWidth(spec, windowWidth)
	if cols <= 0 {
		return 0
	}
	_, _ = c.Runner.Run(ctx, "set-option", "-g", OptSidebarWidthCols, strconv.Itoa(cols))
	_, _ = c.Runner.Run(ctx, "set-option", "-g", OptSidebarWidthFrom, strings.TrimSpace(opts[OptSidebarWidth]))
	opts[OptSidebarWidthCols] = strconv.Itoa(cols)
	opts[OptSidebarWidthFrom] = strings.TrimSpace(opts[OptSidebarWidth])
	return cols
}

var syncWidthFormat = strings.Join([]string{
	"#{window_id}",
	"#{window_width}",
	"#{window_zoomed_flag}",
	"#{window_layout}",
	"#{" + OptSidebarSyncedLayout + "}",
	"#{pane_id}",
	"#{pane_width}",
	"#{" + OptPaneRole + "}",
}, fieldSep)

// SyncWidth resizes the sidebar panes of windowID (every window when empty,
// minus excludeWindowID) back to the target width.
func (c *Client) SyncWidth(ctx context.Context, windowID, excludeWindowID string) error {
	args := []string{"list-panes", "-a", "-F", syncWidthFormat}
	if windowID = strings.TrimSpace(windowID); windowID != "" {
		args = []string{"list-panes", "-t", windowID, "-F", syncWidthFormat}
	}
	out, err := c.Runner.Run(ctx, args...)
	if err != nil {
		return err
	}
	excludeWindowID = strings.TrimSpace(excludeWindowID)

	var opts map[string]string
	seen := make(map[string]bool)
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(line, fieldSep)
		if len(parts) < 8 || parts[7] != RoleSidebar {
			continue
		}
		win, layout, synced, paneID := parts[0], parts[3], parts[4], parts[5]
		// Grouped sessions list the same window once per session.
		if seen[paneID] || win == excludeWindowID || parts[2] == "1" {
			continue
		}
		seen[paneID] = true

		if opts == nil {
			opts = c.GlobalOptions(ctx)
		}
		windowWidth, _ := strconv.Atoi(parts[1])
		target := c.targetWidth(ctx, opts, windowWidth)
		paneWidth, _ := strconv.Atoi(parts[6])
		if target <= 0 || paneWidth == target {
			continue
		}
		// A resize fires window-layout-changed even when tmux cannot reach the
		// target (window too narrow), which would re-run this forever. Remember
		// the layout we left behind for this target and leave it alone.
		memo := strconv.Itoa(target) + ":"
		if synced == memo+layout {
			continue
		}
		_, err := c.Runner.Run(ctx,
			"set-option", "-g", OptSidebarSyncing, "1", ";",
			"resize-pane", "-t", paneID, "-x", strconv.Itoa(target), ";",
			"set-option", "-gu", OptSidebarSyncing, ";",
			"set-option", "-wF", "-t", win, OptSidebarSyncedLayout, memo+"#{window_layout}",
		)
		if err != nil {
			// Never leave the flag behind, or explicit resizes stop being recorded.
			_, _ = c.Runner.Run(ctx, "set-option", "-gu", OptSidebarSyncing)
			return fmt.Errorf("resize sidebar %s: %w", paneID, err)
		}
	}
	return nil
}
