package theme

import (
	"testing"

	"github.com/danhper/tmux-agents/internal/state"
)

func TestParseTmuxColorAndOverrides(t *testing.T) {
	if _, ok := ParseTmuxColor("256"); ok {
		t.Fatal("expected 256 to be rejected")
	}
	if _, ok := ParseTmuxColor("#12345"); ok {
		t.Fatal("expected 5-char hex to be rejected")
	}
	if _, ok := ParseTmuxColor("#1a2b3c"); !ok {
		t.Fatal("expected #1a2b3c to parse")
	}
	if _, ok := ParseTmuxColor("d0e7ff"); !ok {
		t.Fatal("expected d0e7ff to parse")
	}
	if _, ok := ParseTmuxColor("42"); !ok {
		t.Fatal("expected 42 to parse")
	}

	c := ColorsFromOptions(map[string]string{
		"@sidebar_color_response_text": "#444444",
	})
	if c.ResponseText == c.TextInactive {
		t.Fatal("expected response_text override independent of text_inactive")
	}
	if c.StatusColor(state.StatusIdle, true) != c.StatusWaiting {
		t.Fatal("expected attention to override status color")
	}
}

func TestIconsOverrides(t *testing.T) {
	ic := IconsFromOptions(map[string]string{
		"@sidebar_icon_running": "◉",
	})
	if ic.StatusIcon(state.StatusRunning) != "◉" {
		t.Fatalf("expected overridden icon, got %q", ic.StatusIcon(state.StatusRunning))
	}
	if ic.StatusIcon(state.StatusIdle) != "○" {
		t.Fatalf("expected default idle icon, got %q", ic.StatusIcon(state.StatusIdle))
	}
}
