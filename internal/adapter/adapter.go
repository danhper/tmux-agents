package adapter

import (
	"encoding/json"
	"strings"

	"github.com/danhper/tmux-agents/internal/state"
)

// EventKind identifies a normalized lifecycle or activity hook event.
type EventKind string

const (
	EventSessionStart      EventKind = "session-start"
	EventSessionEnd        EventKind = "session-end"
	EventUserPromptSubmit  EventKind = "user-prompt-submit"
	EventNotification      EventKind = "notification"
	EventStop              EventKind = "stop"
	EventStopFailure       EventKind = "stop-failure"
	EventPermissionDenied  EventKind = "permission-denied"
	EventCwdChanged        EventKind = "cwd-changed"
	EventSubagentStart     EventKind = "subagent-start"
	EventSubagentStop      EventKind = "subagent-stop"
	EventActivityLog       EventKind = "activity-log"
	EventToolFailure       EventKind = "tool-failure"
	EventElicitationResult EventKind = "elicitation-result"
	EventTaskCreated       EventKind = "task-created"
	EventTaskCompleted     EventKind = "task-completed"
	EventTeammateIdle      EventKind = "teammate-idle"
	EventWorktreeRemove    EventKind = "worktree-remove"
)

// HookRegistration binds an upstream agent hook trigger name to an internal EventKind.
type HookRegistration struct {
	Trigger string
	Matcher string // empty if none
	Kind    EventKind
}

// AgentEvent is the normalized internal representation consumed by hook handlers.
type AgentEvent struct {
	Kind           EventKind
	Agent          state.AgentType
	Cwd            string
	WorkspacePaths []string
	PermissionMode state.PermissionMode
	SessionID      string
	TranscriptPath string
	Source         string
	Prompt         string
	LastMessage    string
	Error          string
	WaitReason     string
	MetaOnly       bool
	Response       string // stdout payload required by upstream agent (e.g. Codex `{"continue":true}`)
	Worktree       *state.WorktreeMeta

	// Subagent / task fields
	AgentID      string
	AgentType    string
	EndReason    string
	TaskID       string
	TaskSubject  string
	FromSubagent bool

	// ActivityLog / ToolFailure fields
	ToolName     string
	ToolInput    map[string]any
	ToolResponse any
	IsInterrupt  bool
}

// Adapter parses an upstream agent's hook payload into an AgentEvent.
type Adapter interface {
	Agent() state.AgentType
	Registrations() []HookRegistration
	Parse(eventName string, input map[string]any) *AgentEvent
}

// Resolve returns the Adapter for the given agent identifier.
func Resolve(agent string) Adapter {
	switch state.ParseAgent(agent) {
	case state.AgentClaude:
		return Claude{}
	case state.AgentCodex:
		return Codex{}
	case state.AgentCursor:
		return Cursor{}
	case state.AgentOpenCode:
		return OpenCode{}
	case state.AgentAgy:
		return Agy{}
	default:
		return nil
	}
}

// IsCursorPayload returns true if input contains `cursor_version` (stamped by Cursor
// including when replaying Claude compatibility hooks).
func IsCursorPayload(input map[string]any) bool {
	if input == nil {
		return false
	}
	_, ok := input["cursor_version"]
	return ok
}

func jsonStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func jsonStrSlice(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	raw, ok := m[key].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func jsonBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	b, _ := v.(bool)
	return b
}

func jsonInt64(m map[string]any, key string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func jsonMapField(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	if obj, ok := v.(map[string]any); ok {
		return obj
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
		var parsed map[string]any
		if json.Unmarshal([]byte(s), &parsed) == nil {
			return parsed
		}
	}
	return nil
}

func jsonAnyField(m map[string]any, key string) any {
	if m == nil {
		return nil
	}
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
		var parsed any
		if json.Unmarshal([]byte(s), &parsed) == nil {
			return parsed
		}
	}
	return v
}

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return map[string]any{}
	}
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func copyKeys(dst map[string]any, pairs [][2]string) {
	for _, p := range pairs {
		srcKey, dstKey := p[0], p[1]
		if _, exists := dst[dstKey]; exists {
			continue
		}
		if val, ok := dst[srcKey]; ok && val != nil {
			dst[dstKey] = val
		}
	}
}
