package theme

import (
	"image/color"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/danhper/tmux-agents/internal/state"
)

// ColorTheme holds all TUI colors, customizable via tmux @sidebar_color_* options.
type ColorTheme struct {
	Accent            color.Color
	BorderInactive    color.Color
	StatusAll         color.Color
	StatusRunning     color.Color
	StatusWaiting     color.Color
	StatusIdle        color.Color
	StatusError       color.Color
	StatusUnknown     color.Color
	FilterInactive    color.Color
	AgentClaude       color.Color
	AgentCodex        color.Color
	AgentOpenCode     color.Color
	AgentCursor       color.Color
	AgentAgy          color.Color
	TextActive        color.Color
	TextMuted         color.Color
	TextInactive      color.Color
	ResponseText      color.Color
	SessionHeader     color.Color
	Port              color.Color
	WaitReason        color.Color
	SelectionBg       color.Color
	Branch            color.Color
	BadgeDanger       color.Color
	BadgeAuto         color.Color
	BadgePlan         color.Color
	TaskProgress      color.Color
	Subagent          color.Color
	CommitHash        color.Color
	DiffAdded         color.Color
	DiffDeleted       color.Color
	FileChange        color.Color
	PRLink            color.Color
	SectionTitle      color.Color
	ActivityTimestamp color.Color
	ResponseArrow     color.Color
	ToolMCP           color.Color
}

// DefaultColors returns the default 256-color theme matching tmux-agent-sidebar.
func DefaultColors() ColorTheme {
	return ColorTheme{
		Accent:            lipgloss.Color("153"),
		BorderInactive:    lipgloss.Color("240"),
		StatusAll:         lipgloss.Color("111"),
		StatusRunning:     lipgloss.Color("114"),
		StatusWaiting:     lipgloss.Color("221"),
		StatusIdle:        lipgloss.Color("110"),
		StatusError:       lipgloss.Color("167"),
		StatusUnknown:     lipgloss.Color("244"),
		FilterInactive:    lipgloss.Color("245"),
		AgentClaude:       lipgloss.Color("174"),
		AgentCodex:        lipgloss.Color("141"),
		AgentOpenCode:     lipgloss.Color("117"),
		AgentCursor:       lipgloss.Color("250"),
		AgentAgy:          lipgloss.Color("79"),
		TextActive:        lipgloss.Color("255"),
		TextMuted:         lipgloss.Color("252"),
		TextInactive:      lipgloss.Color("244"),
		ResponseText:      lipgloss.Color("244"),
		SessionHeader:     lipgloss.Color("39"),
		Port:              lipgloss.Color("246"),
		WaitReason:        lipgloss.Color("221"),
		SelectionBg:       lipgloss.Color("239"),
		Branch:            lipgloss.Color("109"),
		BadgeDanger:       lipgloss.Color("167"),
		BadgeAuto:         lipgloss.Color("221"),
		BadgePlan:         lipgloss.Color("117"),
		TaskProgress:      lipgloss.Color("223"),
		Subagent:          lipgloss.Color("73"),
		CommitHash:        lipgloss.Color("221"),
		DiffAdded:         lipgloss.Color("114"),
		DiffDeleted:       lipgloss.Color("174"),
		FileChange:        lipgloss.Color("221"),
		PRLink:            lipgloss.Color("117"),
		SectionTitle:      lipgloss.Color("109"),
		ActivityTimestamp: lipgloss.Color("109"),
		ResponseArrow:     lipgloss.Color("81"),
		ToolMCP:           lipgloss.Color("183"),
	}
}

// ColorsFromOptions applies @sidebar_color_* overrides from tmux global options.
func ColorsFromOptions(opts map[string]string) ColorTheme {
	t := DefaultColors()
	read := func(key string, fallback color.Color) color.Color {
		if v, ok := opts[key]; ok {
			if c, valid := ParseTmuxColor(v); valid {
				return c
			}
		}
		return fallback
	}
	t.Accent = read("@sidebar_color_accent", t.Accent)
	t.BorderInactive = read("@sidebar_color_border", t.BorderInactive)
	t.StatusAll = read("@sidebar_color_all", t.StatusAll)
	t.StatusRunning = read("@sidebar_color_running", t.StatusRunning)
	t.StatusWaiting = read("@sidebar_color_waiting", t.StatusWaiting)
	t.StatusIdle = read("@sidebar_color_idle", t.StatusIdle)
	t.StatusError = read("@sidebar_color_error", t.StatusError)
	t.FilterInactive = read("@sidebar_color_filter_inactive", t.FilterInactive)
	t.AgentClaude = read("@sidebar_color_agent_claude", t.AgentClaude)
	t.AgentCodex = read("@sidebar_color_agent_codex", t.AgentCodex)
	t.AgentOpenCode = read("@sidebar_color_agent_opencode", t.AgentOpenCode)
	t.AgentCursor = read("@sidebar_color_agent_cursor", t.AgentCursor)
	t.AgentAgy = read("@sidebar_color_agent_agy", t.AgentAgy)
	t.TextActive = read("@sidebar_color_text_active", t.TextActive)
	t.TextMuted = read("@sidebar_color_text_muted", t.TextMuted)
	t.TextInactive = read("@sidebar_color_text_inactive", t.TextInactive)
	t.ResponseText = read("@sidebar_color_response_text", t.ResponseText)
	t.SessionHeader = read("@sidebar_color_session", t.SessionHeader)
	t.Port = read("@sidebar_color_port", t.Port)
	t.WaitReason = read("@sidebar_color_wait_reason", t.WaitReason)
	t.SelectionBg = read("@sidebar_color_selection", t.SelectionBg)
	t.Branch = read("@sidebar_color_branch", t.Branch)
	t.TaskProgress = read("@sidebar_color_task_progress", t.TaskProgress)
	t.Subagent = read("@sidebar_color_subagent", t.Subagent)
	t.CommitHash = read("@sidebar_color_commit_hash", t.CommitHash)
	t.DiffAdded = read("@sidebar_color_diff_added", t.DiffAdded)
	t.DiffDeleted = read("@sidebar_color_diff_deleted", t.DiffDeleted)
	t.FileChange = read("@sidebar_color_file_change", t.FileChange)
	t.PRLink = read("@sidebar_color_pr_link", t.PRLink)
	t.SectionTitle = read("@sidebar_color_section_title", t.SectionTitle)
	t.ActivityTimestamp = read("@sidebar_color_activity_timestamp", t.ActivityTimestamp)
	t.ResponseArrow = read("@sidebar_color_response_arrow", t.ResponseArrow)
	return t
}

// ParseTmuxColor accepts xterm-256 indices (0-255) or 6-digit hex colors (#RRGGBB or RRGGBB).
func ParseTmuxColor(value string) (color.Color, bool) {
	v := strings.TrimSpace(value)
	if v == "" {
		return nil, false
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 255 {
		return lipgloss.Color(strconv.Itoa(n)), true
	}
	hex := strings.TrimPrefix(v, "#")
	if len(hex) != 6 {
		return nil, false
	}
	if _, err := strconv.ParseUint(hex, 16, 32); err != nil {
		return nil, false
	}
	return lipgloss.Color("#" + strings.ToLower(hex)), true
}

// StatusColor returns the color for a pane's status, prioritizing attention.
func (t ColorTheme) StatusColor(status state.PaneStatus, attention bool) color.Color {
	if attention {
		return t.StatusWaiting
	}
	switch status {
	case state.StatusRunning, state.StatusBackground:
		return t.StatusRunning
	case state.StatusWaiting:
		return t.StatusWaiting
	case state.StatusIdle:
		return t.StatusIdle
	case state.StatusError:
		return t.StatusError
	default:
		return t.StatusUnknown
	}
}

// AgentColor returns the color assigned to an agent type.
func (t ColorTheme) AgentColor(agent state.AgentType) color.Color {
	switch agent {
	case state.AgentClaude:
		return t.AgentClaude
	case state.AgentCodex:
		return t.AgentCodex
	case state.AgentOpenCode:
		return t.AgentOpenCode
	case state.AgentCursor:
		return t.AgentCursor
	case state.AgentAgy:
		return t.AgentAgy
	default:
		return t.StatusUnknown
	}
}

// ToolColor maps a canonical tool name to its 256-color in the Activity tab.
func (t ColorTheme) ToolColor(tool string) color.Color {
	if strings.HasPrefix(tool, "mcp__") {
		return t.ToolMCP
	}
	switch tool {
	case "Read", "Glob", "Grep", "ToolSearch", "Lsp":
		return lipgloss.Color("117")
	case "Edit", "Write", "NotebookEdit":
		return lipgloss.Color("221")
	case "Bash", "PowerShell", "Monitor":
		return lipgloss.Color("114")
	case "Agent", "SendMessage", "TeamCreate":
		return lipgloss.Color("141")
	case "WebSearch", "WebFetch":
		return lipgloss.Color("79")
	case "TaskCreate", "TaskUpdate", "TaskGet", "TaskStop", "TaskOutput", "TodoWrite":
		return lipgloss.Color("223")
	case "AskUserQuestion":
		return lipgloss.Color("174")
	default:
		return t.TextMuted
	}
}

// StatusIcons holds the glyphs rendered in the filter bar and pane rows.
type StatusIcons struct {
	All        string
	Running    string
	Background string
	Waiting    string
	Idle       string
	Error      string
	Unknown    string
}

// DefaultIcons returns the default Unicode status glyphs.
func DefaultIcons() StatusIcons {
	return StatusIcons{
		All:        "≡",
		Running:    "●",
		Background: "◎",
		Waiting:    "◐",
		Idle:       "○",
		Error:      "✕",
		Unknown:    "·",
	}
}

// IconsFromOptions applies @sidebar_icon_* overrides from tmux global options.
func IconsFromOptions(opts map[string]string) StatusIcons {
	ic := DefaultIcons()
	read := func(key, fallback string) string {
		if v := strings.TrimSpace(opts[key]); v != "" {
			return v
		}
		return fallback
	}
	ic.All = read("@sidebar_icon_all", ic.All)
	ic.Running = read("@sidebar_icon_running", ic.Running)
	ic.Background = read("@sidebar_icon_background", ic.Background)
	ic.Waiting = read("@sidebar_icon_waiting", ic.Waiting)
	ic.Idle = read("@sidebar_icon_idle", ic.Idle)
	ic.Error = read("@sidebar_icon_error", ic.Error)
	ic.Unknown = read("@sidebar_icon_unknown", ic.Unknown)
	return ic
}

// StatusIcon returns the glyph for a pane status.
func (ic StatusIcons) StatusIcon(status state.PaneStatus) string {
	switch status {
	case state.StatusRunning:
		return ic.Running
	case state.StatusBackground:
		return ic.Background
	case state.StatusWaiting:
		return ic.Waiting
	case state.StatusIdle:
		return ic.Idle
	case state.StatusError:
		return ic.Error
	default:
		return ic.Unknown
	}
}
