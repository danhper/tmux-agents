package notify

import (
	"testing"

	"github.com/danhper/tmux-agents/internal/state"
)

func TestCooldownAndRunScopedDedup(t *testing.T) {
	cfg := ConfigFromOptions(map[string]string{
		"@sidebar_notifications":        "on",
		"@sidebar_notifications_events": "all",
	})
	ps := &state.PaneState{NotificationRunID: "run-1"}

	if !ShouldNotify(cfg, ps, "notification", "perm", 1000) {
		t.Fatal("first notification should fire")
	}
	if ShouldNotify(cfg, ps, "notification", "perm", 1050) {
		t.Fatal("duplicate within 120s cooldown should be suppressed")
	}
	if !ShouldNotify(cfg, ps, "notification", "perm", 1121) {
		t.Fatal("notification after 120s cooldown should fire")
	}

	// TaskCompleted -> Stop dedup for same run.
	if !ShouldNotify(cfg, ps, "task_completed", "task-1", 1200) {
		t.Fatal("task_completed should fire")
	}
	if ShouldNotify(cfg, ps, "stop", "done", 1205) {
		t.Fatal("stop should be suppressed when task_completed already notified for same run")
	}

	// New run should allow stop again.
	ps.NotificationRunID = "run-2"
	if !ShouldNotify(cfg, ps, "stop", "done", 1210) {
		t.Fatal("stop should fire for new run")
	}
}
