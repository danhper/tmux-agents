package tmux

// Option names stored in tmux.
const (
	OptPaneRole   = "@pane_role"
	OptSidebarPID = "@sidebar_pid"

	OptSidebarBin             = "@agent_sidebar_bin"
	OptSidebarWidth           = "@sidebar_width"
	OptSidebarPosition        = "@sidebar_position"
	OptSidebarBottomHeight    = "@sidebar_bottom_height"
	OptSidebarBottomTabs      = "@sidebar_bottom_tabs"
	OptSidebarUsageAccounts   = "@sidebar_usage_accounts"
	OptSidebarUsageInterval   = "@sidebar_usage_interval"
	OptSidebarUsageConfig     = "@sidebar_usage_config"
	OptSidebarAutoCreate      = "@sidebar_auto_create"
	OptSidebarAutoCreateDelay = "@sidebar_auto_create_delay"
	OptSidebarKey             = "@sidebar_key"
	OptSidebarKeyAll          = "@sidebar_key_all"

	// OptSidebarTelepaneBin names the telepane binary used to open remote sessions.
	OptSidebarTelepaneBin = "@sidebar_telepane_bin"
	// OptTelepaneTarget is the window option telepane sets to "host:pane" on windows showing a remote pane.
	OptTelepaneTarget = "@telepane_target"

	OptSidebarFilter     = "@sidebar_filter"
	OptSidebarCursor     = "@sidebar_cursor"
	OptSidebarRepoFilter = "@sidebar_repo_filter"

	OptSidebarNotifications       = "@sidebar_notifications"
	OptSidebarNotificationsEvents = "@sidebar_notifications_events"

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
	// TelepaneTarget is the window's @telepane_target ("host:pane") when it shows a remote pane.
	TelepaneTarget string
}

// IsSidebar reports whether this pane is a sidebar instance.
func (p LivePane) IsSidebar() bool {
	return p.Role == RoleSidebar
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
