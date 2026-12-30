package hook

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/adapter"
	"github.com/danhper/tmux-agents/internal/cmdlabel"
	"github.com/danhper/tmux-agents/internal/codexdaemon"
	"github.com/danhper/tmux-agents/internal/gitinfo"
	"github.com/danhper/tmux-agents/internal/notify"
	"github.com/danhper/tmux-agents/internal/proc"
	"github.com/danhper/tmux-agents/internal/remote"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
)

// Env bundles dependencies for executing a hook invocation (easily mocked in tests).
type Env struct {
	Store    *state.Store
	Tmux     *tmux.Client
	Notifier notify.Sender
	// NewNotifier builds a Sender from tmux global options when Notifier is nil,
	// called lazily only when a hook actually emits a notification.
	NewNotifier  func(opts map[string]string) notify.Sender
	NotifyConfig *notify.Config
	Getenv       func(string) string
	Now          func() time.Time
	PID          int
	Stdin        io.Reader
	Stdout       io.Writer
	// ProbeRepo resolves repository identity for a directory (default: gitinfo.ProbeRepo).
	ProbeRepo func(ctx context.Context, dir string) gitinfo.RepoIdentity
	// RecordRepo reports whether hooks should probe and record git repo identity for remote
	// peers (default: remote.Available(env.Getenv)).
	RecordRepo func() bool
	// Ancestors returns the top-down process ancestor chain for pid (excluding tmux and above).
	// When non-nil, Run drops hooks originating from nested subprocess agents.
	Ancestors func(pid int) []proc.Entry
	// TakeSnapshot overrides proc.TakeSnapshot for deterministic tests.
	TakeSnapshot func(ctx context.Context) (*proc.Snapshot, error)
}

// Run processes `tmux-agents hook <agent> <eventName>` and writes any required stdout contract.
func Run(ctx context.Context, env Env, agentArg, eventName string) error {
	if env.Getenv == nil {
		env.Getenv = os.Getenv
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.PID == 0 {
		env.PID = os.Getpid()
	}
	if env.Stdout == nil {
		env.Stdout = io.Discard
	}

	ad := adapter.Resolve(agentArg)
	if ad == nil {
		return nil
	}

	// agy requires `{}` on stdout for every hook invocation.
	writeAgyOK := func() {
		if ad.Agent() == state.AgentAgy {
			_, _ = io.WriteString(env.Stdout, "{}\n")
		}
	}

	payload := ReadPayload(env.Stdin)

	// Drop Claude events originating from `claude remote-control` bridge sessions.
	if ad.Agent() == state.AgentClaude && env.Getenv("CLAUDE_CODE_ENVIRONMENT_KIND") == "bridge" {
		return nil
	}

	// Drop Cursor compatibility replays of Claude hooks.
	if ad.Agent() != state.AgentCursor && adapter.IsCursorPayload(payload) {
		writeAgyOK()
		return nil
	}

	ev := ad.Parse(eventName, payload)
	if ev == nil {
		writeAgyOK()
		return nil
	}

	if env.Store == nil {
		var err error
		env.Store, err = state.Open(state.DefaultDir(env.Getenv))
		if err != nil {
			writeAgyOK()
			return err
		}
	}

	targetPanes := resolveTargetPanes(ctx, env, ad.Agent(), ev.SessionID)
	if len(targetPanes) == 0 {
		writeAgyOK()
		if ev.Response != "" {
			_, _ = io.WriteString(env.Stdout, ev.Response+"\n")
		}
		return nil
	}

	var notifyCfg notify.Config
	var globalOpts map[string]string
	var optsLoaded bool
	loadOpts := func() map[string]string {
		if !optsLoaded {
			optsLoaded = true
			if env.Tmux != nil {
				globalOpts = env.Tmux.GlobalOptions(ctx)
			}
		}
		return globalOpts
	}
	if canNotify(ev) {
		if env.NotifyConfig != nil {
			notifyCfg = *env.NotifyConfig
		} else if env.Tmux != nil {
			notifyCfg = notify.ConfigFromOptions(loadOpts())
		}
	}
	var resolvedNotifier notify.Sender
	resolveNotifier := func() notify.Sender {
		if env.Notifier != nil {
			return env.Notifier
		}
		if resolvedNotifier == nil && env.NewNotifier != nil {
			resolvedNotifier = env.NewNotifier(loadOpts())
		}
		return resolvedNotifier
	}

	claudeCfgDir := ""
	codexHome := ""
	if ad.Agent() == state.AgentClaude {
		claudeCfgDir = strings.TrimSpace(env.Getenv("CLAUDE_CONFIG_DIR"))
	} else if ad.Agent() == state.AgentCodex {
		codexHome = strings.TrimSpace(env.Getenv("CODEX_HOME"))
	}

	for _, paneID := range targetPanes {
		applyEvent(ctx, env, paneID, ev, claudeCfgDir, codexHome, notifyCfg, resolveNotifier)
	}

	writeAgyOK()
	if ev.Response != "" {
		_, _ = io.WriteString(env.Stdout, ev.Response+"\n")
	}
	return nil
}

func canNotify(ev *adapter.AgentEvent) bool {
	switch ev.Kind {
	case adapter.EventNotification:
		return !ev.MetaOnly
	case adapter.EventStop, adapter.EventStopFailure, adapter.EventPermissionDenied, adapter.EventTaskCompleted:
		return true
	default:
		return false
	}
}

func resolveTargetPanes(ctx context.Context, env Env, agent state.AgentType, sessionID string) []string {
	if env.Ancestors != nil {
		if chain := env.Ancestors(env.PID); proc.IsNestedAgentChain(chain, agent) {
			return nil
		}
	}

	envPane := strings.TrimSpace(env.Getenv("TMUX_PANE"))

	// Codex daemon hooks may inherit the daemon's TMUX_PANE (or none).
	// Route by session_id match against stored state & pane titles with live Codex process trees.
	if agent == state.AgentCodex && sessionID != "" && env.Tmux != nil && env.Store != nil {
		if routed, handled := routeCodexHookPanes(ctx, env, sessionID, envPane); handled {
			return routed
		}
	}

	if envPane == "" {
		return nil
	}
	return []string{envPane}
}

func routeCodexHookPanes(ctx context.Context, env Env, sessionID, envPane string) ([]string, bool) {
	panes, err := env.Tmux.ListPanes(ctx)
	if err != nil || len(panes) == 0 {
		return nil, false
	}
	takeSnap := env.TakeSnapshot
	if takeSnap == nil {
		takeSnap = proc.TakeSnapshot
	}
	snap, _ := takeSnap(ctx)
	stored, _ := env.Store.ReadAllPanes()

	var matched []string
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			matched = append(matched, id)
		}
	}

	for _, p := range panes {
		if p.IsSidebar() || p.Dead || p.IsTelepaneViewer() {
			continue
		}
		if ps := stored[p.PaneID]; ps != nil && ps.SessionID == sessionID {
			if snap == nil {
				add(p.PaneID)
			} else if top := snap.DetectAgent(p.PanePID); top == state.AgentUnknown || top == state.AgentCodex {
				add(p.PaneID)
			}
			continue
		}
		if prefix := codexdaemon.TitleThreadPrefix(p.Title); prefix != "" && strings.HasPrefix(sessionID, prefix) {
			if snap == nil || snap.DetectAgent(p.PanePID) == state.AgentCodex {
				add(p.PaneID)
			}
		}
	}
	if len(matched) > 0 {
		return matched, true
	}

	// Only fall back to inherited $TMUX_PANE if our hook PID is an actual descendant of that pane
	// and is not running inside a nested subprocess agent.
	if envPane != "" && snap != nil {
		for _, p := range panes {
			if p.PaneID == envPane && snap.IsDescendant(p.PanePID, env.PID) && !snap.IsNestedAgent(p.PanePID, env.PID, state.AgentCodex) {
				return []string{envPane}, true
			}
		}
		return nil, true
	}
	return nil, false
}

func applyEvent(ctx context.Context, env Env, paneID string, ev *adapter.AgentEvent, claudeCfgDir, codexHome string, notifyCfg notify.Config, resolveNotifier func() notify.Sender) {
	now := env.Now().Unix()

	switch ev.Kind {
	case adapter.EventSessionEnd:
		// Subagent / nested-agent parent protection: atomically check under pane lock and
		// don't wipe parent while child subagents are active or when the event belongs to
		// a different agent or session than the pane's current owner.
		_, _ = env.Store.DeletePaneIf(paneID, func(ps *state.PaneState) bool {
			if ps == nil {
				return true
			}
			if len(ps.Subagents) > 0 {
				return false
			}
			if ps.Agent != state.AgentUnknown && ev.Agent != state.AgentUnknown && ps.Agent != ev.Agent {
				return false
			}
			if ps.SessionID != "" && ev.SessionID != "" && ps.SessionID != ev.SessionID {
				return false
			}
			return true
		})
		return

	case adapter.EventActivityLog:
		ps, _ := env.Store.ReadPane(paneID)
		cwd := ""
		if ps != nil {
			cwd = ps.Cwd
		}
		lbl := cmdlabel.Extract(ev.ToolName, ev.ToolInput, ev.ToolResponse, cwd)
		_ = env.Store.AppendActivity(paneID, state.ActivityEntry{
			Timestamp:    now,
			Tool:         ev.ToolName,
			Label:        lbl.Label,
			Summary:      lbl.Summary,
			Tags:         lbl.Tags,
			FromSubagent: ev.FromSubagent,
			TaskID:       lbl.TaskID,
			TaskSubject:  lbl.TaskSubject,
			TaskStatus:   lbl.TaskStatus,
		})
		// Subagent tool calls log activity and keep the pane marked running while subagents work,
		// without touching parent PermissionMode or BgCmd.
		if ev.FromSubagent {
			_, _ = env.Store.UpdatePane(paneID, func(p *state.PaneState) {
				if p.Agent == state.AgentUnknown && ev.Agent != state.AgentUnknown {
					p.Agent = ev.Agent
				}
				if ev.AgentID != "" {
					upsertSubagent(p, ev.AgentID, ev.AgentType, now, false)
				} else if p.Status == "" || p.Status == state.StatusIdle {
					p.Status = state.StatusRunning
					if p.StartedAt == 0 {
						p.StartedAt = now
					}
				}
			})
			return
		}
		// Handle spawned subagents (e.g. agy invoke_subagent), plan mode switches,
		// background shells, and clearing a resolved approval/input wait state.
		spawnedSubagent := ev.AgentID != "" && ev.AgentType != ""
		if needsWaitingClear(ps) || spawnedSubagent || ev.ToolName == "EnterPlanMode" || ev.ToolName == "ExitPlanMode" || lbl.BgCmd != "" {
			_, _ = env.Store.UpdatePane(paneID, func(p *state.PaneState) {
				resumeFromWaiting(p, now)
				if spawnedSubagent {
					upsertSubagent(p, ev.AgentID, ev.AgentType, now, true)
				}
				switch ev.ToolName {
				case "EnterPlanMode":
					p.PermissionMode = state.PermPlan
				case "ExitPlanMode":
					if p.PermissionMode == state.PermPlan {
						p.PermissionMode = state.PermDefault
					}
				}
				if lbl.BgCmd != "" {
					p.BgCmd = lbl.BgCmd
					if p.Status == "" || p.Status == state.StatusIdle {
						p.Status = state.StatusBackground
					}
				}
			})
		}
		return

	case adapter.EventToolFailure:
		ps, _ := env.Store.ReadPane(paneID)
		cwd := ""
		if ps != nil {
			cwd = ps.Cwd
		}
		if ev.ToolName != "" {
			lbl := cmdlabel.Extract(ev.ToolName, ev.ToolInput, ev.ToolResponse, cwd)
			_ = env.Store.AppendActivity(paneID, state.ActivityEntry{
				Timestamp:    now,
				Tool:         ev.ToolName,
				Label:        lbl.Label,
				Summary:      lbl.Summary,
				Tags:         lbl.Tags,
				FromSubagent: ev.FromSubagent,
			})
		}
		if ev.IsInterrupt {
			_, _ = env.Store.UpdatePane(paneID, func(p *state.PaneState) {
				p.ParentRunning = false
				p.Attention = false
				p.WaitReason = ""
				if len(p.Subagents) > 0 {
					p.Status = state.StatusRunning
					if p.StartedAt == 0 {
						p.StartedAt = now
					}
					return
				}
				p.Status = state.StatusIdle
				p.StartedAt = 0
			})
			return
		}
		if needsWaitingClear(ps) {
			_, _ = env.Store.UpdatePane(paneID, func(p *state.PaneState) {
				resumeFromWaiting(p, now)
			})
		}
		return
	}

	resolvedCwd := ev.Cwd
	if len(ev.WorkspacePaths) > 1 && env.Tmux != nil {
		panePath := env.Tmux.PaneCurrentPath(ctx, paneID)
		resolvedCwd = state.ResolveWorkspaceCwd(panePath, ev.Cwd, ev.WorkspacePaths)
	}

	// Record the repository for other machines when telepane is set up. The probe runs
	// before taking the pane lock, and only when the cwd changed or a turn/session starts
	// (hooks run on every tool call).
	var repoID *gitinfo.RepoIdentity
	repoCwd := ""
	shouldRecordRepo := env.RecordRepo
	if shouldRecordRepo == nil {
		shouldRecordRepo = func() bool { return remote.Available(env.Getenv) }
	}
	if ev.Kind != adapter.EventSubagentStart && ev.Kind != adapter.EventSubagentStop && shouldRecordRepo() {
		prev, _ := env.Store.ReadPane(paneID)
		repoCwd = resolvedCwd
		if repoCwd == "" && prev != nil {
			repoCwd = prev.Cwd
		}
		starts := ev.Kind == adapter.EventSessionStart || ev.Kind == adapter.EventUserPromptSubmit
		if repoCwd != "" && (prev == nil || prev.RepoCwd != repoCwd || starts) {
			probe := env.ProbeRepo
			if probe == nil {
				probe = gitinfo.ProbeRepo
			}
			id := probe(ctx, repoCwd)
			repoID = &id
		}
	}

	var notifyTitle, notifyBody, notifyKey string
	// shouldNotify wraps notify.ShouldNotify and remembers a stable dedup key for telepane.
	shouldNotify := func(cfg notify.Config, p *state.PaneState, eventKey, fp string, now int64) bool {
		if !notify.ShouldNotify(cfg, p, eventKey, fp, now) {
			return false
		}
		notifyKey = eventKey + ":" + fp
		return true
	}
	updated, err := env.Store.UpdatePane(paneID, func(p *state.PaneState) {
		if ev.Kind != adapter.EventSubagentStart && ev.Kind != adapter.EventSubagentStop {
			updateMeta(p, ev, resolvedCwd, claudeCfgDir, codexHome)
			if repoID != nil {
				p.RepoKey = repoID.GroupKey
				p.RepoName = repoID.GroupName
				p.Branch = repoID.Branch
				p.IsWorktree = repoID.IsWorktree
				p.RepoCwd = repoCwd
			}
		} else {
			if p.Agent == state.AgentUnknown && ev.Agent != state.AgentUnknown {
				p.Agent = ev.Agent
			}
			if p.SessionID == "" && ev.SessionID != "" {
				p.SessionID = ev.SessionID
			}
			if p.TranscriptPath == "" && ev.TranscriptPath != "" {
				p.TranscriptPath = ev.TranscriptPath
			}
			if p.ClaudeConfigDir == "" && claudeCfgDir != "" {
				p.ClaudeConfigDir = claudeCfgDir
			}
		}

		switch ev.Kind {
		case adapter.EventSessionStart:
			if p.Status == "" {
				p.Status = state.StatusIdle
			}
			p.Attention = false
			p.WaitReason = ""
			if ev.Source == "startup" || ev.Source == "clear" {
				p.Status = state.StatusIdle
				p.ParentRunning = false
				p.Subagents = nil
				p.Prompt = ""
				p.PromptSource = ""
				p.LatestResponse = ""
				p.StartedAt = 0
				p.BgCmd = ""
				_ = env.Store.ClearActivity(paneID)
			}

		case adapter.EventUserPromptSubmit:
			p.ParentRunning = true
			p.Status = state.StatusRunning
			p.Attention = false
			p.WaitReason = ""
			if p.StartedAt == 0 {
				p.StartedAt = now
			}
			if ev.FromSubagent {
				// The parent resumed the same task. Keep its preview and activity.
				return
			}
			p.LatestResponse = ""
			p.NotificationRunID = fmt.Sprintf("%d", now)
			if strings.TrimSpace(ev.Prompt) != "" {
				p.Prompt = compactText(ev.Prompt)
				p.PromptSource = "user"
			}
			_ = env.Store.AppendActivity(paneID, state.ActivityEntry{
				Timestamp: now,
				TaskReset: true,
			})

		case adapter.EventNotification:
			if ev.MetaOnly {
				return
			}
			p.Status = state.StatusWaiting
			p.Attention = true
			p.WaitReason = ev.WaitReason
			fp := ev.WaitReason
			if shouldNotify(notifyCfg, p, "notification", fp, now) {
				notifyTitle = notificationTitle(p, "Needs attention")
				notifyBody = FormatWaitReason(ev.WaitReason)
			}

		case adapter.EventStop:
			p.ParentRunning = false
			p.Attention = false
			p.WaitReason = ""
			msg := strings.TrimSpace(ev.LastMessage)
			if msg != "" {
				p.LatestResponse = msg
				p.Prompt = compactText(msg)
				p.PromptSource = "response"
			} else if p.PromptSource == "response" {
				// Don't leak previous turn's reply after a canceled/interrupted turn.
				p.Prompt = ""
				p.PromptSource = ""
				p.LatestResponse = ""
			}
			if len(p.Subagents) > 0 {
				// Background subagents are still working; keep pane marked running.
				p.Status = state.StatusRunning
				if p.StartedAt == 0 {
					p.StartedAt = now
				}
				return
			}
			p.Status = state.StatusIdle
			p.StartedAt = 0
			if p.PendingWorktreeRemove {
				p.Worktree = nil
				p.PendingWorktreeRemove = false
			}
			fp := p.SessionID + ":" + p.NotificationRunID
			if shouldNotify(notifyCfg, p, "stop", fp, now) {
				notifyTitle = notificationTitle(p, "Finished")
				if msg != "" {
					notifyBody = truncateRunes(compactText(msg), 120)
				} else {
					notifyBody = "Agent turn complete"
				}
			}

		case adapter.EventStopFailure:
			p.ParentRunning = false
			p.Status = state.StatusError
			p.Attention = true
			p.StartedAt = 0
			p.Subagents = nil
			p.WaitReason = ev.Error
			if p.WaitReason == "" {
				p.WaitReason = "error"
			}
			if shouldNotify(notifyCfg, p, "stop_failure", p.WaitReason, now) {
				notifyTitle = notificationTitle(p, "Error")
				notifyBody = p.WaitReason
			}

		case adapter.EventPermissionDenied:
			p.Status = state.StatusWaiting
			p.Attention = true
			p.WaitReason = "permission_denied"
			if shouldNotify(notifyCfg, p, "permission_denied", "permission_denied", now) {
				notifyTitle = notificationTitle(p, "Permission denied")
				notifyBody = "Tool call denied"
			}

		case adapter.EventCwdChanged:
			// updateMeta already updated Cwd and Worktree.
			resumeFromWaiting(p, now)

		case adapter.EventSubagentStart:
			resumeFromWaiting(p, now)
			if ev.AgentType != "" || ev.AgentID != "" {
				upsertSubagent(p, ev.AgentID, ev.AgentType, now, true)
			}

		case adapter.EventSubagentStop:
			if len(p.Subagents) > 0 {
				next := p.Subagents[:0]
				removed := false
				for _, sa := range p.Subagents {
					if !removed && ((ev.AgentID != "" && sa.ID == ev.AgentID) || (ev.AgentID == "" && sa.Type == ev.AgentType)) {
						removed = true
						continue
					}
					next = append(next, sa)
				}
				p.Subagents = next
			}
			if len(p.Subagents) == 0 {
				if p.PendingWorktreeRemove {
					p.Worktree = nil
					p.PendingWorktreeRemove = false
				}
				if !p.ParentRunning && p.Status == state.StatusRunning {
					p.Status = state.StatusIdle
					p.StartedAt = 0
				}
			}

		case adapter.EventTaskCreated:
			resumeFromWaiting(p, now)

		case adapter.EventTaskCompleted:
			resumeFromWaiting(p, now)
			fp := ev.TaskID + ":" + ev.TaskSubject
			if shouldNotify(notifyCfg, p, "task_completed", fp, now) {
				notifyTitle = notificationTitle(p, "Task completed")
				if ev.TaskSubject != "" {
					notifyBody = ev.TaskSubject
				} else {
					notifyBody = "Task completed"
				}
			}

		case adapter.EventElicitationResult:
			resumeFromWaiting(p, now)

		case adapter.EventTeammateIdle:
			if p.Status == state.StatusRunning {
				p.Status = state.StatusIdle
			}

		case adapter.EventWorktreeRemove:
			resumeFromWaiting(p, now)
			if len(p.Subagents) > 0 {
				p.PendingWorktreeRemove = true
			} else {
				p.Worktree = nil
			}
		}
	})

	if err == nil && updated != nil && notifyTitle != "" {
		if sender := resolveNotifier(); sender != nil {
			if es, ok := sender.(notify.EventSender); ok {
				_ = es.SendEvent(ctx, notify.Message{Title: notifyTitle, Body: notifyBody, Pane: paneID, Key: notifyKey})
			} else {
				_ = sender.Send(ctx, notifyTitle, notifyBody)
			}
		}
	}
}

func needsWaitingClear(p *state.PaneState) bool {
	if p == nil {
		return false
	}
	return p.Status == state.StatusWaiting || (p.Status == state.StatusRunning && (p.Attention || p.WaitReason != ""))
}

// resumeFromWaiting clears a pending approval/input wait state when subsequent
// in-turn agent activity proves the prompt was resolved and execution resumed.
func resumeFromWaiting(p *state.PaneState, now int64) {
	if p.Status == state.StatusWaiting {
		p.Status = state.StatusRunning
		p.Attention = false
		p.WaitReason = ""
		if p.StartedAt == 0 {
			p.StartedAt = now
		}
		return
	}
	if p.Status == state.StatusRunning && (p.Attention || p.WaitReason != "") {
		p.Attention = false
		p.WaitReason = ""
	}
}

func upsertSubagent(p *state.PaneState, id, agentType string, now int64, resetStart bool) {
	if agentType == "" {
		agentType = "subagent"
	}
	found := false
	for i := range p.Subagents {
		if id != "" && p.Subagents[i].ID == id {
			if (p.Subagents[i].Type == "" || p.Subagents[i].Type == "subagent") && agentType != "subagent" {
				p.Subagents[i].Type = agentType
			}
			if resetStart || p.Subagents[i].StartedAt == 0 {
				p.Subagents[i].StartedAt = now
			}
			found = true
			break
		}
	}
	if !found {
		p.Subagents = append(p.Subagents, state.Subagent{
			ID:        id,
			Type:      agentType,
			StartedAt: now,
		})
	}
	if p.Status == "" || p.Status == state.StatusIdle || p.Status == state.StatusBackground {
		p.Status = state.StatusRunning
	}
	if p.StartedAt == 0 {
		p.StartedAt = now
	}
}

func updateMeta(p *state.PaneState, ev *adapter.AgentEvent, resolvedCwd, claudeCfgDir, codexHome string) {
	if ev.Agent != state.AgentUnknown {
		p.Agent = ev.Agent
	}
	if resolvedCwd != "" {
		p.Cwd = resolvedCwd
	}
	if len(ev.WorkspacePaths) > 0 {
		p.WorkspacePaths = append([]string(nil), ev.WorkspacePaths...)
	}
	if ev.PermissionMode != state.PermDefault {
		p.PermissionMode = ev.PermissionMode
	}
	if ev.SessionID != "" {
		p.SessionID = ev.SessionID
	}
	if ev.TranscriptPath != "" {
		p.TranscriptPath = ev.TranscriptPath
	}
	if ev.Worktree != nil {
		p.Worktree = ev.Worktree
	}
	if claudeCfgDir != "" {
		p.ClaudeConfigDir = claudeCfgDir
	}
	if codexHome != "" {
		p.CodexHome = codexHome
	}
}

func notificationTitle(p *state.PaneState, suffix string) string {
	project := filepath.Base(p.Cwd)
	if project == "" || project == "." || project == "/" {
		project = p.Agent.Label()
	}
	return fmt.Sprintf("%s (%s) — %s", project, p.Agent.Label(), suffix)
}

// FormatWaitReason turns hook wait_reason tokens into user-friendly labels.
func FormatWaitReason(reason string) string {
	switch reason {
	case "permission_prompt", "permission":
		return "Approval needed"
	case "elicitation_dialog", "input":
		return "Input needed"
	case "permission_denied":
		return "Permission denied"
	case "idle_prompt":
		return "Waiting for input"
	default:
		return strings.ReplaceAll(reason, "_", " ")
	}
}

func compactText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
