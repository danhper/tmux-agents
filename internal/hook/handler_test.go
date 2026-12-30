package hook

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danhper/tmux-agents/internal/notify"
	"github.com/danhper/tmux-agents/internal/proc"
	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
)

type fakeNotifier struct {
	sent []string
}

func (f *fakeNotifier) Send(_ context.Context, title, body string) error {
	f.sent = append(f.sent, title+": "+body)
	return nil
}

func TestClaudeLifecycleSubagentProtectionAndRCFilter(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notif := &fakeNotifier{}
	cfg := notify.ConfigFromOptions(map[string]string{
		"@sidebar_notifications":        "on",
		"@sidebar_notifications_events": "all",
	})
	now := int64(2000)

	run := func(envMap map[string]string, agent, ev, body string) string {
		var out bytes.Buffer
		err := Run(context.Background(), Env{
			Store:        store,
			Notifier:     notif,
			NotifyConfig: &cfg,
			Getenv:       func(k string) string { return envMap[k] },
			Now:          func() time.Time { return time.Unix(now, 0) },
			Stdin:        strings.NewReader(body),
			Stdout:       &out,
		}, agent, ev)
		if err != nil {
			t.Fatalf("Run(%s, %s): %v", agent, ev, err)
		}
		return out.String()
	}

	baseEnv := map[string]string{"TMUX_PANE": "%5", "CLAUDE_CONFIG_DIR": "/home/user/.claude.personal"}

	// Remote control bridge events must be dropped.
	rcEnv := map[string]string{"TMUX_PANE": "%5", "CLAUDE_CODE_ENVIRONMENT_KIND": "bridge"}
	run(rcEnv, "claude", "session-start", `{"cwd":"/repo","session_id":"rc-1"}`)
	if ps, _ := store.ReadPane("%5"); ps != nil {
		t.Fatalf("expected bridge event dropped, got %+v", ps)
	}

	// Cursor compatibility replay under claude must be dropped.
	run(baseEnv, "claude", "session-start", `{"cwd":"/repo","cursor_version":"2026.08.25"}`)
	if ps, _ := store.ReadPane("%5"); ps != nil {
		t.Fatalf("expected cursor replay dropped, got %+v", ps)
	}

	// Normal Claude prompt -> running + custom config dir saved.
	run(baseEnv, "claude", "user-prompt-submit", `{"cwd":"/repo","session_id":"s1","prompt":"fix bug","permission_mode":"plan"}`)
	ps, _ := store.ReadPane("%5")
	if ps == nil || ps.Status != state.StatusRunning || ps.ClaudeConfigDir != "/home/user/.claude.personal" || ps.PermissionMode != state.PermPlan {
		t.Fatalf("unexpected state after prompt: %+v", ps)
	}

	// Subagent starts -> session-end must NOT delete parent pane.
	run(baseEnv, "claude", "subagent-start", `{"agent_type":"research","agent_id":"abcd1234"}`)
	run(baseEnv, "claude", "session-end", `{"end_reason":"child"}`)
	ps, _ = store.ReadPane("%5")
	if ps == nil || len(ps.Subagents) != 1 {
		t.Fatalf("expected parent preserved while subagent active, got %+v", ps)
	}

	// A hand-back resumes the parent without starting a new user task.
	now++
	run(baseEnv, "claude", "user-prompt-submit", `{"session_id":"s1","prompt":"  <agent-message\nfrom=\"abcd1234\">[Subagent hand-back] Done</agent-message>"}`)
	ps, _ = store.ReadPane("%5")
	if ps == nil || ps.Status != state.StatusRunning || ps.Prompt != "fix bug" || ps.NotificationRunID != "2000" {
		t.Fatalf("unexpected state after hand-back: %+v", ps)
	}

	// Subagent stops, then parent Stop flips pane to idle, stores LatestResponse, and notifies.
	now += 10
	run(baseEnv, "claude", "subagent-stop", `{"agent_type":"research","agent_id":"abcd1234"}`)
	run(baseEnv, "claude", "stop", `{"cwd":"/repo","session_id":"s1","last_assistant_message":"All tests pass now."}`)
	ps, _ = store.ReadPane("%5")
	if ps.Status != state.StatusIdle || len(ps.Subagents) != 0 || ps.PromptSource != "response" || ps.LatestResponse != "All tests pass now." {
		t.Fatalf("unexpected state after stop: %+v", ps)
	}
	if len(notif.sent) != 1 {
		t.Fatalf("expected 1 desktop notification, got %v", notif.sent)
	}
}

func TestAgyBackgroundSubagentsKeepPaneRunningAcrossParentStop(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notif := &fakeNotifier{}
	cfg := notify.ConfigFromOptions(map[string]string{
		"@sidebar_notifications":        "on",
		"@sidebar_notifications_events": "all",
	})
	now := int64(3000)
	envMap := map[string]string{"TMUX_PANE": "%13"}

	run := func(ev, body string) {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), Env{
			Store:        store,
			Notifier:     notif,
			NotifyConfig: &cfg,
			Getenv:       func(k string) string { return envMap[k] },
			Now:          func() time.Time { return time.Unix(now, 0) },
			Stdin:        strings.NewReader(body),
			Stdout:       &out,
		}, "agy", ev); err != nil {
			t.Fatalf("Run(agy, %s): %v", ev, err)
		}
	}

	// 1. Parent starts turn and spawns a background subagent.
	run("user-prompt-submit", `{"rootConversationId":"root-1","conversationId":"root-1","cwd":"/repo","invocationNum":0,"lastUserInput":"audit code"}`)
	run("activity-log", `{"rootConversationId":"root-1","conversationId":"root-1","result":"Created the following subagent:\n{\"conversationId\":\"sub-1\"}","toolCall":{"name":"invoke_subagent","args":{"Role":"Desktop Auditor","TypeName":"research"}}}`)

	// 2. Parent ends its turn while subagent is still running.
	now += 5
	run("stop", `{"rootConversationId":"root-1","conversationId":"root-1","cwd":"/repo"}`)
	ps, _ := store.ReadPane("%13")
	if ps.Status != state.StatusRunning || len(ps.Subagents) != 1 || ps.Subagents[0].Type != "Desktop Auditor" {
		t.Fatalf("expected pane still running with Desktop Auditor subagent, got %+v", ps)
	}
	if len(notif.sent) != 0 {
		t.Fatalf("expected no premature finish notification while subagent active, got %v", notif.sent)
	}

	// 3. Subagent runs a tool (preserves Role name) and then finishes.
	now += 10
	run("activity-log", `{"rootConversationId":"root-1","conversationId":"sub-1","toolCall":{"name":"read_file","args":{"Path":"/repo/a.go"}}}`)
	ps, _ = store.ReadPane("%13")
	if ps.Status != state.StatusRunning || len(ps.Subagents) != 1 || ps.Subagents[0].Type != "Desktop Auditor" {
		t.Fatalf("expected subagent role preserved during tool call, got %+v", ps)
	}

	now += 10
	run("stop", `{"rootConversationId":"root-1","conversationId":"sub-1"}`)
	ps, _ = store.ReadPane("%13")
	if ps.Status != state.StatusIdle || len(ps.Subagents) != 0 {
		t.Fatalf("expected pane idle once last subagent stopped and parent inactive, got %+v", ps)
	}

	// 4. An already-idle pane receiving a FromSubagent tool call (e.g. subagent started earlier) flips back to running.
	now += 5
	run("activity-log", `{"rootConversationId":"root-1","conversationId":"sub-2","toolCall":{"name":"grep_search","args":{"Query":"foo"}}}`)
	ps, _ = store.ReadPane("%13")
	if ps.Status != state.StatusRunning || len(ps.Subagents) != 1 || ps.Subagents[0].ID != "sub-2" {
		t.Fatalf("expected pane flipped to running on late subagent tool call, got %+v", ps)
	}
}

func TestAgyAndCodexStdoutContracts(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_ = Run(context.Background(), Env{
		Store:  store,
		Getenv: func(k string) string { return "" }, // outside tmux
		Stdin:  strings.NewReader(`{"cwd":"/repo"}`),
		Stdout: &out,
	}, "agy", "session-start")
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("agy stdout = %q, want {}", out.String())
	}

	out.Reset()
	_ = Run(context.Background(), Env{
		Store:  store,
		Getenv: func(k string) string { return "%9" },
		Stdin:  strings.NewReader(`{"cwd":"/repo","session_id":"c1","last_assistant_message":"done"}`),
		Stdout: &out,
	}, "codex", "stop")
	if strings.TrimSpace(out.String()) != `{"continue":true}` {
		t.Fatalf("codex stop stdout = %q, want {\"continue\":true}", out.String())
	}
}

func TestTopLevelStringsStreamingFallback(t *testing.T) {
	s := newTopLevelStrings("session_id", "cwd")
	_, _ = s.Write([]byte(`{"huge":{"nested":"ignore"},"session_id":"abc-123","cwd":"/work/repo"}`))
	if s.values["session_id"] != "abc-123" || s.values["cwd"] != "/work/repo" {
		t.Fatalf("unexpected extracted values: %+v", s.values)
	}
}

type stubTmuxRunner struct {
	panePath string
}

func (s stubTmuxRunner) Run(_ context.Context, args ...string) (string, error) {
	if len(args) >= 4 && args[0] == "display-message" && args[len(args)-1] == "#{pane_current_path}" {
		return s.panePath, nil
	}
	return "", nil
}

func TestAgyMultiWorkspacePrefersPaneCurrentPath(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = Run(context.Background(), Env{
		Store:        store,
		Tmux:         &tmux.Client{Runner: stubTmuxRunner{panePath: "/work/tmux-agents"}},
		NotifyConfig: &notify.Config{Enabled: false},
		Getenv: func(k string) string {
			if k == "TMUX_PANE" {
				return "%0"
			}
			return ""
		},
		Stdin: strings.NewReader(`{
			"conversationId": "conv-1",
			"cwd": "/work/baum-monorepo",
			"workspacePaths": ["/work/baum-monorepo", "/work/tmux-agents"],
			"lastUserInput": "check highlight",
			"invocationNum": 0
		}`),
		Stdout: &out,
	}, "agy", "user-prompt-submit")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	ps, err := store.ReadPane("%0")
	if err != nil || ps == nil {
		t.Fatalf("ReadPane: err=%v ps=%v", err, ps)
	}
	if ps.Cwd != "/work/tmux-agents" {
		t.Fatalf("ps.Cwd = %q, want /work/tmux-agents", ps.Cwd)
	}
	if len(ps.WorkspacePaths) != 2 || ps.WorkspacePaths[1] != "/work/tmux-agents" {
		t.Fatalf("ps.WorkspacePaths = %v, want both workspaces", ps.WorkspacePaths)
	}
}

func TestClaudeConcurrentSubagentStopsClearAllAndFlipIdle(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	envMap := map[string]string{"TMUX_PANE": "%42"}
	run := func(ev, body string) {
		var out bytes.Buffer
		if err := Run(context.Background(), Env{
			Store:        store,
			NotifyConfig: &notify.Config{Enabled: false},
			Getenv:       func(k string) string { return envMap[k] },
			Now:          func() time.Time { return time.Unix(5000, 0) },
			Stdin:        strings.NewReader(body),
			Stdout:       &out,
		}, "claude", ev); err != nil {
			t.Errorf("Run(claude, %s): %v", ev, err)
		}
	}

	run("user-prompt-submit", `{"cwd":"/repo","session_id":"s-par","transcript_path":"/tmp/claude/s-par.jsonl","prompt":"run eval"}`)

	const count = 30
	var startWG sync.WaitGroup
	for i := range count {
		id := fmt.Sprintf("a%016x", i)
		startWG.Add(1)
		go func() {
			defer startWG.Done()
			run("subagent-start", fmt.Sprintf(`{"agent_type":"general-purpose","agent_id":%q,"session_id":"s-par","transcript_path":"/tmp/claude/s-par.jsonl"}`, id))
		}()
	}
	startWG.Wait()

	// Parent finishes while subagents are still running.
	run("stop", `{"cwd":"/repo","session_id":"s-par","transcript_path":"/tmp/claude/s-par.jsonl","last_assistant_message":"Waiting for subagents."}`)
	ps, _ := store.ReadPane("%42")
	if ps == nil || ps.Status != state.StatusRunning || len(ps.Subagents) != count || ps.TranscriptPath != "/tmp/claude/s-par.jsonl" {
		t.Fatalf("unexpected state before concurrent stops: %+v", ps)
	}

	// All subagents stop concurrently (including one with empty agent_type to verify agent_id-only matching).
	var stopWG sync.WaitGroup
	for i := range count {
		id := fmt.Sprintf("a%016x", i)
		agentType := "general-purpose"
		if i == 0 {
			agentType = ""
		}
		stopWG.Add(1)
		go func() {
			defer stopWG.Done()
			run("subagent-stop", fmt.Sprintf(`{"agent_type":%q,"agent_id":%q}`, agentType, id))
		}()
	}
	stopWG.Wait()

	ps, _ = store.ReadPane("%42")
	if ps == nil || len(ps.Subagents) != 0 || ps.Status != state.StatusIdle || ps.StartedAt != 0 {
		t.Fatalf("expected all subagents cleared and pane idle after concurrent stops, got %+v", ps)
	}
}

func TestWaitingClearedAfterApprovalAndContinuationHooks(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := int64(6000)
	envMap := map[string]string{"TMUX_PANE": "%101"}

	run := func(agent, ev, body string) {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), Env{
			Store:        store,
			NotifyConfig: &notify.Config{Enabled: false},
			Getenv:       func(k string) string { return envMap[k] },
			Now:          func() time.Time { return time.Unix(now, 0) },
			Stdin:        strings.NewReader(body),
			Stdout:       &out,
		}, agent, ev); err != nil {
			t.Fatalf("Run(%s, %s): %v", agent, ev, err)
		}
	}

	assertWaiting := func(reason string) {
		t.Helper()
		ps, _ := store.ReadPane("%101")
		if ps == nil || ps.Status != state.StatusWaiting || !ps.Attention || ps.WaitReason != reason {
			t.Fatalf("expected waiting (%s), got %+v", reason, ps)
		}
	}
	assertRunningClear := func(label string) {
		t.Helper()
		ps, _ := store.ReadPane("%101")
		if ps == nil || ps.Status != state.StatusRunning || ps.Attention || ps.WaitReason != "" || ps.StartedAt != 6000 {
			t.Fatalf("%s: expected running with cleared wait state and preserved StartedAt=6000, got %+v", label, ps)
		}
	}

	// Start a normal Claude turn.
	run("claude", "user-prompt-submit", `{"cwd":"/repo","session_id":"s1","prompt":"bootstrap project"}`)

	// 1. Approval needed -> PostToolUse clears waiting back to running.
	now += 5
	run("claude", "notification", `{"cwd":"/repo","session_id":"s1","notification_type":"permission_prompt"}`)
	assertWaiting("permission_prompt")

	now += 5
	run("claude", "activity-log", `{"cwd":"/repo","session_id":"s1","tool_name":"Write","tool_input":{"file_path":"/repo/main.go"}}`)
	assertRunningClear("after PostToolUse")

	// 2. Approval needed -> CwdChanged clears waiting back to running.
	now += 5
	run("claude", "notification", `{"cwd":"/repo","session_id":"s1","notification_type":"permission_prompt"}`)
	assertWaiting("permission_prompt")

	now += 5
	run("claude", "cwd-changed", `{"cwd":"/repo/.claude/worktrees/bootstrap","session_id":"s1"}`)
	assertRunningClear("after CwdChanged")

	// 3. Approval needed -> SubagentStart clears waiting back to running.
	now += 5
	run("claude", "notification", `{"cwd":"/repo","session_id":"s1","notification_type":"permission_prompt"}`)
	assertWaiting("permission_prompt")

	now += 5
	run("claude", "subagent-start", `{"agent_type":"general-purpose","agent_id":"sub-1","session_id":"s1"}`)
	assertRunningClear("after SubagentStart")

	// 4. SubagentStop does NOT prematurely clear a parent's active approval prompt.
	now += 5
	run("claude", "notification", `{"cwd":"/repo","session_id":"s1","notification_type":"permission_prompt"}`)
	assertWaiting("permission_prompt")

	now += 5
	run("claude", "subagent-stop", `{"agent_type":"general-purpose","agent_id":"sub-1","session_id":"s1"}`)
	assertWaiting("permission_prompt")

	// 5. TaskCreated clears waiting back to running.
	now += 5
	run("claude", "task-created", `{"task_id":"1","task_subject":"build"}`)
	assertRunningClear("after TaskCreated")

	// 6. Elicitation dialog -> ElicitationResult clears waiting back to running.
	now += 5
	run("claude", "notification", `{"cwd":"/repo","session_id":"s1","notification_type":"elicitation_dialog"}`)
	assertWaiting("elicitation_dialog")

	now += 5
	run("claude", "elicitation-result", `{"cwd":"/repo","session_id":"s1"}`)
	assertRunningClear("after ElicitationResult")

	// 7. PermissionDenied -> PostToolUse clears waiting when agent continues with another tool.
	now += 5
	run("claude", "permission-denied", `{"cwd":"/repo","session_id":"s1"}`)
	assertWaiting("permission_denied")

	now += 5
	run("claude", "activity-log", `{"cwd":"/repo","session_id":"s1","tool_name":"Read","tool_input":{"file_path":"/repo/README.md"}}`)
	assertRunningClear("after PermissionDenied + PostToolUse")

	// 8. Approval needed -> PostToolUseFailure (non-interrupt error) clears waiting back to running and logs activity.
	now += 5
	run("claude", "notification", `{"cwd":"/repo","session_id":"s1","notification_type":"permission_prompt"}`)
	assertWaiting("permission_prompt")

	now += 5
	run("claude", "tool-failure", `{"cwd":"/repo","session_id":"s1","tool_name":"Bash","tool_input":{"command":"go test ./..."},"error":"exit status 1","is_interrupt":false}`)
	assertRunningClear("after non-interrupt PostToolUseFailure")

	entries, err := store.ReadActivity("%101")
	if err != nil || len(entries) == 0 || entries[len(entries)-1].Tool != "Bash" {
		t.Fatalf("expected failed Bash logged to activity, got err=%v entries=%+v", err, entries)
	}

	// 9. Approval needed -> PostToolUseFailure (is_interrupt=true) clears waiting and transitions to idle.
	now += 5
	run("claude", "notification", `{"cwd":"/repo","session_id":"s1","notification_type":"permission_prompt"}`)
	assertWaiting("permission_prompt")

	now += 5
	run("claude", "tool-failure", `{"cwd":"/repo","session_id":"s1","tool_name":"Bash","tool_input":{"command":"rm -rf tmp"},"error":"interrupted","is_interrupt":true}`)
	ps, _ := store.ReadPane("%101")
	if ps == nil || ps.Status != state.StatusIdle || ps.Attention || ps.WaitReason != "" || ps.ParentRunning || ps.StartedAt != 0 {
		t.Fatalf("expected idle with cleared wait state after interrupt tool-failure, got %+v", ps)
	}
}

func TestOpenCodeWaitingClearedByActivityLog(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := int64(7000)
	envMap := map[string]string{"TMUX_PANE": "%23"}

	run := func(ev, body string) {
		t.Helper()
		if err := Run(context.Background(), Env{
			Store:        store,
			NotifyConfig: &notify.Config{Enabled: false},
			Getenv:       func(k string) string { return envMap[k] },
			Now:          func() time.Time { return time.Unix(now, 0) },
			Stdin:        strings.NewReader(body),
		}, "opencode", ev); err != nil {
			t.Fatalf("Run(opencode, %s): %v", ev, err)
		}
	}

	run("user-prompt-submit", `{"cwd":"/repo","session_id":"ses_1","prompt":"apply patch"}`)
	run("notification", `{"cwd":"/repo","session_id":"ses_1","wait_reason":"permission_prompt"}`)
	ps, _ := store.ReadPane("%23")
	if ps == nil || ps.Status != state.StatusWaiting || !ps.Attention || ps.WaitReason != "permission_prompt" {
		t.Fatalf("expected waiting state, got %+v", ps)
	}

	run("activity-log", `{"cwd":"/repo","session_id":"ses_1","tool_name":"bash","tool_input":{"command":"just check"}}`)
	ps, _ = store.ReadPane("%23")
	if ps == nil || ps.Status != state.StatusRunning || ps.Attention || ps.WaitReason != "" {
		t.Fatalf("expected waiting state cleared after opencode tool completion, got %+v", ps)
	}
}

type countingOptsRunner struct {
	out   string
	calls int
}

func (r *countingOptsRunner) Run(_ context.Context, args ...string) (string, error) {
	if len(args) >= 2 && args[0] == "show-options" && args[1] == "-g" {
		r.calls++
		return r.out, nil
	}
	return "", nil
}

func TestNotifyOptionsAndSenderResolvedLazily(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	runner := &countingOptsRunner{
		out: "@sidebar_notifications on\n@sidebar_telepane_bin /opt/telepane\n",
	}
	tc := &tmux.Client{Runner: runner}
	notif := &fakeNotifier{}
	var newNotifierCalls int
	var lastOpts map[string]string
	now := int64(9000)

	run := func(pane, ev, body string) {
		t.Helper()
		envMap := map[string]string{}
		if pane != "" {
			envMap["TMUX_PANE"] = pane
		}
		if err := Run(context.Background(), Env{
			Store: store,
			Tmux:  tc,
			NewNotifier: func(opts map[string]string) notify.Sender {
				newNotifierCalls++
				lastOpts = opts
				return notif
			},
			Getenv: func(k string) string { return envMap[k] },
			Now:    func() time.Time { return time.Unix(now, 0) },
			Stdin:  strings.NewReader(body),
		}, "claude", ev); err != nil {
			t.Fatalf("Run(claude, %s): %v", ev, err)
		}
	}

	// Hook outside tmux: no tmux options lookup and no notifier resolution.
	run("", "stop", `{"cwd":"/repo","session_id":"s1"}`)
	if runner.calls != 0 || newNotifierCalls != 0 {
		t.Fatalf("outside tmux: optsCalls=%d newNotifierCalls=%d, want 0/0", runner.calls, newNotifierCalls)
	}

	// Non-notifying hooks inside tmux: no tmux options lookup and no notifier resolution.
	run("%7", "user-prompt-submit", `{"cwd":"/repo","session_id":"s1","prompt":"hi"}`)
	run("%7", "activity-log", `{"cwd":"/repo","session_id":"s1","tool_name":"Bash","tool_input":{"command":"ls"}}`)
	if runner.calls != 0 || newNotifierCalls != 0 {
		t.Fatalf("non-notifying hooks: optsCalls=%d newNotifierCalls=%d, want 0/0", runner.calls, newNotifierCalls)
	}

	// Notifying hook: fetches global options once and resolves notifier once with those options.
	now += 5
	run("%7", "stop", `{"cwd":"/repo","session_id":"s1","last_assistant_message":"done"}`)
	if runner.calls != 1 || newNotifierCalls != 1 {
		t.Fatalf("first stop: optsCalls=%d newNotifierCalls=%d, want 1/1", runner.calls, newNotifierCalls)
	}
	if lastOpts[tmux.OptSidebarTelepaneBin] != "/opt/telepane" {
		t.Fatalf("NewNotifier did not receive fetched options: %v", lastOpts)
	}
	if len(notif.sent) != 1 {
		t.Fatalf("expected 1 notification, got %v", notif.sent)
	}

	// Suppressed by cooldown: fetches options once, never calls NewNotifier.
	now += 5
	run("%7", "stop", `{"cwd":"/repo","session_id":"s1","last_assistant_message":"done"}`)
	if runner.calls != 2 || newNotifierCalls != 1 {
		t.Fatalf("cooldown stop: optsCalls=%d newNotifierCalls=%d, want 2/1", runner.calls, newNotifierCalls)
	}

	// Notifications disabled: fetches options once, never calls NewNotifier.
	runner.out = "@sidebar_notifications off\n"
	now += 200
	run("%7", "stop", `{"cwd":"/repo","session_id":"s1","last_assistant_message":"done"}`)
	if runner.calls != 3 || newNotifierCalls != 1 {
		t.Fatalf("disabled stop: optsCalls=%d newNotifierCalls=%d, want 3/1", runner.calls, newNotifierCalls)
	}
}

func TestNestedSubprocessAgentHooksAreIgnored(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notif := &fakeNotifier{}
	cfg := notify.ConfigFromOptions(map[string]string{
		"@sidebar_notifications":        "on",
		"@sidebar_notifications_events": "all",
	})
	now := int64(10000)

	runWithAncestors := func(pane, agent, ev, body string, chain []proc.Entry) string {
		t.Helper()
		var out bytes.Buffer
		if err := Run(context.Background(), Env{
			Store:        store,
			Notifier:     notif,
			NotifyConfig: &cfg,
			Getenv: func(k string) string {
				if k == "TMUX_PANE" {
					return pane
				}
				return ""
			},
			Ancestors: func(int) []proc.Entry { return chain },
			Now:       func() time.Time { return time.Unix(now, 0) },
			Stdin:     strings.NewReader(body),
			Stdout:    &out,
		}, agent, ev); err != nil {
			t.Fatalf("Run(%s, %s): %v", agent, ev, err)
		}
		return out.String()
	}

	topClaudeChain := []proc.Entry{
		{PID: 100, PPID: 1, Comm: "zsh", Args: "-zsh"},
		{PID: 200, PPID: 100, Comm: "claude", Args: "claude"},
		{PID: 201, PPID: 200, Comm: "sh", Args: "/bin/sh -c tmux-agents hook claude ..."},
		{PID: 202, PPID: 201, Comm: "tmux-agents", Args: "tmux-agents hook claude"},
	}
	nestedCodexChain := []proc.Entry{
		{PID: 100, PPID: 1, Comm: "zsh", Args: "-zsh"},
		{PID: 200, PPID: 100, Comm: "claude", Args: "claude"},
		{PID: 250, PPID: 200, Comm: "bash", Args: "bash -c codex exec review"},
		{PID: 300, PPID: 250, Comm: "codex", Args: "codex exec review"},
		{PID: 301, PPID: 300, Comm: "tmux-agents", Args: "tmux-agents hook codex"},
	}
	nestedAgyChain := []proc.Entry{
		{PID: 100, PPID: 1, Comm: "zsh", Args: "-zsh"},
		{PID: 200, PPID: 100, Comm: "claude", Args: "claude"},
		{PID: 250, PPID: 200, Comm: "bash", Args: "bash -c agy ..."},
		{PID: 300, PPID: 250, Comm: "antigravity", Args: "/opt/homebrew/Caskroom/antigravity-cli/1.5/antigravity"},
		{PID: 301, PPID: 300, Comm: "tmux-agents", Args: "tmux-agents hook agy"},
	}
	nestedClaudeChain := []proc.Entry{
		{PID: 100, PPID: 1, Comm: "zsh", Args: "-zsh"},
		{PID: 200, PPID: 100, Comm: "claude", Args: "claude"},
		{PID: 250, PPID: 200, Comm: "bash", Args: "bash -c claude -p review"},
		{PID: 300, PPID: 250, Comm: "claude", Args: "claude -p review"},
		{PID: 301, PPID: 300, Comm: "tmux-agents", Args: "tmux-agents hook claude"},
	}

	// Top-level Claude starts a turn.
	runWithAncestors("%5", "claude", "user-prompt-submit", `{"cwd":"/repo","session_id":"claude-1","prompt":"fix auth"}`, topClaudeChain)

	// Subprocess Codex fires lifecycle hooks: must be ignored while honoring stdout contract.
	runWithAncestors("%5", "codex", "session-start", `{"cwd":"/repo","session_id":"codex-1","source":"startup"}`, nestedCodexChain)
	runWithAncestors("%5", "codex", "user-prompt-submit", `{"cwd":"/repo","session_id":"codex-1","prompt":"review diff"}`, nestedCodexChain)
	runWithAncestors("%5", "codex", "activity-log", `{"cwd":"/repo","session_id":"codex-1","tool_name":"Bash","tool_input":{"command":"git diff"}}`, nestedCodexChain)
	if out := strings.TrimSpace(runWithAncestors("%5", "codex", "stop", `{"cwd":"/repo","session_id":"codex-1","last_assistant_message":"looks good"}`, nestedCodexChain)); out != `{"continue":true}` {
		t.Fatalf("nested codex stop stdout = %q, want {\"continue\":true}", out)
	}

	// Subprocess Agy fires stop: must be ignored while still writing `{}`.
	if out := strings.TrimSpace(runWithAncestors("%5", "agy", "stop", `{"cwd":"/repo","conversationId":"agy-1"}`, nestedAgyChain)); out != "{}" {
		t.Fatalf("nested agy stop stdout = %q, want {}", out)
	}

	// Subprocess Claude fires startup, prompt, stop, and session-end: must NOT wipe/delete parent.
	runWithAncestors("%5", "claude", "session-start", `{"cwd":"/repo","session_id":"claude-sub","source":"startup"}`, nestedClaudeChain)
	runWithAncestors("%5", "claude", "user-prompt-submit", `{"cwd":"/repo","session_id":"claude-sub","prompt":"inner"}`, nestedClaudeChain)
	runWithAncestors("%5", "claude", "stop", `{"cwd":"/repo","session_id":"claude-sub","last_assistant_message":"inner done"}`, nestedClaudeChain)
	runWithAncestors("%5", "claude", "session-end", `{"cwd":"/repo","session_id":"claude-sub"}`, nestedClaudeChain)

	ps, err := store.ReadPane("%5")
	if err != nil || ps == nil {
		t.Fatalf("parent pane %%5 should still exist, err=%v", err)
	}
	if ps.Agent != state.AgentClaude || ps.SessionID != "claude-1" || ps.Status != state.StatusRunning || ps.Prompt != "fix auth" {
		t.Fatalf("parent pane corrupted by nested subprocess hooks: %+v", ps)
	}
	if len(notif.sent) != 0 {
		t.Fatalf("expected no notifications from nested subprocess agents, got %v", notif.sent)
	}
	if acts, _ := store.ReadActivity("%5"); len(acts) != 1 || !acts[0].TaskReset {
		t.Fatalf("expected only parent's initial TaskReset activity, got %+v", acts)
	}

	// Direct wrapper (`node /usr/local/bin/codex` -> `codex`) is NOT nested and updates its own pane.
	wrappedCodexChain := []proc.Entry{
		{PID: 500, PPID: 1, Comm: "zsh", Args: "-zsh"},
		{PID: 501, PPID: 500, Comm: "node", Args: "node /usr/local/bin/codex"},
		{PID: 502, PPID: 501, Comm: "codex", Args: "codex"},
		{PID: 503, PPID: 502, Comm: "tmux-agents", Args: "tmux-agents hook codex"},
	}
	runWithAncestors("%6", "codex", "user-prompt-submit", `{"cwd":"/repo","session_id":"codex-top","prompt":"top prompt"}`, wrappedCodexChain)
	ps6, _ := store.ReadPane("%6")
	if ps6 == nil || ps6.Agent != state.AgentCodex || ps6.SessionID != "codex-top" || ps6.Status != state.StatusRunning {
		t.Fatalf("wrapped top-level codex should update %%6, got %+v", ps6)
	}
}

type listPanesRunner struct {
	listOut string
}

func (r listPanesRunner) Run(_ context.Context, args ...string) (string, error) {
	if len(args) > 0 && args[0] == "list-panes" {
		return r.listOut, nil
	}
	return "", nil
}

func TestCodexRouteFallbackDropsNestedSubprocess(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = store.UpdatePane("%5", func(p *state.PaneState) {
		p.Agent = state.AgentClaude
		p.SessionID = "claude-1"
		p.Status = state.StatusRunning
		p.Prompt = "parent task"
	})

	// tmux list-panes format: \x1f-separated fields matching tmux.listPanesFormat.
	// session_name, window_id, window_name, window_active, pane_id, pane_active, pane_pid,
	// current_command, current_path, title, dead, @pane_role, @sidebar_pid, session_attached,
	// @telepane_target, window_index, pane_index.
	paneLine := strings.Join([]string{
		"main", "@1", "work", "1", "%5", "1", "100",
		"claude", "/repo", "claude", "0", "", "", "1", "", "0", "0",
	}, "\x1f") + "\n" + strings.Join([]string{
		"main", "@2", "codex", "0", "%6", "1", "500",
		"codex", "/repo", "codex", "0", "", "", "1", "", "1", "0",
	}, "\x1f")
	snap := proc.ParsePS(`
100 1 zsh -zsh
200 100 claude claude
250 200 bash bash -c codex exec review
300 250 codex codex exec review
310 300 tmux-agents tmux-agents hook codex stop
500 1 zsh -zsh
501 500 codex codex
502 501 tmux-agents tmux-agents hook codex stop
`)
	var out bytes.Buffer
	err = Run(context.Background(), Env{
		Store:        store,
		Tmux:         &tmux.Client{Runner: listPanesRunner{listOut: paneLine}},
		NotifyConfig: &notify.Config{Enabled: false},
		Getenv: func(k string) string {
			if k == "TMUX_PANE" {
				return "%5"
			}
			return ""
		},
		PID:          310,
		TakeSnapshot: func(context.Context) (*proc.Snapshot, error) { return snap, nil },
		Stdin:        strings.NewReader(`{"cwd":"/repo","session_id":"codex-sub","last_assistant_message":"done"}`),
		Stdout:       &out,
	}, "codex", "stop")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.TrimSpace(out.String()) != `{"continue":true}` {
		t.Fatalf("stdout = %q, want {\"continue\":true}", out.String())
	}
	ps, _ := store.ReadPane("%5")
	if ps == nil || ps.Agent != state.AgentClaude || ps.SessionID != "claude-1" || ps.Status != state.StatusRunning {
		t.Fatalf("codex route fallback corrupted parent claude pane: %+v", ps)
	}

	// Top-level codex hook in %6 still routes via the descendant fallback.
	out.Reset()
	err = Run(context.Background(), Env{
		Store:        store,
		Tmux:         &tmux.Client{Runner: listPanesRunner{listOut: paneLine}},
		NotifyConfig: &notify.Config{Enabled: false},
		Getenv: func(k string) string {
			if k == "TMUX_PANE" {
				return "%6"
			}
			return ""
		},
		PID:          502,
		TakeSnapshot: func(context.Context) (*proc.Snapshot, error) { return snap, nil },
		Stdin:        strings.NewReader(`{"cwd":"/repo","session_id":"codex-top","last_assistant_message":"ready"}`),
		Stdout:       &out,
	}, "codex", "stop")
	if err != nil {
		t.Fatalf("Run top codex: %v", err)
	}
	ps6, _ := store.ReadPane("%6")
	if ps6 == nil || ps6.Agent != state.AgentCodex || ps6.SessionID != "codex-top" || ps6.LatestResponse != "ready" {
		t.Fatalf("top-level codex should still route to %%6, got %+v", ps6)
	}
}

func TestSessionEndIgnoresMismatchedAgentOrSessionID(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(agent, ev, body string) {
		t.Helper()
		if err := Run(context.Background(), Env{
			Store:        store,
			NotifyConfig: &notify.Config{Enabled: false},
			Getenv: func(k string) string {
				if k == "TMUX_PANE" {
					return "%8"
				}
				return ""
			},
			Stdin: strings.NewReader(body),
		}, agent, ev); err != nil {
			t.Fatalf("Run(%s, %s): %v", agent, ev, err)
		}
	}

	run("claude", "user-prompt-submit", `{"cwd":"/repo","session_id":"s1","prompt":"work"}`)

	// Different session_id must not delete parent pane.
	run("claude", "session-end", `{"session_id":"s2"}`)
	if ps, _ := store.ReadPane("%8"); ps == nil || ps.SessionID != "s1" {
		t.Fatalf("mismatched session_id deleted pane: %+v", ps)
	}

	// Different agent must not delete parent pane.
	run("cursor", "session-end", `{"session_id":"c1"}`)
	if ps, _ := store.ReadPane("%8"); ps == nil || ps.Agent != state.AgentClaude {
		t.Fatalf("mismatched agent deleted pane: %+v", ps)
	}

	// Matching agent & session_id deletes pane.
	run("claude", "session-end", `{"session_id":"s1"}`)
	if ps, _ := store.ReadPane("%8"); ps != nil {
		t.Fatalf("matching session-end should delete pane, got %+v", ps)
	}
}
