package tmux

import (
	"path/filepath"
	"strings"
)

// Option names stored in tmux.
const (
	OptPaneRole   = "@pane_role"
	OptSidebarPID = "@sidebar_pid"

	OptSidebarBin             = "@agent_sidebar_bin"
	OptSidebarWidth           = "@sidebar_width"
	OptSidebarWidthCols       = "@sidebar_width_cols"
	OptSidebarWidthFrom       = "@sidebar_width_from"
	OptSidebarSyncing         = "@sidebar_syncing"
	OptSidebarSyncedLayout    = "@sidebar_synced_layout"
	OptSidebarDragging        = "@sidebar_dragging"
	OptSidebarPosition        = "@sidebar_position"
	OptSidebarBottomHeight    = "@sidebar_bottom_height"
	OptSidebarBottomTabs      = "@sidebar_bottom_tabs"
	OptSidebarPermissionBadge = "@sidebar_permission_badge"
	OptSidebarUsageAccounts   = "@sidebar_usage_accounts"
	OptSidebarUsageInterval   = "@sidebar_usage_interval"
	OptSidebarUsageConfig     = "@sidebar_usage_config"
	OptSidebarAutoCreate      = "@sidebar_auto_create"
	OptSidebarAutoCreateDelay = "@sidebar_auto_create_delay"
	OptSidebarKey             = "@sidebar_key"
	OptSidebarKeyAll          = "@sidebar_key_all"

	// OptSidebarRemote turns on or off all telepane integration (remote sessions in the
	// sidebar and jump popup, and telepane notification routing). On unless set to off.
	OptSidebarRemote = "@sidebar_remote"
	// OptSidebarTelepaneBin names the telepane binary used to open remote sessions.
	OptSidebarTelepaneBin = "@sidebar_telepane_bin"
	// OptTelepaneTarget is the pane/window option telepane sets to "host:pane" on panes showing a remote pane.
	OptTelepaneTarget = "@telepane_target"
	// OptSidebarJumpRemotePanes turns on or off the other machines' panes that run no
	// agent (shells and other programs) in the go-to-anything picker. On unless set to off.
	OptSidebarJumpRemotePanes = "@sidebar_jump_remote_panes"

	OptSidebarFilter     = "@sidebar_filter"
	OptSidebarCursor     = "@sidebar_cursor"
	OptSidebarRepoFilter = "@sidebar_repo_filter"

	OptSidebarNotifications       = "@sidebar_notifications"
	OptSidebarNotificationsEvents = "@sidebar_notifications_events"
	// OptSidebarNotificationsViaTelepane routes notifications through telepane when it is set up (default on).
	OptSidebarNotificationsViaTelepane = "@sidebar_notifications_via_telepane"

	RoleSidebar = "sidebar"
)

// LivePane holds tmux-native metadata for one pane returned by `list-panes -a`.
type LivePane struct {
	SessionName     string
	SessionAttached bool
	WindowID        string
	WindowName      string
	WindowActive    bool
	PaneID          string
	PaneActive      bool
	PanePID         int
	CurrentCommand  string
	CurrentPath     string
	Title           string
	Dead            bool
	Role            string
	SidebarPID      int
	// TelepaneTarget is the pane's @telepane_target ("host:pane") when it shows a remote pane
	// (or the window's @telepane_target for single-pane windows).
	TelepaneTarget string
	// WindowIndex and PaneIndex are the numbers tmux shows for the window and the pane,
	// or -1 when tmux did not report them.
	WindowIndex int
	PaneIndex   int
}

// IsSidebar reports whether this pane is a sidebar instance.
func (p LivePane) IsSidebar() bool {
	return p.Role == RoleSidebar
}

// IsTelepaneCommand reports whether cmd is the telepane binary.
func IsTelepaneCommand(cmd string) bool {
	return filepath.Base(strings.TrimSpace(cmd)) == "telepane"
}

// IsTelepaneViewer reports whether this pane is a telepane viewer showing a remote pane.
func (p LivePane) IsTelepaneViewer() bool {
	return !p.IsSidebar() && p.SidebarPID == 0 && (p.TelepaneTarget != "" || IsTelepaneCommand(p.CurrentCommand))
}

// OptionEnabled reports whether the on/off option name is on in opts. An option that is
// unset or empty counts as on; "off", "false", "no" and "0" turn it off.
func OptionEnabled(opts map[string]string, name string) bool {
	switch strings.ToLower(strings.TrimSpace(opts[name])) {
	case "off", "false", "no", "0":
		return false
	default:
		return true
	}
}

// IsShellCommand reports whether the pane's foreground command is an interactive shell.
func IsShellCommand(cmd string) bool {
	switch cmd {
	case "sh", "bash", "zsh", "fish", "dash", "ksh", "tcsh", "csh", "nu", "elvish", "xonsh", "-bash", "-zsh", "-fish", "-sh":
		return true
	default:
		return false
	}
}
