package tmux

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/danhper/tmux-agents/internal/termfocus"
)

// TerminalFocuser brings another tmux client's terminal window (and tab, when
// supported) to the foreground.
type TerminalFocuser interface {
	FocusClient(ctx context.Context, target termfocus.Client, current *termfocus.Client) bool
}

// AttachedClient represents a terminal client currently attached to the tmux server.
type AttachedClient struct {
	TTY         string
	PID         int
	SessionID   string
	SessionName string
	Activity    int64
	Focused     bool
}

// FocusOptions describes the target pane to focus along with optional
// originating pane/client context so FocusPaneWithOptions knows which terminal
// initiated the jump.
type FocusOptions struct {
	SessionName  string
	WindowID     string
	PaneID       string
	SourcePaneID string
	SourceClient string
}

var listClientsFormat = strings.Join([]string{
	"#{client_tty}",
	"#{client_pid}",
	"#{session_id}",
	"#{session_name}",
	"#{client_activity}",
	"#{client_flags}",
}, fieldSep)

// ListClients returns all clients currently attached to the tmux server.
func (c *Client) ListClients(ctx context.Context) ([]AttachedClient, error) {
	out, err := c.Runner.Run(ctx, "list-clients", "-F", listClientsFormat)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(out) == "" {
		return nil, nil
	}
	var clients []AttachedClient
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, fieldSep)
		if len(parts) < 5 {
			continue
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
		activity, _ := strconv.ParseInt(strings.TrimSpace(parts[4]), 10, 64)
		focused := false
		if len(parts) >= 6 {
			for flag := range strings.SplitSeq(parts[5], ",") {
				if strings.TrimSpace(flag) == "focused" {
					focused = true
					break
				}
			}
		}
		clients = append(clients, AttachedClient{
			TTY:         strings.TrimSpace(parts[0]),
			PID:         pid,
			SessionID:   strings.TrimSpace(parts[2]),
			SessionName: strings.TrimSpace(parts[3]),
			Activity:    activity,
			Focused:     focused,
		})
	}
	return clients, nil
}

// FocusPane switches to the target pane, focusing another terminal window when
// the target session is already attached in a different terminal instead of
// switching the current terminal's tmux session.
func (c *Client) FocusPane(ctx context.Context, sessionName, windowID, paneID string) error {
	return c.FocusPaneWithOptions(ctx, FocusOptions{
		SessionName: sessionName,
		WindowID:    windowID,
		PaneID:      paneID,
	})
}

// FocusPaneWithOptions focuses the target pane using optional caller context to
// distinguish the originating terminal from other attached tmux clients.
func (c *Client) FocusPaneWithOptions(ctx context.Context, opts FocusOptions) error {
	if opts.SessionName == "" {
		return c.selectWindowAndPane(ctx, "", opts.WindowID, opts.PaneID)
	}

	clients, _ := c.ListClients(ctx)
	current, currentSessionID, currentSessionName := c.resolveCurrentClient(ctx, clients, opts)

	// Target pane is already in the current terminal's session: just select
	// the window and pane locally without switching sessions or raising windows.
	if (currentSessionName != "" && opts.SessionName == currentSessionName) ||
		(currentSessionID != "" && opts.SessionName == currentSessionID) {
		return c.selectWindowAndPane(ctx, currentSessionID, opts.WindowID, opts.PaneID)
	}

	// Look for another attached terminal already displaying the target session.
	var others []AttachedClient
	for _, cl := range clients {
		if cl.SessionName != opts.SessionName && cl.SessionID != opts.SessionName {
			continue
		}
		if current != nil && (cl.TTY == current.TTY || (cl.PID > 0 && cl.PID == current.PID)) {
			continue
		}
		others = append(others, cl)
	}
	slices.SortStableFunc(others, func(a, b AttachedClient) int {
		if a.Activity != b.Activity {
			if a.Activity > b.Activity {
				return -1
			}
			return 1
		}
		return 0
	})

	if len(others) > 0 && c.Focuser != nil {
		targetSessionID := others[0].SessionID
		if err := c.selectWindowAndPane(ctx, targetSessionID, opts.WindowID, opts.PaneID); err != nil {
			return err
		}
		var curClient *termfocus.Client
		if current != nil {
			curClient = &termfocus.Client{PID: current.PID, TTY: current.TTY}
		}
		for _, target := range others {
			if c.Focuser.FocusClient(ctx, termfocus.Client{PID: target.PID, TTY: target.TTY}, curClient) {
				return nil
			}
		}
		// Could not focus any other terminal hosting the target session (for
		// example, SSH client, unsupported compositor, or same window without
		// tab IPC). Fall back to switching the current client.
		targetSess := targetSessionID
		if targetSess == "" {
			targetSess = opts.SessionName
		}
		_ = c.switchClient(ctx, currentClientTTY(current), targetSess)
		return nil
	}

	_ = c.switchClient(ctx, currentClientTTY(current), opts.SessionName)
	return c.selectWindowAndPane(ctx, "", opts.WindowID, opts.PaneID)
}

func (c *Client) resolveCurrentClient(ctx context.Context, clients []AttachedClient, opts FocusOptions) (*AttachedClient, string, string) {
	if len(clients) == 0 {
		return nil, "", ""
	}

	if tty := strings.TrimSpace(opts.SourceClient); tty != "" {
		for i := range clients {
			if clients[i].TTY == tty {
				return &clients[i], clients[i].SessionID, clients[i].SessionName
			}
		}
	}

	sourcePane := strings.TrimSpace(opts.SourcePaneID)
	if sourcePane == "" {
		sourcePane = strings.TrimSpace(c.getenv("TMUX_PANE"))
	}
	if sourcePane != "" {
		if out, err := c.Runner.Run(ctx, "display-message", "-p", "-t", sourcePane, "#{session_id}"+fieldSep+"#{session_name}"); err == nil {
			parts := strings.Split(strings.TrimSpace(out), fieldSep)
			if len(parts) >= 2 && (parts[0] != "" || parts[1] != "") {
				sid, sname := parts[0], parts[1]
				if best := bestClientForSession(clients, sid, sname); best != nil {
					return best, sid, sname
				}
				return nil, sid, sname
			}
		}
	}

	if strings.TrimSpace(c.getenv("TMUX")) == "" {
		return nil, "", ""
	}

	// Inside tmux without a known pane (e.g. a user-bound display-popup):
	// if exactly one client reports focus-events focus, that is our client.
	focusedIdx := -1
	focusedCount := 0
	for i := range clients {
		if clients[i].Focused {
			focusedIdx = i
			focusedCount++
		}
	}
	if focusedCount == 1 {
		cl := &clients[focusedIdx]
		return cl, cl.SessionID, cl.SessionName
	}

	if out, err := c.Runner.Run(ctx, "display-message", "-p", "#{client_tty}"); err == nil {
		tty := strings.TrimSpace(out)
		for i := range clients {
			if clients[i].TTY == tty {
				cl := &clients[i]
				return cl, cl.SessionID, cl.SessionName
			}
		}
	}

	// Final fallback: most recently active client on the server.
	bestIdx := 0
	for i := 1; i < len(clients); i++ {
		if clients[i].Activity > clients[bestIdx].Activity {
			bestIdx = i
		}
	}
	cl := &clients[bestIdx]
	return cl, cl.SessionID, cl.SessionName
}

func bestClientForSession(clients []AttachedClient, sessionID, sessionName string) *AttachedClient {
	var best *AttachedClient
	for i := range clients {
		cl := &clients[i]
		if (sessionID == "" || cl.SessionID != sessionID) && (sessionName == "" || cl.SessionName != sessionName) {
			continue
		}
		if best == nil ||
			(cl.Focused && !best.Focused) ||
			(cl.Focused == best.Focused && cl.Activity > best.Activity) {
			best = cl
		}
	}
	return best
}

func currentClientTTY(cl *AttachedClient) string {
	if cl == nil {
		return ""
	}
	return cl.TTY
}

func (c *Client) selectWindowAndPane(ctx context.Context, sessionID, windowID, paneID string) error {
	if windowID != "" {
		target := windowID
		if sessionID != "" && !strings.Contains(windowID, ":") {
			target = sessionID + ":" + windowID
		}
		if _, err := c.Runner.Run(ctx, "select-window", "-t", target); err != nil {
			return err
		}
	}
	if paneID != "" {
		if _, err := c.Runner.Run(ctx, "select-pane", "-t", paneID); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) switchClient(ctx context.Context, clientTTY, session string) error {
	args := []string{"switch-client"}
	if clientTTY != "" {
		args = append(args, "-c", clientTTY)
	}
	args = append(args, "-t", session)
	_, err := c.Runner.Run(ctx, args...)
	return err
}

// FocusTelepaneWindow focuses the non-sidebar pane inside the local tmux window
// hosting a remote telepane target. windowID is the window returned by
// `telepane open --print` (optional when target matches @telepane_target);
// target is "host:pane". It returns the focused pane ID when resolved.
func (c *Client) FocusTelepaneWindow(ctx context.Context, windowID, target, sourcePaneID, sourceClient string) (string, error) {
	windowID = strings.TrimSpace(windowID)
	target = strings.TrimSpace(target)

	panes, err := c.ListPanes(ctx)
	if err == nil {
		if pane, ok := findTelepanePane(panes, windowID, target); ok {
			err := c.FocusPaneWithOptions(ctx, FocusOptions{
				SessionName:  pane.SessionName,
				WindowID:     pane.WindowID,
				PaneID:       pane.PaneID,
				SourcePaneID: sourcePaneID,
				SourceClient: sourceClient,
			})
			return pane.PaneID, err
		}
		if windowID != "" {
			for _, lp := range panes {
				if lp.WindowID == windowID {
					return "", c.FocusPaneWithOptions(ctx, FocusOptions{
						SessionName:  lp.SessionName,
						WindowID:     lp.WindowID,
						SourcePaneID: sourcePaneID,
						SourceClient: sourceClient,
					})
				}
			}
		}
	}
	if windowID != "" {
		return "", c.FocusPaneWithOptions(ctx, FocusOptions{
			WindowID:     windowID,
			SourcePaneID: sourcePaneID,
			SourceClient: sourceClient,
		})
	}
	return "", nil
}

func findTelepanePane(panes []LivePane, windowID, target string) (LivePane, bool) {
	pick := func(match func(LivePane) bool) (LivePane, bool) {
		var best LivePane
		bestScore := -1
		for _, lp := range panes {
			if lp.IsSidebar() || lp.SidebarPID > 0 || lp.Dead || lp.CurrentCommand == "tmux-agents" {
				continue
			}
			if !match(lp) {
				continue
			}
			score := 0
			if IsTelepaneCommand(lp.CurrentCommand) {
				score += 4
			}
			if target != "" && lp.TelepaneTarget == target {
				score += 2
			}
			if lp.PaneActive {
				score++
			}
			if score > bestScore {
				best = lp
				bestScore = score
			}
		}
		return best, bestScore >= 0
	}

	if windowID != "" {
		if lp, ok := pick(func(lp LivePane) bool { return lp.WindowID == windowID }); ok {
			return lp, true
		}
	}
	if target != "" {
		return pick(func(lp LivePane) bool { return lp.TelepaneTarget == target })
	}
	return LivePane{}, false
}
