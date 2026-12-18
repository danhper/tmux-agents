package notify

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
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

type recSender struct{ got []string }

func (r *recSender) Send(_ context.Context, title, body string) error {
	r.got = append(r.got, title+"|"+body)
	return nil
}

func TestTelepaneSenderPassesArgs(t *testing.T) {
	var gotBin string
	var gotArgs []string
	fb := &recSender{}
	s := TelepaneSender{Bin: "/x/telepane", Fallback: fb, Run: func(_ context.Context, bin string, args ...string) error {
		gotBin, gotArgs = bin, args
		return nil
	}}
	if err := s.SendEvent(context.Background(), Message{Title: "T", Body: "B", Pane: "%3", Key: "stop:fp"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"notify", "--pane", "%3", "--key", "%3:stop:fp", "--title", "T", "--", "B"}
	if gotBin != "/x/telepane" || !reflect.DeepEqual(gotArgs, want) {
		t.Fatalf("got %s %v", gotBin, gotArgs)
	}
	if len(fb.got) != 0 {
		t.Fatalf("fallback used: %v", fb.got)
	}
}

func TestTelepaneSenderFallsBack(t *testing.T) {
	for name, runErr := range map[string]error{"exit": errors.New("exit status 1"), "timeout": context.DeadlineExceeded} {
		fb := &recSender{}
		s := TelepaneSender{Bin: "telepane", Fallback: fb, Run: func(context.Context, string, ...string) error { return runErr }}
		if err := s.SendEvent(context.Background(), Message{Title: "T", Body: "B"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(fb.got) != 1 || fb.got[0] != "T|B" {
			t.Fatalf("%s: fallback = %v", name, fb.got)
		}
	}
}

func TestTelepaneSenderAppliesTimeout(t *testing.T) {
	s := TelepaneSender{Bin: "telepane", Run: func(ctx context.Context, _ string, _ ...string) error {
		d, ok := ctx.Deadline()
		if !ok || time.Until(d) > telepaneTimeout {
			t.Errorf("missing or long deadline")
		}
		return nil
	}}
	_ = s.Send(context.Background(), "T", "")
}

func TestNewSender(t *testing.T) {
	found := func(string) (string, error) { return "/bin/telepane", nil }
	missing := func(string) (string, error) { return "", errors.New("nf") }
	if _, ok := NewSender(nil, "telepane", found).(TelepaneSender); !ok {
		t.Fatal("want TelepaneSender by default")
	}
	if s, ok := NewSender(map[string]string{tmux.OptSidebarTelepaneBin: "/opt/tp"}, "telepane", found).(TelepaneSender); !ok || s.Bin != "/opt/tp" {
		t.Fatalf("bin option not used: %#v", s)
	}
	if _, ok := NewSender(map[string]string{tmux.OptSidebarNotificationsViaTelepane: "off"}, "telepane", found).(OSSender); !ok {
		t.Fatal("option off should use OSSender")
	}
	if _, ok := NewSender(nil, "telepane", missing).(OSSender); !ok {
		t.Fatal("missing binary should use OSSender")
	}
}
