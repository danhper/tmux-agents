package codexdaemon

import (
	"strings"
	"testing"

	"github.com/danhper/tmux-agents/internal/state"
)

func TestTitleThreadPrefixAndMatching(t *testing.T) {
	full := "0195c1e0-1234-7abc-8def-1234567890ab"
	trunc := full[:29] + "..."

	if got := TitleThreadPrefix("work | my-thread | " + full); got != full {
		t.Fatalf("full prefix = %q, want %q", got, full)
	}
	if got := TitleThreadPrefix("work | my-thread | " + trunc); got != full[:29] {
		t.Fatalf("trunc prefix = %q, want %q", got, full[:29])
	}
	if got := TitleThreadPrefix("not-a-uuid | hello world"); got != "" {
		t.Fatalf("expected empty prefix, got %q", got)
	}

	threads := map[string]Thread{
		full: {ID: full, Name: "Fix tests", Status: state.StatusRunning},
	}
	th, ok := ThreadForTitle("project | "+trunc, threads)
	if !ok || th.ID != full {
		t.Fatalf("expected unique match, ok=%v th=%+v", ok, th)
	}

	// Ambiguous match must return false.
	threads[full[:29]+"deadbee"] = Thread{ID: full[:29] + "deadbee"}
	if _, ok := ThreadForTitle("project | "+trunc, threads); ok {
		t.Fatal("expected ambiguous prefix to fail matching")
	}
}

func TestConfigureTitleConfigPreservesOtherSettings(t *testing.T) {
	in := "[features]\ncodex_hooks = true\n\n[tui]\nterminal_title = [\"thread-id\", \"project-name\"]\n"
	out, err := ConfigureTitleConfig(in)
	if err != nil {
		t.Fatalf("ConfigureTitleConfig: %v", err)
	}
	if !strings.Contains(out, "codex_hooks = true") {
		t.Fatalf("lost features table:\n%s", out)
	}
	if !strings.Contains(out, "['project-name', 'thread-id']") && !strings.Contains(out, `["project-name", "thread-id"]`) {
		t.Fatalf("expected thread-id moved to end:\n%s", out)
	}
}
