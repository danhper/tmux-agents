package notify

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
)

const cooldownSeconds int64 = 120

// Config controls which hook events emit desktop notifications.
type Config struct {
	Enabled bool
	Events  map[string]bool // empty/all means all default events
}

// ConfigFromOptions parses @sidebar_notifications and @sidebar_notifications_events.
func ConfigFromOptions(opts map[string]string) Config {
	enabledRaw := strings.ToLower(strings.TrimSpace(opts[tmux.OptSidebarNotifications]))
	enabled := enabledRaw != "off" && enabledRaw != "false" && enabledRaw != "0"

	eventsRaw := strings.TrimSpace(opts[tmux.OptSidebarNotificationsEvents])
	if eventsRaw == "" {
		eventsRaw = "stop,notification,stop_failure,permission_denied"
	}
	events := map[string]bool{}
	for _, part := range strings.Split(eventsRaw, ",") {
		p := strings.ToLower(strings.TrimSpace(part))
		if p == "" {
			continue
		}
		if p == "all" {
			for _, k := range []string{"stop", "notification", "stop_failure", "permission_denied", "task_completed"} {
				events[k] = true
			}
			continue
		}
		events[p] = true
	}
	return Config{Enabled: enabled, Events: events}
}

// Sender sends a desktop notification with a title and body.
type Sender interface {
	Send(ctx context.Context, title, body string) error
}

// OSSender uses osascript on macOS and notify-send on Linux.
type OSSender struct{}

func (OSSender) Send(ctx context.Context, title, body string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	switch runtime.GOOS {
	case "darwin":
		script := fmt.Sprintf("display notification %q with title %q", body, title)
		return exec.CommandContext(ctx, "osascript", "-e", script).Run()
	case "linux":
		if _, err := exec.LookPath("notify-send"); err != nil {
			return nil
		}
		return exec.CommandContext(ctx, "notify-send", "-a", "tmux-agents", title, body).Run()
	default:
		return nil
	}
}

// ShouldNotify checks config, 120s fingerprint cooldown, and run-scoped dedup (task_completed -> stop).
// If allowed, it updates ps.NotifyCooldowns in-place and returns true.
func ShouldNotify(cfg Config, ps *state.PaneState, eventKey, fingerprint string, now int64) bool {
	if !cfg.Enabled || !cfg.Events[eventKey] || ps == nil {
		return false
	}
	if ps.NotifyCooldowns == nil {
		ps.NotifyCooldowns = map[string]state.NotifyRecord{}
	}

	// Run-scoped dedup: if task_completed already notified for this run, don't double-notify on stop.
	if eventKey == "stop" && ps.NotificationRunID != "" {
		if prev, ok := ps.NotifyCooldowns["task_completed"]; ok && prev.RunID == ps.NotificationRunID {
			return false
		}
	}

	if prev, ok := ps.NotifyCooldowns[eventKey]; ok {
		if prev.Fingerprint == fingerprint && now-prev.SentAt < cooldownSeconds {
			return false
		}
	}

	ps.NotifyCooldowns[eventKey] = state.NotifyRecord{
		Fingerprint: fingerprint,
		SentAt:      now,
		RunID:       ps.NotificationRunID,
	}
	return true
}

// Message is a notification plus the identity telepane needs to deduplicate it.
type Message struct {
	Title, Body string
	Pane        string // tmux pane id, e.g. %3
	Key         string // stable per event+fingerprint; the pane is prefixed by the sender
}

// EventSender is an optional Sender extension that receives pane and dedup key.
type EventSender interface {
	Sender
	SendEvent(ctx context.Context, m Message) error
}

const telepaneTimeout = 4 * time.Second

// TelepaneSender delivers through `telepane notify` so the notification shows on
// the machine the user used last, and falls back to Fallback on any failure.
type TelepaneSender struct {
	Bin      string
	Fallback Sender
	// Run executes bin with args; nil means os/exec.
	Run func(ctx context.Context, bin string, args ...string) error
}

// Send notifies without pane information.
func (t TelepaneSender) Send(ctx context.Context, title, body string) error {
	return t.SendEvent(ctx, Message{Title: title, Body: body})
}

// SendEvent runs telepane notify and falls back to the local sender if it fails.
func (t TelepaneSender) SendEvent(ctx context.Context, m Message) error {
	args := []string{"notify"}
	if m.Pane != "" {
		args = append(args, "--pane", m.Pane)
		if m.Key != "" {
			args = append(args, "--key", m.Pane+":"+m.Key)
		}
	}
	args = append(args, "--title", m.Title)
	if m.Body != "" {
		args = append(args, "--", m.Body)
	}
	tctx, cancel := context.WithTimeout(ctx, telepaneTimeout)
	defer cancel()
	run := t.Run
	if run == nil {
		run = func(ctx context.Context, bin string, args ...string) error {
			return exec.CommandContext(ctx, bin, args...).Run()
		}
	}
	if err := run(tctx, t.Bin, args...); err != nil {
		if t.Fallback == nil {
			return err
		}
		return t.Fallback.Send(ctx, m.Title, m.Body)
	}
	return nil
}

// NewSender picks TelepaneSender when remote integration and telepane notifications
// are enabled, telepane is set up (or @sidebar_telepane_bin is set explicitly), and
// the binary resolves; otherwise OSSender.
func NewSender(opts map[string]string, defaultBin string, lookPath func(string) (string, error), available func() bool) Sender {
	if !tmux.OptionEnabled(opts, tmux.OptSidebarRemote) ||
		!tmux.OptionEnabled(opts, tmux.OptSidebarNotificationsViaTelepane) {
		return OSSender{}
	}
	bin := strings.TrimSpace(opts[tmux.OptSidebarTelepaneBin])
	if bin == "" {
		if available != nil && !available() {
			return OSSender{}
		}
		bin = defaultBin
	}
	if _, err := lookPath(bin); err != nil {
		return OSSender{}
	}
	return TelepaneSender{Bin: bin, Fallback: OSSender{}}
}
