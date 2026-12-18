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
