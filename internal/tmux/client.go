package tmux

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/termfocus"
)

const fieldSep = "\x1f"

// Runner executes tmux commands. Abstracted for deterministic unit tests.
type Runner interface {
	Run(ctx context.Context, args ...string) (string, error)
}

// ExecRunner invokes the real tmux binary.
type ExecRunner struct {
	Binary string
}

// Run executes `tmux args...` and returns stdout trimmed of a trailing newline.
func (r ExecRunner) Run(ctx context.Context, args ...string) (string, error) {
	bin := r.Binary
	if bin == "" {
		bin = "tmux"
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return "", fmt.Errorf("tmux %s: %w (%s)", strings.Join(args, " "), err, msg)
		}
		return "", fmt.Errorf("tmux %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSuffix(stdout.String(), "\n"), nil
}

// Client wraps tmux operations over a Runner.
type Client struct {
	Runner  Runner
	Focuser TerminalFocuser
	Getenv  func(string) string
}

// NewClient constructs a Client backed by the system tmux binary.
func NewClient() *Client {
	return &Client{
		Runner:  ExecRunner{},
		Focuser: &termfocus.Focuser{},
		Getenv:  os.Getenv,
	}
}

func (c *Client) getenv(name string) string {
	if c != nil && c.Getenv != nil {
		return c.Getenv(name)
	}
	return os.Getenv(name)
}

var listPanesFormat = strings.Join([]string{
	"#{session_name}",
	"#{window_id}",
	"#{window_name}",
	"#{window_active}",
	"#{pane_id}",
	"#{pane_active}",
	"#{pane_pid}",
	"#{pane_current_command}",
	"#{pane_current_path}",
	"#{pane_title}",
	"#{pane_dead}",
	"#{@pane_role}",
	"#{@sidebar_pid}",
	"#{session_attached}",
	"#{" + OptTelepaneTarget + "}",
	"#{window_index}",
	"#{pane_index}",
}, fieldSep)

// ListPanes queries all panes across all sessions in a single tmux call,
// deduplicating grouped sessions by pane_pid.
func (c *Client) ListPanes(ctx context.Context) ([]LivePane, error) {
	out, err := c.Runner.Run(ctx, "list-panes", "-a", "-F", listPanesFormat)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(out) == "" {
		return nil, nil
	}

	var raw []LivePane
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, fieldSep)
		if len(parts) < 13 {
			continue
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(parts[6]))
		sidebarPID, _ := strconv.Atoi(strings.TrimSpace(parts[12]))
		attached := false
		if len(parts) >= 14 {
			if n, err := strconv.Atoi(strings.TrimSpace(parts[13])); err == nil && n > 0 {
				attached = true
			}
		}
		telepaneTarget := ""
		if len(parts) >= 15 {
			telepaneTarget = strings.TrimSpace(parts[14])
		}
		windowIndex, paneIndex := -1, -1
		if len(parts) >= 17 {
			if n, err := strconv.Atoi(strings.TrimSpace(parts[15])); err == nil {
				windowIndex = n
			}
			if n, err := strconv.Atoi(strings.TrimSpace(parts[16])); err == nil {
				paneIndex = n
			}
		}
		raw = append(raw, LivePane{
			SessionName:     parts[0],
			SessionAttached: attached,
			WindowID:        parts[1],
			WindowName:      parts[2],
			WindowActive:    parts[3] == "1",
			PaneID:          parts[4],
			PaneActive:      parts[5] == "1",
			PanePID:         pid,
			CurrentCommand:  parts[7],
			CurrentPath:     parts[8],
			Title:           parts[9],
			Dead:            parts[10] == "1",
			Role:            parts[11],
			SidebarPID:      sidebarPID,
			TelepaneTarget:  telepaneTarget,
			WindowIndex:     windowIndex,
			PaneIndex:       paneIndex,
		})
	}

	// Deduplicate panes shared across grouped tmux sessions by pane_pid,
	// preferring the entry in an active window/pane.
	seenIdx := make(map[int]int, len(raw))
	outPanes := make([]LivePane, 0, len(raw))
	for _, p := range raw {
		if p.PanePID <= 0 {
			outPanes = append(outPanes, p)
			continue
		}
		if idx, exists := seenIdx[p.PanePID]; exists {
			existing := outPanes[idx]
			if paneScore(p) > paneScore(existing) {
				outPanes[idx] = p
			}
			continue
		}
		seenIdx[p.PanePID] = len(outPanes)
		outPanes = append(outPanes, p)
	}
	normalizeTelepaneTargets(outPanes)
	return outPanes, nil
}

// normalizeTelepaneTargets prevents a window-level @telepane_target option from
// tagging sidebar panes or sibling non-viewer panes in a split window, while
// preserving pane-level @telepane_target (in any window) and window-level
// @telepane_target (in windows with a single non-sidebar pane).
func normalizeTelepaneTargets(panes []LivePane) {
	type winInfo struct {
		contentCount         int
		allContentHaveTarget bool
	}
	byWin := make(map[string]*winInfo)
	for i := range panes {
		p := &panes[i]
		if p.IsSidebar() || p.SidebarPID > 0 || p.Dead {
			continue
		}
		info := byWin[p.WindowID]
		if info == nil {
			info = &winInfo{allContentHaveTarget: true}
			byWin[p.WindowID] = info
		}
		info.contentCount++
		if p.TelepaneTarget == "" {
			info.allContentHaveTarget = false
		}
	}
	for i := range panes {
		p := &panes[i]
		if p.IsSidebar() || p.SidebarPID > 0 {
			p.TelepaneTarget = ""
			continue
		}
		if p.TelepaneTarget == "" {
			continue
		}
		info := byWin[p.WindowID]
		if info != nil && info.contentCount > 1 && info.allContentHaveTarget && !IsTelepaneCommand(p.CurrentCommand) {
			p.TelepaneTarget = ""
		}
	}
}

func paneScore(p LivePane) int {
	score := 0
	if p.SessionAttached {
		score += 4
	}
	if p.WindowActive {
		score += 2
	}
	if p.PaneActive {
		score++
	}
	return score
}

// GlobalOptions fetches all global tmux options in a single subprocess call.
func (c *Client) GlobalOptions(ctx context.Context) map[string]string {
	out, err := c.Runner.Run(ctx, "show-options", "-g")
	if err != nil {
		return map[string]string{}
	}
	return ParseOptionsOutput(out)
}

// ParseOptionsOutput parses `tmux show-options -g` output into a key->value map.
func ParseOptionsOutput(out string) map[string]string {
	opts := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, val, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		opts[key] = val
	}
	return opts
}

// GetGlobalOption reads a single global tmux option value.
func (c *Client) GetGlobalOption(ctx context.Context, name string) string {
	out, err := c.Runner.Run(ctx, "show-option", "-gv", name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// SetGlobalOption writes a global tmux option.
func (c *Client) SetGlobalOption(ctx context.Context, name, value string) error {
	if value == "" {
		_, err := c.Runner.Run(ctx, "set-option", "-gu", name)
		return err
	}
	_, err := c.Runner.Run(ctx, "set-option", "-g", name, value)
	return err
}

// SetPaneOption writes a pane-scoped tmux option.
func (c *Client) SetPaneOption(ctx context.Context, paneID, name, value string) error {
	if value == "" {
		_, err := c.Runner.Run(ctx, "set-option", "-pu", "-t", paneID, name)
		return err
	}
	_, err := c.Runner.Run(ctx, "set-option", "-p", "-t", paneID, name, value)
	return err
}

// PaneCurrentPath returns #{pane_current_path} for the given pane ID.
func (c *Client) PaneCurrentPath(ctx context.Context, paneID string) string {
	if c == nil || c.Runner == nil || paneID == "" {
		return ""
	}
	out, err := c.Runner.Run(ctx, "display-message", "-p", "-t", paneID, "#{pane_current_path}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// CurrentWindowAndPane returns the window ID and active pane ID for the current tmux context.
func (c *Client) CurrentWindowAndPane(ctx context.Context, paneID string) (windowID string, active bool) {
	args := []string{"display-message", "-p"}
	if paneID != "" {
		args = append(args, "-t", paneID)
	}
	args = append(args, "#{window_id}"+fieldSep+"#{window_active}")
	out, err := c.Runner.Run(ctx, args...)
	if err != nil {
		return "", false
	}
	parts := strings.Split(out, fieldSep)
	if len(parts) < 2 {
		return "", false
	}
	return parts[0], parts[1] == "1"
}
