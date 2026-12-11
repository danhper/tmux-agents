package adapter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/danhper/tmux-agents/internal/state"
)

func TestAllRegistrationsParseWithoutDrift(t *testing.T) {
	adapters := []Adapter{Claude{}, Codex{}, Cursor{}, Agy{}}
	for _, a := range adapters {
		for _, reg := range a.Registrations() {
			input := map[string]any{
				"cwd":        "/work/repo",
				"session_id": "s-1",
				"tool_name":  "Bash",
				"toolName":   "run_command",
				"agent_type": "research",
			}
			ev := a.Parse(string(reg.Kind), input)
			if ev == nil {
				t.Errorf("%s failed to parse registered kind %q", a.Agent(), reg.Kind)
			}
		}
	}
}

func TestAgySubagentMCPAndTranscriptTail(t *testing.T) {
	a := Agy{}
	// Subagent lifecycle event dropped.
	ev := a.Parse("stop", map[string]any{
		"rootConversationId": "root-1",
		"conversationId":     "child-2",
	})
	if ev != nil {
		t.Fatalf("expected subagent stop dropped, got %+v", ev)
	}
	// Subagent tool call kept with FromSubagent=true and MCP tool normalized.
	ev = a.Parse("activity-log", map[string]any{
		"rootConversationId": "root-1",
		"conversationId":     "child-2",
		"toolName":           "call_mcp_tool",
		"toolInput": map[string]any{
			"ServerName": "linear",
			"ToolName":   "get_issue",
		},
	})
	if ev == nil || !ev.FromSubagent || ev.ToolName != "mcp__linear__get_issue" {
		t.Fatalf("unexpected subagent MCP activity: %+v", ev)
	}

	// Transcript tail stops at USER_INPUT so interrupted turn never leaks old reply.
	dir := t.TempDir()
	tx := filepath.Join(dir, "transcript.jsonl")
	content := "{\"type\":\"PLANNER_RESPONSE\",\"content\":\"old reply\"}\n{\"type\":\"USER_INPUT\",\"content\":\"new prompt\"}\n"
	if err := os.WriteFile(tx, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	ev = a.Parse("stop", map[string]any{
		"rootConversationId": "root-1",
		"conversationId":     "root-1",
		"transcriptPath":     tx,
	})
	if ev == nil || ev.LastMessage != "" {
		t.Fatalf("expected empty LastMessage after USER_INPUT boundary, got %+v", ev)
	}
	if err := os.WriteFile(tx, []byte(content+"{\"type\":\"PLANNER_RESPONSE\",\"content\":\"fresh reply\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ev = a.Parse("stop", map[string]any{
		"rootConversationId": "root-1",
		"conversationId":     "root-1",
		"transcriptPath":     tx,
		"cwd":                "/work/default-proj",
		"workspacePaths":     []any{"/work/default-proj", "/work/tmux-agents"},
	})
	if ev == nil || ev.LastMessage != "fresh reply" {
		t.Fatalf("expected fresh reply, got %+v", ev)
	}
	if len(ev.WorkspacePaths) != 2 || ev.WorkspacePaths[1] != "/work/tmux-agents" {
		t.Fatalf("expected workspacePaths preserved, got %+v", ev.WorkspacePaths)
	}
}

func TestCursorReplayAndOpenCodeNormalization(t *testing.T) {
	if !IsCursorPayload(map[string]any{"cursor_version": "2026.08.25"}) {
		t.Fatal("expected IsCursorPayload true")
	}
	ev := (Cursor{}).Parse("activity-log", map[string]any{
		"tool_name":       "Shell",
		"tool_input":      map[string]any{"command": "go test ./..."},
		"tool_output":     `{"exitCode":0}`,
		"workspace_roots": []any{"/repo"},
	})
	if ev == nil || ev.ToolName != "Bash" || ev.Agent != state.AgentCursor {
		t.Fatalf("unexpected cursor event: %+v", ev)
	}

	oc := (OpenCode{}).Parse("activity-log", map[string]any{
		"tool_name":  "edit",
		"tool_input": map[string]any{"path": "/repo/main.go"},
	})
	if oc == nil || oc.ToolName != "Edit" || oc.ToolInput["file_path"] != "/repo/main.go" {
		t.Fatalf("unexpected opencode event: %+v", oc)
	}
}
