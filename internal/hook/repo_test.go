package hook

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danhper/tmux-agents/internal/gitinfo"
	"github.com/danhper/tmux-agents/internal/state"
)

func TestHookRecordsRepoOnlyWhenNeeded(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var probed []string
	branch := "main"
	env := map[string]string{
		"TMUX_PANE":            "%7",
		"TELEPANE_RUNTIME_DIR": t.TempDir(),
	}
	run := func(event, body string) {
		t.Helper()
		err := Run(context.Background(), Env{
			Store:  store,
			Getenv: func(k string) string { return env[k] },
			Now:    func() time.Time { return time.Unix(3000, 0) },
			Stdin:  strings.NewReader(body),
			ProbeRepo: func(_ context.Context, dir string) gitinfo.RepoIdentity {
				probed = append(probed, dir)
				return gitinfo.RepoIdentity{GroupKey: "/src/api", GroupName: "api", Branch: branch, IsWorktree: strings.HasSuffix(dir, "-wt")}
			},
		}, "claude", event)
		if err != nil {
			t.Fatalf("Run(%s): %v", event, err)
		}
	}

	run("session-start", `{"cwd":"/src/api","session_id":"s1","source":"startup"}`)
	ps, _ := store.ReadPane("%7")
	if ps == nil || ps.RepoKey != "/src/api" || ps.RepoName != "api" || ps.Branch != "main" || ps.RepoCwd != "/src/api" {
		t.Fatalf("repo fields not recorded: %+v", ps)
	}
	if len(probed) != 1 {
		t.Fatalf("expected 1 probe, got %v", probed)
	}

	// Events that do not start a turn and keep the cwd must not probe again.
	run("stop", `{"cwd":"/src/api","session_id":"s1"}`)
	run("notification", `{"cwd":"/src/api","session_id":"s1","message":"x"}`)
	if len(probed) != 1 {
		t.Fatalf("unchanged cwd re-probed: %v", probed)
	}

	// A new turn re-probes so a branch switch is picked up.
	branch = "feat/x"
	run("user-prompt-submit", `{"cwd":"/src/api","session_id":"s1","prompt":"go"}`)
	ps, _ = store.ReadPane("%7")
	if len(probed) != 2 || ps.Branch != "feat/x" {
		t.Fatalf("expected re-probe on prompt, probed=%v state=%+v", probed, ps)
	}

	// A cwd change re-probes even on a non-turn event.
	run("cwd-changed", `{"cwd":"/src/api-wt","session_id":"s1"}`)
	ps, _ = store.ReadPane("%7")
	if len(probed) != 3 || probed[2] != "/src/api-wt" || !ps.IsWorktree || ps.RepoCwd != "/src/api-wt" {
		t.Fatalf("expected re-probe on cwd change, probed=%v state=%+v", probed, ps)
	}
}

func TestHookSkipsRepoProbeWithoutTelepane(t *testing.T) {
	store, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	env := map[string]string{
		"TMUX_PANE":            "%8",
		"TELEPANE_RUNTIME_DIR": filepath.Join(base, "no-runtime"),
		"TELEPANE_CONFIG":      filepath.Join(base, "no-config.toml"),
	}
	probed := 0
	for _, ev := range []struct{ name, body string }{
		{"session-start", `{"cwd":"/src/api","session_id":"s1","source":"startup"}`},
		{"user-prompt-submit", `{"cwd":"/src/api","session_id":"s1","prompt":"go"}`},
		{"cwd-changed", `{"cwd":"/src/other","session_id":"s1"}`},
	} {
		err := Run(context.Background(), Env{
			Store:  store,
			Getenv: func(k string) string { return env[k] },
			Now:    func() time.Time { return time.Unix(3000, 0) },
			Stdin:  strings.NewReader(ev.body),
			ProbeRepo: func(_ context.Context, _ string) gitinfo.RepoIdentity {
				probed++
				return gitinfo.RepoIdentity{GroupKey: "/src/api", GroupName: "api", Branch: "main"}
			},
		}, "claude", ev.name)
		if err != nil {
			t.Fatalf("Run(%s): %v", ev.name, err)
		}
	}
	if probed != 0 {
		t.Fatalf("expected 0 git probes without telepane, got %d", probed)
	}
	ps, _ := store.ReadPane("%8")
	if ps == nil || ps.RepoKey != "" || ps.RepoName != "" || ps.RepoCwd != "" {
		t.Fatalf("expected empty repo fields, got %+v", ps)
	}
}
