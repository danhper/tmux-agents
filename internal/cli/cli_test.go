package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/danhper/tmux-agents/internal/state"
)

func TestCLIVersionSetupAndSetStatus(t *testing.T) {
	stateDir := t.TempDir()
	env := map[string]string{
		"TMUX_AGENTS_STATE_DIR": stateDir,
		"TMUX_PANE":             "%42",
	}
	getenv := func(k string) string { return env[k] }

	run := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		cmd := NewRootCmd(IO{
			In:     strings.NewReader(""),
			Out:    &out,
			ErrOut: &errOut,
			Getenv: getenv,
		})
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("cmd %v failed: %v (stderr=%s)", args, err, errOut.String())
		}
		return out.String()
	}

	if v := strings.TrimSpace(run("version")); v == "" {
		t.Fatal("expected non-empty version")
	}

	initConf := run("init", "--print")
	if !strings.Contains(initConf, "@sidebar_width") || !strings.Contains(initConf, "@agent_sidebar_bin") {
		t.Fatalf("unexpected init --print output: %q", initConf)
	}

	manifestOut := run("setup")
	var manifest map[string]any
	if err := json.Unmarshal([]byte(manifestOut), &manifest); err != nil {
		t.Fatalf("setup manifest invalid JSON: %v", err)
	}

	run("set-status", "running")
	st, err := state.Open(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	ps, err := st.ReadPane("%42")
	if err != nil || ps == nil || ps.Status != state.StatusRunning {
		t.Fatalf("expected status running, got ps=%+v err=%v", ps, err)
	}

	run("set-status", "clear")
	if ps, _ := st.ReadPane("%42"); ps != nil {
		t.Fatalf("expected cleared pane, got %+v", ps)
	}
}
