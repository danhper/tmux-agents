package adapter

import (
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/danhper/tmux-agents/internal/state"
)

var agyConvIDRe = regexp.MustCompile(`"conversationId"\s*:\s*"([^"]+)"`)

const agyTranscriptTailBytes = 256 * 1024

// AgyHookGroupName is the top-level hook group name written into ~/.gemini/config/hooks.json.
const AgyHookGroupName = "tmux-agents"

// Agy parses Antigravity CLI (`agy`) hook payloads.
type Agy struct{}

func (Agy) Agent() state.AgentType { return state.AgentAgy }

func (Agy) Registrations() []HookRegistration {
	return []HookRegistration{
		{Trigger: "SessionStart", Kind: EventSessionStart},
		{Trigger: "PreInvocation", Kind: EventUserPromptSubmit},
		{Trigger: "Stop", Kind: EventStop},
		{Trigger: "PostToolUse", Matcher: "*", Kind: EventActivityLog},
	}
}

// IsAgyFlatTrigger reports whether an agy trigger uses a flat handler list (not matcher-wrapped).
func IsAgyFlatTrigger(trigger string) bool {
	return trigger != "PreToolUse" && trigger != "PostToolUse"
}

func agyCwd(input map[string]any) string {
	if cwd := jsonStr(input, "cwd"); cwd != "" {
		return cwd
	}
	if paths := jsonStrSlice(input, "workspacePaths"); len(paths) > 0 {
		return paths[0]
	}
	return ""
}

func agySessionID(input map[string]any) string {
	return firstNonEmpty(jsonStr(input, "rootConversationId"), jsonStr(input, "conversationId"))
}

func agyIsSubagent(input map[string]any) bool {
	root := jsonStr(input, "rootConversationId")
	conv := jsonStr(input, "conversationId")
	return root != "" && conv != "" && root != conv
}

func normalizeAgyToolName(raw string, args map[string]any) string {
	if raw == "call_mcp_tool" {
		server := jsonStr(args, "ServerName")
		tool := jsonStr(args, "ToolName")
		if server != "" && tool != "" {
			return "mcp__" + server + "__" + tool
		}
		return raw
	}
	switch raw {
	case "run_command":
		return "Bash"
	case "read_file", "view_file":
		return "Read"
	case "edit_file", "replace_file_content", "multi_replace_file_content":
		return "Edit"
	case "write_file", "write_to_file":
		return "Write"
	case "grep_search":
		return "Grep"
	case "find_by_name":
		return "Glob"
	case "search_web":
		return "WebSearch"
	case "read_url_content":
		return "WebFetch"
	case "ask_question":
		return "AskUserQuestion"
	case "invoke_subagent":
		return "Agent"
	case "send_message":
		return "SendMessage"
	default:
		return raw
	}
}

func normalizeAgyToolInput(toolName string, input map[string]any) map[string]any {
	m := cloneMap(input)
	switch toolName {
	case "Bash":
		copyKeys(m, [][2]string{{"CommandLine", "command"}})
	case "Read", "Edit", "Write":
		copyKeys(m, [][2]string{
			{"Path", "file_path"},
			{"AbsolutePath", "file_path"},
			{"TargetFile", "file_path"},
		})
	case "Grep":
		copyKeys(m, [][2]string{{"Query", "pattern"}, {"Pattern", "pattern"}})
	case "Glob":
		copyKeys(m, [][2]string{{"Pattern", "pattern"}})
	case "WebSearch":
		copyKeys(m, [][2]string{{"Query", "query"}})
	case "WebFetch":
		copyKeys(m, [][2]string{{"Url", "url"}})
	case "Agent":
		copyKeys(m, [][2]string{{"Role", "description"}, {"TypeName", "description"}})
	case "SendMessage":
		copyKeys(m, [][2]string{{"Recipient", "to"}})
	}
	return m
}

func (Agy) Parse(eventName string, input map[string]any) *AgentEvent {
	kind := EventKind(eventName)
	subagent := agyIsSubagent(input)
	convID := jsonStr(input, "conversationId")

	if subagent && kind != EventActivityLog {
		switch kind {
		case EventSessionStart, EventUserPromptSubmit:
			return &AgentEvent{
				Kind:      EventSubagentStart,
				Agent:     state.AgentAgy,
				SessionID: agySessionID(input),
				AgentID:   convID,
				AgentType: "subagent",
			}
		case EventStop:
			return &AgentEvent{
				Kind:      EventSubagentStop,
				Agent:     state.AgentAgy,
				SessionID: agySessionID(input),
				AgentID:   convID,
				AgentType: "subagent",
			}
		default:
			return nil
		}
	}

	base := AgentEvent{
		Agent:          state.AgentAgy,
		Cwd:            agyCwd(input),
		WorkspacePaths: jsonStrSlice(input, "workspacePaths"),
		SessionID:      agySessionID(input),
	}

	switch kind {
	case EventSessionStart:
		base.Kind = EventSessionStart
		return &base
	case EventUserPromptSubmit:
		if n, ok := jsonInt64(input, "invocationNum"); ok && n > 0 {
			return nil
		}
		base.Kind = EventUserPromptSubmit
		base.Prompt = jsonStr(input, "lastUserInput")
		return &base
	case EventStop:
		reason := jsonStr(input, "terminationReason")
		if reason == "ERROR" {
			errMsg := jsonStr(input, "error")
			if errMsg == "" {
				errMsg = "error"
			}
			base.Kind = EventStopFailure
			base.Error = errMsg
			return &base
		}
		var lastMsg string
		if reason != "USER_CANCELED" {
			lastMsg = readAgyLastResponse(jsonStr(input, "transcriptPath"))
		}
		base.Kind = EventStop
		base.LastMessage = lastMsg
		return &base
	case EventActivityLog:
		call := jsonMapField(input, "toolCall")
		rawName := firstNonEmpty(jsonStr(call, "name"), jsonStr(input, "toolName"), jsonStr(input, "tool_name"))
		if rawName == "" {
			return nil
		}
		rawArgs := jsonMapField(call, "args")
		if rawArgs == nil {
			rawArgs = jsonMapField(input, "toolInput")
		}
		if rawArgs == nil {
			rawArgs = jsonMapField(input, "tool_input")
		}
		toolName := normalizeAgyToolName(rawName, rawArgs)
		resp := map[string]any{}
		if res := firstNonNil(jsonAnyField(input, "result"), jsonAnyField(input, "toolResponse"), jsonAnyField(input, "tool_response")); res != nil {
			resp["result"] = res
		}
		if errMsg := jsonStr(input, "error"); errMsg != "" {
			resp["error"] = errMsg
		}
		ev := &AgentEvent{
			Kind:         EventActivityLog,
			Agent:        state.AgentAgy,
			SessionID:    agySessionID(input),
			ToolName:     toolName,
			ToolInput:    normalizeAgyToolInput(toolName, rawArgs),
			ToolResponse: resp,
			FromSubagent: subagent,
		}
		if subagent {
			ev.AgentID = convID
			ev.AgentType = "subagent"
		} else if rawName == "invoke_subagent" {
			if spawnedID := extractAgySpawnedConvID(resp["result"]); spawnedID != "" {
				ev.AgentID = spawnedID
				ev.AgentType = firstNonEmpty(jsonStr(rawArgs, "Role"), jsonStr(rawArgs, "TypeName"), "subagent")
			}
		}
		return ev
	default:
		return nil
	}
}

func extractAgySpawnedConvID(result any) string {
	switch v := result.(type) {
	case string:
		if m := agyConvIDRe.FindStringSubmatch(v); len(m) == 2 {
			return m[1]
		}
	case map[string]any:
		if id := jsonStr(v, "conversationId"); id != "" {
			return id
		}
	}
	return ""
}

func firstNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil {
			return v
		}
	}
	return nil
}

func readAgyLastResponse(transcriptPath string) string {
	if transcriptPath == "" {
		return ""
	}
	f, err := os.Open(transcriptPath)
	if err != nil {
		return ""
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return ""
	}
	start := info.Size() - agyTranscriptTailBytes
	if start < 0 {
		start = 0
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return ""
	}
	return lastAgyResponseIn(string(data))
}

// lastAgyResponseIn scans backward for the last PLANNER_RESPONSE before a USER_INPUT boundary
// so a canceled or interrupted turn never leaks the previous turn's reply.
func lastAgyResponseIn(jsonl string) string {
	lines := strings.Split(jsonl, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		var step map[string]any
		if json.Unmarshal([]byte(line), &step) != nil {
			continue
		}
		stepType := jsonStr(step, "type")
		if stepType == "USER_INPUT" {
			return ""
		}
		if stepType == "PLANNER_RESPONSE" {
			if content := jsonStr(step, "content"); content != "" {
				return content
			}
		}
	}
	return ""
}
