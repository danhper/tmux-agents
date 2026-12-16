package state

import (
	"path/filepath"
	"strings"
)

// AgentType identifies a supported coding agent.
type AgentType string

const (
	AgentUnknown  AgentType = ""
	AgentClaude   AgentType = "claude"
	AgentCodex    AgentType = "codex"
	AgentOpenCode AgentType = "opencode"
	AgentCursor   AgentType = "cursor"
	AgentAgy      AgentType = "agy"
)

// Label returns the human-readable agent label shown when no session title exists.
func (a AgentType) Label() string {
	if a == "" {
		return "unknown"
	}
	return string(a)
}

// ParseAgent normalizes an agent identifier string.
func ParseAgent(s string) AgentType {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "claude", "claude-code":
		return AgentClaude
	case "codex":
		return AgentCodex
	case "opencode":
		return AgentOpenCode
	case "cursor", "cursor-agent":
		return AgentCursor
	case "agy", "antigravity":
		return AgentAgy
	default:
		return AgentUnknown
	}
}

// PaneStatus represents the operational state of an agent pane.
type PaneStatus string

const (
	StatusUnknown    PaneStatus = ""
	StatusRunning    PaneStatus = "running"
	StatusBackground PaneStatus = "background"
	StatusWaiting    PaneStatus = "waiting"
	StatusIdle       PaneStatus = "idle"
	StatusError      PaneStatus = "error"
)

// Priority ranks status importance: running > permission/waiting > background > idle > unknown.
func (s PaneStatus) Priority(attention bool) int {
	if attention {
		return 4
	}
	switch s {
	case StatusRunning:
		return 5
	case StatusWaiting:
		return 4
	case StatusBackground:
		return 3
	case StatusError:
		return 2
	case StatusIdle:
		return 1
	default:
		return 0
	}
}

// PermissionMode represents an agent's active approval/permission mode.
type PermissionMode string

const (
	PermDefault           PermissionMode = ""
	PermPlan              PermissionMode = "plan"
	PermAcceptEdits       PermissionMode = "acceptEdits"
	PermAuto              PermissionMode = "auto"
	PermDontAsk           PermissionMode = "dontAsk"
	PermBypassPermissions PermissionMode = "bypassPermissions"
	PermDefer             PermissionMode = "defer"
)

// NormalizePermissionMode maps raw agent permission mode strings into canonical values.
func NormalizePermissionMode(raw string) PermissionMode {
	switch strings.TrimSpace(raw) {
	case "", "default":
		return PermDefault
	case "plan":
		return PermPlan
	case "acceptEdits", "accept-edits", "edit":
		return PermAcceptEdits
	case "auto", "full-auto", "auto-review":
		return PermAuto
	case "dontAsk", "dont-ask":
		return PermDontAsk
	case "bypassPermissions", "bypass", "yolo", "force", "!":
		return PermBypassPermissions
	case "defer":
		return PermDefer
	default:
		return PermissionMode(strings.TrimSpace(raw))
	}
}

// Badge returns the compact TUI badge label for the permission mode.
func (m PermissionMode) Badge() string {
	switch m {
	case PermPlan:
		return "plan"
	case PermAcceptEdits:
		return "edit"
	case PermAuto:
		return "auto"
	case PermDontAsk:
		return "dontAsk"
	case PermBypassPermissions:
		return "!"
	case PermDefer:
		return "defer"
	default:
		return ""
	}
}

// Subagent represents a live child agent attached to a parent pane.
type Subagent struct {
	ID        string `json:"id,omitempty"`
	Type      string `json:"type"`
	StartedAt int64  `json:"started_at,omitempty"`
}

// WorktreeMeta holds optional worktree metadata reported by an agent hook.
type WorktreeMeta struct {
	Name            string `json:"name,omitempty"`
	Path            string `json:"path,omitempty"`
	Branch          string `json:"branch,omitempty"`
	OriginalRepoDir string `json:"original_repo_dir,omitempty"`
}

// NotifyRecord tracks desktop notification cooldown state per event kind.
type NotifyRecord struct {
	Fingerprint string `json:"fingerprint"`
	SentAt      int64  `json:"sent_at"`
	RunID       string `json:"run_id,omitempty"`
}

// PaneState is the persisted runtime state written by hook invocations and read by the TUI.
type PaneState struct {
	PaneID                string                  `json:"pane_id"`
	Agent                 AgentType               `json:"agent,omitempty"`
	Status                PaneStatus              `json:"status,omitempty"`
	Attention             bool                    `json:"attention,omitempty"`
	Cwd                   string                  `json:"cwd,omitempty"`
	WorkspacePaths        []string                `json:"workspace_paths,omitempty"`
	ClaudeConfigDir       string                  `json:"claude_config_dir,omitempty"`
	CodexHome             string                  `json:"codex_home,omitempty"`
	BgCmd                 string                  `json:"bg_cmd,omitempty"`
	PermissionMode        PermissionMode          `json:"permission_mode,omitempty"`
	Prompt                string                  `json:"prompt,omitempty"`
	PromptSource          string                  `json:"prompt_source,omitempty"` // "user" or "response"
	LatestResponse        string                  `json:"latest_response,omitempty"`
	SessionID             string                  `json:"session_id,omitempty"`
	SessionTitle          string                  `json:"session_title,omitempty"` // of SessionID; see Store.SetSessionTitle
	TranscriptPath        string                  `json:"transcript_path,omitempty"`
	CodexDaemon           bool                    `json:"codex_daemon,omitempty"`
	StartedAt             int64                   `json:"started_at,omitempty"`
	ParentRunning         bool                    `json:"parent_running,omitempty"`
	Subagents             []Subagent              `json:"subagents,omitempty"`
	WaitReason            string                  `json:"wait_reason,omitempty"`
	Worktree              *WorktreeMeta           `json:"worktree,omitempty"`
	NotificationRunID     string                  `json:"notification_run_id,omitempty"`
	NotifyCooldowns       map[string]NotifyRecord `json:"notify_cooldowns,omitempty"`
	PendingWorktreeRemove bool                    `json:"pending_worktree_remove,omitempty"`
	// Repository identity recorded by hooks so other machines can group this pane
	// without running git remotely. RepoCwd is the directory the values were probed for.
	RepoKey    string `json:"repo_key,omitempty"`
	RepoName   string `json:"repo_name,omitempty"`
	Branch     string `json:"branch,omitempty"`
	IsWorktree bool   `json:"is_worktree,omitempty"`
	RepoCwd    string `json:"repo_cwd,omitempty"`
	UpdatedAt  int64  `json:"updated_at,omitempty"`
}

// ActivityEntry is a single tool call or turn-barrier entry stored in a pane's activity ring.
type ActivityEntry struct {
	Timestamp    int64    `json:"ts"`
	Tool         string   `json:"tool"`
	Label        string   `json:"label,omitempty"`
	Summary      string   `json:"summary,omitempty"` // optional semantic summary (e.g. from agentcmd)
	Tags         []string `json:"tags,omitempty"`    // optional effect tags (e.g. git, rm, net, write)
	FromSubagent bool     `json:"from_subagent,omitempty"`
	TaskReset    bool     `json:"task_reset,omitempty"`
	TaskID       string   `json:"task_id,omitempty"`
	TaskSubject  string   `json:"task_subject,omitempty"`
	TaskStatus   string   `json:"task_status,omitempty"` // pending, in_progress, completed, deleted
}

// TaskItem represents one tracked task from TaskCreate/TaskUpdate activity entries.
type TaskItem struct {
	ID      string
	Subject string
	Status  string // pending, in_progress, completed
}

// TaskProgress summarizes active tasks since the latest turn barrier.
type TaskProgress struct {
	Tasks       []TaskItem
	Completed   int
	InProgress  int
	Pending     int
	LastUpdated int64
}

// ExtractTaskProgress derives task progress from activity entries since the last TaskReset.
func ExtractTaskProgress(entries []ActivityEntry) *TaskProgress {
	start := 0
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].TaskReset {
			start = i + 1
			break
		}
	}

	var order []string
	byID := map[string]*TaskItem{}
	var lastTS int64
	for _, e := range entries[start:] {
		if e.TaskID == "" {
			continue
		}
		if e.Timestamp > lastTS {
			lastTS = e.Timestamp
		}
		switch e.Tool {
		case "TaskCreate":
			if _, exists := byID[e.TaskID]; !exists {
				order = append(order, e.TaskID)
			}
			status := e.TaskStatus
			if status == "" {
				status = "pending"
			}
			byID[e.TaskID] = &TaskItem{
				ID:      e.TaskID,
				Subject: e.TaskSubject,
				Status:  status,
			}
		case "TaskUpdate":
			if e.TaskStatus == "deleted" {
				delete(byID, e.TaskID)
				continue
			}
			item, ok := byID[e.TaskID]
			if !ok {
				order = append(order, e.TaskID)
				item = &TaskItem{ID: e.TaskID, Status: "pending"}
				byID[e.TaskID] = item
			}
			if e.TaskSubject != "" {
				item.Subject = e.TaskSubject
			}
			if e.TaskStatus != "" {
				item.Status = e.TaskStatus
			}
		}
	}

	if len(byID) == 0 {
		return nil
	}

	tp := &TaskProgress{LastUpdated: lastTS}
	for _, id := range order {
		item, ok := byID[id]
		if !ok {
			continue
		}
		tp.Tasks = append(tp.Tasks, *item)
		switch item.Status {
		case "completed":
			tp.Completed++
		case "in_progress":
			tp.InProgress++
		default:
			tp.Pending++
		}
	}
	if len(tp.Tasks) == 0 {
		return nil
	}
	return tp
}

// ResolveWorkspaceCwd selects the workspace path matching panePath when an agent
// reports multiple workspaces (e.g. agy attaching a default project workspace ahead
// of the pane's launch directory). Falls back to hookCwd when no workspace matches.
func ResolveWorkspaceCwd(panePath, hookCwd string, workspacePaths []string) string {
	panePath = strings.TrimSpace(panePath)
	if panePath != "" && len(workspacePaths) > 0 {
		best := ""
		bestLen := -1
		for _, wp := range workspacePaths {
			wp = strings.TrimSpace(wp)
			if wp == "" {
				continue
			}
			if isSameOrSubpath(panePath, wp) && len(wp) > bestLen {
				best = wp
				bestLen = len(wp)
			}
		}
		if best != "" {
			return best
		}
	}
	return hookCwd
}

func isSameOrSubpath(child, parent string) bool {
	if pathWithin(child, parent) {
		return true
	}
	rc, err1 := filepath.EvalSymlinks(child)
	rp, err2 := filepath.EvalSymlinks(parent)
	if err1 == nil && err2 == nil {
		return pathWithin(rc, rp)
	}
	return false
}

func pathWithin(child, parent string) bool {
	c := filepath.Clean(child)
	p := filepath.Clean(parent)
	if c == p {
		return true
	}
	if p == string(filepath.Separator) {
		return strings.HasPrefix(c, p)
	}
	return strings.HasPrefix(c, p+string(filepath.Separator))
}
