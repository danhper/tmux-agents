package adapter

import "github.com/danhper/tmux-agents/internal/state"

// OpenCode parses hook payloads sent by the bundled OpenCode 2.5+ TUI plugin.
type OpenCode struct{}

func (OpenCode) Agent() state.AgentType { return state.AgentOpenCode }

func (OpenCode) Registrations() []HookRegistration { return nil }

func normalizeOpenCodeToolName(raw string) string {
	switch raw {
	case "bash", "shell":
		return "Bash"
	case "read":
		return "Read"
	case "write":
		return "Write"
	case "edit", "multiedit":
		return "Edit"
	case "glob":
		return "Glob"
	case "grep":
		return "Grep"
	case "webfetch":
		return "WebFetch"
	case "websearch":
		return "WebSearch"
	case "task", "subagent":
		return "Agent"
	case "skill":
		return "Skill"
	case "lsp":
		return "Lsp"
	case "todowrite":
		return "TodoWrite"
	default:
		return raw
	}
}

func normalizeOpenCodeInput(toolName string, input map[string]any) map[string]any {
	m := cloneMap(input)
	switch toolName {
	case "Read", "Write", "Edit":
		copyKeys(m, [][2]string{{"filePath", "file_path"}, {"path", "file_path"}})
	}
	return m
}

func (OpenCode) Parse(eventName string, input map[string]any) *AgentEvent {
	base := AgentEvent{
		Agent:     state.AgentOpenCode,
		Cwd:       jsonStr(input, "cwd"),
		SessionID: jsonStr(input, "session_id"),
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
	case EventNotification:
		base.Kind = EventNotification
		base.WaitReason = jsonStr(input, "wait_reason")
		return &base
	case EventStop:
		base.Kind = EventStop
		base.LastMessage = jsonStr(input, "last_message")
		return &base
	case EventStopFailure:
		base.Kind = EventStopFailure
		base.Error = jsonStr(input, "error")
		return &base
	case EventActivityLog:
		rawName := jsonStr(input, "tool_name")
		if rawName == "" {
			return nil
		}
		toolName := normalizeOpenCodeToolName(rawName)
		return &AgentEvent{
			Kind:         EventActivityLog,
			Agent:        state.AgentOpenCode,
			SessionID:    jsonStr(input, "session_id"),
			ToolName:     toolName,
			ToolInput:    normalizeOpenCodeInput(toolName, jsonMapField(input, "tool_input")),
			ToolResponse: jsonAnyField(input, "tool_response"),
		}
	default:
		return nil
	}
}
