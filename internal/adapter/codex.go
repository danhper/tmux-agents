package adapter

import "github.com/danhper/tmux-agents/internal/state"

// Codex parses Codex CLI hook payloads.
type Codex struct{}

func (Codex) Agent() state.AgentType { return state.AgentCodex }

func (Codex) Registrations() []HookRegistration {
	return []HookRegistration{
		{Trigger: "SessionStart", Matcher: "startup|resume", Kind: EventSessionStart},
		{Trigger: "UserPromptSubmit", Kind: EventUserPromptSubmit},
		{Trigger: "Stop", Kind: EventStop},
		{Trigger: "PostToolUse", Kind: EventActivityLog},
	}
}

func (Codex) Parse(eventName string, input map[string]any) *AgentEvent {
	base := AgentEvent{
		Agent:          state.AgentCodex,
		Cwd:            jsonStr(input, "cwd"),
		PermissionMode: state.NormalizePermissionMode(jsonStr(input, "permission_mode")),
		SessionID:      jsonStr(input, "session_id"),
	}

	switch EventKind(eventName) {
	case EventSessionStart:
		base.Kind = EventSessionStart
		base.Source = jsonStr(input, "source")
		return &base
	case EventUserPromptSubmit:
		base.Kind = EventUserPromptSubmit
		base.Prompt = jsonStr(input, "prompt")
		return &base
	case EventStop:
		base.Kind = EventStop
		base.LastMessage = jsonStr(input, "last_assistant_message")
		base.Response = `{"continue":true}`
		return &base
	case EventActivityLog:
		toolName := jsonStr(input, "tool_name")
		if toolName == "" {
			return nil
		}
		return &AgentEvent{
			Kind:         EventActivityLog,
			Agent:        state.AgentCodex,
			SessionID:    jsonStr(input, "session_id"),
			ToolName:     toolName,
			ToolInput:    jsonMapField(input, "tool_input"),
			ToolResponse: jsonAnyField(input, "tool_response"),
		}
	default:
		return nil
	}
}
