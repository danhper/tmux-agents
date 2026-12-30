package adapter

import (
	"strings"

	"github.com/danhper/tmux-agents/internal/state"
)

// Claude parses Claude Code hook payloads.
type Claude struct{}

func (Claude) Agent() state.AgentType { return state.AgentClaude }

func (Claude) Registrations() []HookRegistration {
	return []HookRegistration{
		{Trigger: "SessionStart", Kind: EventSessionStart},
		{Trigger: "SessionEnd", Kind: EventSessionEnd},
		{Trigger: "UserPromptSubmit", Kind: EventUserPromptSubmit},
		{Trigger: "Notification", Kind: EventNotification},
		{Trigger: "Stop", Kind: EventStop},
		{Trigger: "StopFailure", Kind: EventStopFailure},
		{Trigger: "PermissionDenied", Kind: EventPermissionDenied},
		{Trigger: "CwdChanged", Kind: EventCwdChanged},
		{Trigger: "SubagentStart", Kind: EventSubagentStart},
		{Trigger: "SubagentStop", Kind: EventSubagentStop},
		{Trigger: "PostToolUse", Kind: EventActivityLog},
		{Trigger: "PostToolUseFailure", Kind: EventToolFailure},
		{Trigger: "ElicitationResult", Kind: EventElicitationResult},
		{Trigger: "TaskCreated", Kind: EventTaskCreated},
		{Trigger: "TaskCompleted", Kind: EventTaskCompleted},
		{Trigger: "TeammateIdle", Kind: EventTeammateIdle},
	}
}

func parseWorktree(input map[string]any) *state.WorktreeMeta {
	obj := jsonMapField(input, "worktree")
	if obj == nil {
		return nil
	}
	wt := &state.WorktreeMeta{
		Name:            jsonStr(obj, "name"),
		Path:            jsonStr(obj, "path"),
		Branch:          jsonStr(obj, "branch"),
		OriginalRepoDir: jsonStr(obj, "originalRepoDir"),
	}
	if wt.Name == "" && wt.Path == "" && wt.Branch == "" && wt.OriginalRepoDir == "" {
		return nil
	}
	return wt
}

func (Claude) Parse(eventName string, input map[string]any) *AgentEvent {
	base := AgentEvent{
		Agent:          state.AgentClaude,
		Cwd:            jsonStr(input, "cwd"),
		PermissionMode: state.NormalizePermissionMode(jsonStr(input, "permission_mode")),
		SessionID:      jsonStr(input, "session_id"),
		TranscriptPath: jsonStr(input, "transcript_path"),
		AgentID:        jsonStr(input, "agent_id"),
		Worktree:       parseWorktree(input),
	}

	switch EventKind(eventName) {
	case EventSessionStart:
		base.Kind = EventSessionStart
		base.Source = jsonStr(input, "source")
		return &base
	case EventSessionEnd:
		return &AgentEvent{
			Kind:      EventSessionEnd,
			Agent:     state.AgentClaude,
			SessionID: base.SessionID,
			EndReason: jsonStr(input, "end_reason"),
		}
	case EventUserPromptSubmit:
		base.Kind = EventUserPromptSubmit
		base.Prompt = jsonStr(input, "prompt")
		// Claude delivers subagent hand-backs through UserPromptSubmit.
		if rest, ok := strings.CutPrefix(strings.TrimSpace(base.Prompt), "<agent-message"); ok {
			base.FromSubagent = strings.HasPrefix(strings.TrimSpace(rest), "from=")
		}
		return &base
	case EventNotification:
		waitReason := jsonStr(input, "notification_type")
		base.Kind = EventNotification
		base.WaitReason = waitReason
		base.MetaOnly = waitReason == "idle_prompt"
		return &base
	case EventStop:
		base.Kind = EventStop
		base.LastMessage = jsonStr(input, "last_assistant_message")
		return &base
	case EventStopFailure:
		errMsg := firstNonEmpty(
			jsonStr(input, "error_type"),
			jsonStr(input, "error"),
			jsonStr(input, "error_message"),
			jsonStr(input, "error_details"),
		)
		base.Kind = EventStopFailure
		base.Error = errMsg
		return &base
	case EventPermissionDenied:
		base.Kind = EventPermissionDenied
		return &base
	case EventCwdChanged:
		base.Kind = EventCwdChanged
		return &base
	case EventSubagentStart:
		agentType := jsonStr(input, "agent_type")
		agentID := jsonStr(input, "agent_id")
		if agentType == "" && agentID == "" {
			return nil
		}
		return &AgentEvent{
			Kind:           EventSubagentStart,
			Agent:          state.AgentClaude,
			SessionID:      base.SessionID,
			TranscriptPath: base.TranscriptPath,
			AgentType:      agentType,
			AgentID:        agentID,
		}
	case EventSubagentStop:
		agentType := jsonStr(input, "agent_type")
		agentID := jsonStr(input, "agent_id")
		if agentType == "" && agentID == "" {
			return nil
		}
		return &AgentEvent{
			Kind:           EventSubagentStop,
			Agent:          state.AgentClaude,
			SessionID:      base.SessionID,
			TranscriptPath: base.TranscriptPath,
			AgentType:      agentType,
			AgentID:        agentID,
			LastMessage:    jsonStr(input, "last_assistant_message"),
		}
	case EventActivityLog:
		toolName := jsonStr(input, "tool_name")
		if toolName == "" {
			return nil
		}
		return &AgentEvent{
			Kind:         EventActivityLog,
			Agent:        state.AgentClaude,
			SessionID:    base.SessionID,
			ToolName:     toolName,
			ToolInput:    jsonMapField(input, "tool_input"),
			ToolResponse: jsonAnyField(input, "tool_response"),
		}
	case EventToolFailure:
		toolName := jsonStr(input, "tool_name")
		errMsg := firstNonEmpty(
			jsonStr(input, "error"),
			jsonStr(input, "error_message"),
			jsonStr(input, "error_details"),
		)
		var resp any
		if errMsg != "" {
			resp = map[string]any{"error": errMsg}
		}
		return &AgentEvent{
			Kind:         EventToolFailure,
			Agent:        state.AgentClaude,
			Cwd:          base.Cwd,
			SessionID:    base.SessionID,
			ToolName:     toolName,
			ToolInput:    jsonMapField(input, "tool_input"),
			ToolResponse: resp,
			Error:        errMsg,
			IsInterrupt:  jsonBool(input, "is_interrupt"),
		}
	case EventElicitationResult:
		base.Kind = EventElicitationResult
		return &base
	case EventTaskCreated:
		return &AgentEvent{
			Kind:        EventTaskCreated,
			Agent:       state.AgentClaude,
			TaskID:      jsonStr(input, "task_id"),
			TaskSubject: jsonStr(input, "task_subject"),
		}
	case EventTaskCompleted:
		return &AgentEvent{
			Kind:        EventTaskCompleted,
			Agent:       state.AgentClaude,
			TaskID:      jsonStr(input, "task_id"),
			TaskSubject: jsonStr(input, "task_subject"),
		}
	case EventTeammateIdle:
		base.Kind = EventTeammateIdle
		return &base
	case EventWorktreeRemove:
		base.Kind = EventWorktreeRemove
		return &base
	default:
		return nil
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
