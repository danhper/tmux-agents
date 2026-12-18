package adapter

import "github.com/danhper/tmux-agents/internal/state"

// Cursor parses Cursor CLI observation hook payloads.
type Cursor struct{}

func (Cursor) Agent() state.AgentType { return state.AgentCursor }

func (Cursor) Registrations() []HookRegistration {
	return []HookRegistration{
		{Trigger: "sessionStart", Kind: EventSessionStart},
		{Trigger: "sessionEnd", Kind: EventSessionEnd},
		{Trigger: "beforeSubmitPrompt", Kind: EventUserPromptSubmit},
		{Trigger: "stop", Kind: EventStop},
		{Trigger: "afterAgentResponse", Kind: EventStop},
		{Trigger: "postToolUse", Kind: EventActivityLog},
	}
}

func cursorWorkspaceCwd(input map[string]any) string {
	if roots := jsonStrSlice(input, "workspace_roots"); len(roots) > 0 {
		return roots[0]
	}
	return jsonStr(input, "cwd")
}

func cursorSessionID(input map[string]any) string {
	return firstNonEmpty(jsonStr(input, "session_id"), jsonStr(input, "conversation_id"))
}

func normalizeCursorToolName(raw string) string {
	switch raw {
	case "Shell":
		return "Bash"
	case "Task":
		return "Agent"
	case "StrReplace", "SearchReplace", "MultiEdit", "Edit":
		return "Edit"
	default:
		return raw
	}
}

func (Cursor) Parse(eventName string, input map[string]any) *AgentEvent {
	base := AgentEvent{
		Agent:          state.AgentCursor,
		Cwd:            cursorWorkspaceCwd(input),
		WorkspacePaths: jsonStrSlice(input, "workspace_roots"),
		SessionID:      cursorSessionID(input),
	}

	switch EventKind(eventName) {
	case EventSessionStart:
		base.Kind = EventSessionStart
		return &base
	case EventSessionEnd:
		return &AgentEvent{
			Kind:      EventSessionEnd,
			Agent:     state.AgentCursor,
			SessionID: base.SessionID,
			EndReason: jsonStr(input, "reason"),
		}
	case EventUserPromptSubmit:
		base.Kind = EventUserPromptSubmit
		base.Prompt = jsonStr(input, "prompt")
		return &base
	case EventStop:
		if jsonStr(input, "status") == "error" {
			base.Kind = EventStopFailure
			base.Error = "error"
			return &base
		}
		base.Kind = EventStop
		base.LastMessage = jsonStr(input, "text")
		return &base
	case EventActivityLog:
		rawName := jsonStr(input, "tool_name")
		if rawName == "" {
			return nil
		}
		resp := jsonAnyField(input, "tool_output")
		if resp == nil {
			resp = jsonAnyField(input, "tool_response")
		}
		return &AgentEvent{
			Kind:         EventActivityLog,
			Agent:        state.AgentCursor,
			SessionID:    cursorSessionID(input),
			ToolName:     normalizeCursorToolName(rawName),
			ToolInput:    jsonMapField(input, "tool_input"),
			ToolResponse: resp,
		}
	default:
		return nil
	}
}
