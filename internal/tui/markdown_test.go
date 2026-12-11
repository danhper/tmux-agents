package tui

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/danhper/tmux-agents/internal/theme"
)

func TestWrapMarkdownInlineFormattingAndTables(t *testing.T) {
	th := theme.DefaultColors()
	pal := mdPalette{
		base: lipgloss.NewStyle().Foreground(th.TextMuted),
		bold: th.TextActive,
		code: th.Branch,
		link: th.PRLink,
	}

	input := "## Summary\n- Fixed `parse_args` in [handler.go](file:///handler.go)\n- Added **bold** and *italic* text\n| Col | Val |\n|---|---|\n| a | b |"
	lines := wrapMarkdown(input, 48, 5, pal)
	if len(lines) == 0 {
		t.Fatal("expected non-empty wrapped markdown lines")
	}
	joinedPlain := ansi.Strip(strings.Join(lines, "\n"))
	joinedANSI := strings.Join(lines, "\n")

	for _, forbidden := range []string{"##", "**", "`", "|---|", "file:///"} {
		if strings.Contains(joinedPlain, forbidden) {
			t.Errorf("raw markdown syntax %q leaked into output:\n%s", forbidden, joinedPlain)
		}
	}
	for _, want := range []string{"Summary", "• Fixed parse_args in handler.go", "bold", "italic", "a · b"} {
		if !strings.Contains(joinedPlain, want) {
			t.Errorf("missing expected text %q in output:\n%s", want, joinedPlain)
		}
	}
	// Verify ANSI styling was applied (bold / italic / underline).
	if !strings.Contains(joinedANSI, "\x1b[") {
		t.Fatalf("expected ANSI styling in markdown output")
	}
	// Verify no line exceeds target width.
	for i, line := range lines {
		if w := displayWidth(ansi.Strip(line)); w > 48 {
			t.Errorf("line %d exceeded width 48 (got %d): %q", i, w, ansi.Strip(line))
		}
	}
}
