package cmdlabel

import (
	"slices"
	"testing"
)

func TestExtractToolLabelsAndAgentCmdEnrichment(t *testing.T) {
	r := Extract("Read", map[string]any{"file_path": "/a/b/main.go"}, nil, "/a")
	if r.Label != "main.go" {
		t.Fatalf("Read label = %q, want main.go", r.Label)
	}

	b := Extract("Bash", map[string]any{"command": "rm -rf /tmp/build && git status"}, nil, "/repo")
	if !slices.Contains(b.Tags, "rm") || !slices.Contains(b.Tags, "git") {
		t.Fatalf("expected agentcmd to tag rm and git, got tags=%v", b.Tags)
	}

	bg := Extract("Bash", map[string]any{"command": "npm run dev", "run_in_background": true}, nil, "/repo")
	if bg.BgCmd != "npm run dev" {
		t.Fatalf("expected BgCmd=%q, got %q", "npm run dev", bg.BgCmd)
	}

	tc := Extract("TaskCreate",
		map[string]any{"subject": "Add tests"},
		map[string]any{"task": map[string]any{"id": "42"}},
		"/repo",
	)
	if tc.TaskID != "42" || tc.TaskSubject != "Add tests" || tc.Label != "#42 Add tests" {
		t.Fatalf("unexpected TaskCreate result: %+v", tc)
	}
}
