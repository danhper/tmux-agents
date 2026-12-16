package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/update"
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

func TestCLISelfUpdateDryRun(t *testing.T) {
	archiveName := fmt.Sprintf("tmux-agents-%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/danhper/tmux-agents/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(update.Release{
			TagName: "v9.9.9",
			HTMLURL: "https://github.com/danhper/tmux-agents/releases/tag/v9.9.9",
			Assets: []update.Asset{
				{Name: archiveName, BrowserDownloadURL: "https://example.invalid/" + archiveName},
				{Name: "checksums.txt", BrowserDownloadURL: "https://example.invalid/checksums.txt"},
			},
		})
	}))
	defer srv.Close()

	var out, errOut bytes.Buffer
	cmd := NewRootCmd(IO{
		In:     strings.NewReader(""),
		Out:    &out,
		ErrOut: &errOut,
		Getenv: func(k string) string {
			if k == "TMUX_AGENTS_UPDATE_API_URL" {
				return srv.URL
			}
			return ""
		},
	})
	cmd.SetArgs([]string{"self-update", "--dry-run", "--binary", "/tmp/fake-tmux-agents"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("self-update --dry-run failed: %v (stderr=%s)", err, errOut.String())
	}
	got := out.String()
	for _, want := range []string{"v9.9.9", archiveName, "/tmp/fake-tmux-agents", "Dry run:"} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in dry-run output:\n%s", want, got)
		}
	}
}

func TestCLISetupTelepane(t *testing.T) {
	cfgDir := t.TempDir()
	env := map[string]string{
		"XDG_RUNTIME_DIR": "/run/user/1000",
		"XDG_CONFIG_HOME": cfgDir,
		"TELEPANE_CONFIG": "",
	}
	run := func(args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmd := NewRootCmd(IO{In: strings.NewReader(""), Out: &out, ErrOut: &bytes.Buffer{}, Getenv: func(k string) string { return env[k] }})
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("cmd %v: %v", args, err)
		}
		return out.String()
	}

	printed := run("setup", "telepane")
	if !strings.Contains(printed, "[[mirror]]") || !strings.Contains(printed, `path = "/run/user/1000/tmux-agents"`) ||
		!strings.Contains(printed, "[inventory]\noptions = [\"@pane_role\"]") {
		t.Fatalf("unexpected block:\n%s", printed)
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "telepane", "config.toml")); err == nil {
		t.Fatal("printing must not write the config")
	}

	out := run("setup", "telepane", "--install")
	if !strings.Contains(out, "telepane service restart") {
		t.Fatalf("missing next step:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(cfgDir, "telepane", "config.toml"))
	if err != nil || !strings.Contains(string(data), `name = "tmux-agents"`) || !strings.Contains(string(data), `options = ["@pane_role"]`) {
		t.Fatalf("config not written: %v %s", err, data)
	}
	if again := run("setup", "telepane", "--install"); !strings.Contains(again, "nothing changed") {
		t.Fatalf("second install should be a no-op:\n%s", again)
	}
}
