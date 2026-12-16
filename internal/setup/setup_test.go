package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallAllFiveAgentsIdempotentAndPreservesExisting(t *testing.T) {
	home := t.TempDir()
	opts := Options{
		HomeDir: home,
		Getenv:  func(string) string { return "" },
		Binary:  "/usr/local/bin/tmux-agents",
	}

	// Pre-seed Claude settings with an unrelated hook to verify additive merge.
	claudeDir := filepath.Join(home, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	seed := `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo custom"}]}]}}`
	if err := os.WriteFile(filepath.Join(claudeDir, "settings.json"), []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, agent := range []string{"claude", "codex", "cursor", "agy", "opencode"} {
		path1, err := Install(agent, opts)
		if err != nil {
			t.Fatalf("Install(%s) #1: %v", agent, err)
		}
		data1, err := os.ReadFile(path1)
		if err != nil {
			t.Fatalf("read %s: %v", path1, err)
		}
		// Second install must be idempotent.
		path2, err := Install(agent, opts)
		if err != nil || path2 != path1 {
			t.Fatalf("Install(%s) #2: path=%q err=%v", agent, path2, err)
		}
		data2, err := os.ReadFile(path2)
		if err != nil {
			t.Fatal(err)
		}
		if string(data1) != string(data2) {
			t.Fatalf("Install(%s) not idempotent:\nfirst:\n%s\nsecond:\n%s", agent, data1, data2)
		}
	}

	// Verify Claude kept custom hook and created .bak.
	claudeBytes, _ := os.ReadFile(filepath.Join(claudeDir, "settings.json"))
	if !strings.Contains(string(claudeBytes), "echo custom") {
		t.Fatalf("existing claude hook was clobbered:\n%s", claudeBytes)
	}
	if _, err := os.Stat(filepath.Join(claudeDir, "settings.json.bak")); err != nil {
		t.Fatalf("expected .bak file for claude settings: %v", err)
	}

	// Verify Codex enabled codex_hooks in config.toml.
	codexCfg, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if err != nil || !strings.Contains(string(codexCfg), "codex_hooks = true") {
		t.Fatalf("expected codex_hooks=true in config.toml, err=%v content=%q", err, string(codexCfg))
	}

	// Verify Codex daemon title setup.
	if _, err := SetupCodexDaemon(opts); err != nil {
		t.Fatalf("SetupCodexDaemon: %v", err)
	}
	codexCfg, _ = os.ReadFile(filepath.Join(home, ".codex", "config.toml"))
	if !strings.Contains(string(codexCfg), "thread-id") {
		t.Fatalf("expected thread-id in config.toml:\n%s", codexCfg)
	}

	// Verify OpenCode embedded plugin written.
	ocPlugin, err := os.ReadFile(filepath.Join(home, ".config", "opencode", "plugins", "tmux-agents", "tui.js"))
	if err != nil || !strings.Contains(string(ocPlugin), `export default { id: "tmux-agents", setup }`) {
		t.Fatalf("unexpected opencode plugin: err=%v len=%d", err, len(ocPlugin))
	}

	// Verify manifest parses cleanly as JSON.
	manifest, err := Manifest(opts)
	if err != nil {
		t.Fatalf("Manifest: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(manifest, &parsed); err != nil {
		t.Fatalf("invalid manifest JSON: %v", err)
	}
}

func TestInstallReplacesStaleBinaryAndDeduplicates(t *testing.T) {
	home := t.TempDir()
	getenv := func(string) string { return "" }

	// Seed Codex with an unrelated hook using shell operators, a duplicate stale tmux-agents entry,
	// and a custom wrapper hook that should not be touched.
	codexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	orcaCmd := `if [ -n "${ORCA-}" ] && [ -f /tmp/hook.sh ]; then /bin/sh /tmp/hook.sh >/dev/null 2>&1; fi`
	wrapperCmd := `echo wrapped && /old/bin/tmux-agents hook codex stop`
	codexSeed := map[string]any{
		"hooks": map[string]any{
			"Stop": []any{
				map[string]any{
					"hooks": []any{
						map[string]any{"type": "command", "command": orcaCmd},
					},
				},
				map[string]any{
					"hooks": []any{
						map[string]any{"type": "command", "command": "/old/go/bin/tmux-agents hook codex stop"},
					},
				},
				map[string]any{
					"hooks": []any{
						map[string]any{"type": "command", "command": `'/old path/tmux-agents' hook codex stop`},
						map[string]any{"type": "command", "command": wrapperCmd},
					},
				},
			},
		},
	}
	seedBytes, err := marshalJSONIndent(codexSeed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "hooks.json"), seedBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// First install with binary A across all JSON-hook agents, then reinstall with binary B (with spaces).
	binA := "/old/go/bin/tmux-agents"
	binB := "/Users/test user/.local/bin/tmux-agents"
	for _, agent := range []string{"claude", "codex", "cursor", "agy"} {
		if _, err := Install(agent, Options{HomeDir: home, Getenv: getenv, Binary: binA}); err != nil {
			t.Fatalf("Install(%s, binA): %v", agent, err)
		}
		path, err := Install(agent, Options{HomeDir: home, Getenv: getenv, Binary: binB})
		if err != nil {
			t.Fatalf("Install(%s, binB): %v", agent, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		content := string(data)
		if strings.Contains(content, "/old/go/bin/tmux-agents") && agent != "codex" {
			t.Fatalf("%s still contains stale binary path:\n%s", agent, content)
		}
		if strings.Contains(content, `'/old path/tmux-agents'`) {
			t.Fatalf("%s still contains quoted stale binary path:\n%s", agent, content)
		}
		if !strings.Contains(content, `'/Users/test user/.local/bin/tmux-agents' hook`) {
			t.Fatalf("%s missing updated binary path:\n%s", agent, content)
		}
	}

	// Reinstall Codex with a clean path and verify exact hook list and no HTML escaping.
	binC := "/Users/daniel/.local/bin/tmux-agents"
	codexPath, err := Install("codex", Options{HomeDir: home, Getenv: getenv, Binary: binC})
	if err != nil {
		t.Fatalf("Install(codex, binC): %v", err)
	}
	codexBytes, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	codexContent := string(codexBytes)
	if strings.Contains(codexContent, `\u0026`) || strings.Contains(codexContent, `\u003e`) || strings.Contains(codexContent, `\u003c`) {
		t.Fatalf("codex hooks.json should not HTML-escape shell operators:\n%s", codexContent)
	}
	if !strings.Contains(codexContent, `&&`) || !strings.Contains(codexContent, `>/dev/null 2>&1`) {
		t.Fatalf("codex hooks.json lost unescaped shell operators:\n%s", codexContent)
	}
	if strings.Count(codexContent, "/Users/daniel/.local/bin/tmux-agents hook codex stop") != 1 {
		t.Fatalf("expected exactly one updated codex stop hook:\n%s", codexContent)
	}
	if !strings.Contains(codexContent, wrapperCmd) {
		t.Fatalf("custom wrapper command was clobbered:\n%s", codexContent)
	}

	// Verify Cursor flat hook list has no duplicates after reinstalling with a new binary.
	cursorPath, err := Install("cursor", Options{HomeDir: home, Getenv: getenv, Binary: binC})
	if err != nil {
		t.Fatalf("Install(cursor, binC): %v", err)
	}
	cursorBytes, err := os.ReadFile(cursorPath)
	if err != nil {
		t.Fatal(err)
	}
	var cursorDoc struct {
		Hooks map[string][]map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal(cursorBytes, &cursorDoc); err != nil {
		t.Fatal(err)
	}
	for trigger, entries := range cursorDoc.Hooks {
		if len(entries) != 1 {
			t.Fatalf("cursor trigger %s has %d entries, want 1: %+v", trigger, len(entries), entries)
		}
		got, _ := entries[0]["command"].(string)
		if !strings.HasPrefix(got, binC+" hook cursor ") {
			t.Fatalf("cursor trigger %s has unexpected command %q", trigger, got)
		}
	}
}

func telepaneOpts(t *testing.T) (Options, string) {
	t.Helper()
	home := t.TempDir()
	env := map[string]string{
		"XDG_RUNTIME_DIR": "/run/user/1000",
		"XDG_CONFIG_HOME": filepath.Join(home, "cfg"),
	}
	return Options{HomeDir: home, Getenv: func(k string) string { return env[k] }}, filepath.Join(home, "cfg", "telepane", "config.toml")
}

func TestTelepaneMirrorBlock(t *testing.T) {
	opts, _ := telepaneOpts(t)
	want := "[[mirror]]\nname = \"tmux-agents\"\npath = \"/run/user/1000/tmux-agents\"\ninclude = [\"*/panes/*.json\", \"*/activity/*.jsonl\"]\n"
	if got := TelepaneMirrorBlock(opts); got != want {
		t.Fatalf("block:\n%s\nwant:\n%s", got, want)
	}
}

func TestTelepaneConfigPathPrecedence(t *testing.T) {
	opts := Options{HomeDir: "/h", Getenv: func(k string) string {
		return map[string]string{"TELEPANE_CONFIG": "/x/t.toml", "XDG_CONFIG_HOME": "/xdg"}[k]
	}}
	if got := TelepaneConfigPath(opts); got != "/x/t.toml" {
		t.Fatalf("override: %s", got)
	}
	opts.Getenv = func(k string) string { return map[string]string{"XDG_CONFIG_HOME": "/xdg"}[k] }
	if got := TelepaneConfigPath(opts); got != "/xdg/telepane/config.toml" {
		t.Fatalf("xdg: %s", got)
	}
	opts.Getenv = func(string) string { return "" }
	if got := TelepaneConfigPath(opts); got != "/h/.config/telepane/config.toml" {
		t.Fatalf("home: %s", got)
	}
}

func TestInstallTelepaneCreatesAndIsIdempotent(t *testing.T) {
	opts, cfg := telepaneOpts(t)
	res, err := InstallTelepane(opts)
	if err != nil || !res.AddedMirror || !res.AddedInventory || res.ManualInventory || res.Path != cfg {
		t.Fatalf("first install: %+v %v", res, err)
	}
	data, _ := os.ReadFile(cfg)
	if want := TelepaneInventoryBlock() + "\n" + TelepaneMirrorBlock(opts); string(data) != want {
		t.Fatalf("created file:\n%s\nwant:\n%s", data, want)
	}
	if _, err := os.Stat(cfg + ".bak"); err == nil {
		t.Fatal("no .bak expected for a new file")
	}
	res, err = InstallTelepane(opts)
	if err != nil || res.Changed() || res.ManualInventory {
		t.Fatalf("second install: %+v %v", res, err)
	}
	if again, _ := os.ReadFile(cfg); string(again) != string(data) {
		t.Fatalf("file changed on second install:\n%s", again)
	}
}

func TestTelepaneInventoryBlock(t *testing.T) {
	if got, want := TelepaneInventoryBlock(), "[inventory]\noptions = [\"@pane_role\"]\n"; got != want {
		t.Fatalf("block:\n%s\nwant:\n%s", got, want)
	}
}

func seedTelepaneConfig(t *testing.T, cfg, seed string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstallTelepanePreservesExistingContent(t *testing.T) {
	opts, cfg := telepaneOpts(t)
	seed := "# my telepane\nlisten = \"0.0.0.0:29808\"\n\n[[mirror]]\nname = \"notes\"\npath = \"/home/u/notes\"\ninclude = [\"*.md\"]"
	seedTelepaneConfig(t, cfg, seed)
	if res, err := InstallTelepane(opts); err != nil || !res.AddedMirror || !res.AddedInventory {
		t.Fatalf("install: %+v %v", res, err)
	}
	got, _ := os.ReadFile(cfg)
	if want := seed + "\n\n" + TelepaneInventoryBlock() + "\n" + TelepaneMirrorBlock(opts); string(got) != want {
		t.Fatalf("existing content not preserved:\n%s", got)
	}
	bak, err := os.ReadFile(cfg + ".bak")
	if err != nil || string(bak) != seed {
		t.Fatalf("bad backup: %v %q", err, bak)
	}
}

// A config written by an earlier version has the mirror and no [inventory] table.
func TestInstallTelepaneAddsInventoryToAnOlderConfig(t *testing.T) {
	opts, cfg := telepaneOpts(t)
	seed := TelepaneMirrorBlock(opts)
	seedTelepaneConfig(t, cfg, seed)
	res, err := InstallTelepane(opts)
	if err != nil || res.AddedMirror || !res.AddedInventory || res.ManualInventory {
		t.Fatalf("install: %+v %v", res, err)
	}
	got, _ := os.ReadFile(cfg)
	if want := seed + "\n" + TelepaneInventoryBlock(); string(got) != want {
		t.Fatalf("file:\n%s\nwant:\n%s", got, want)
	}
	if res, err = InstallTelepane(opts); err != nil || res.Changed() {
		t.Fatalf("second install: %+v %v", res, err)
	}
}

func TestInstallTelepaneLeavesAnExistingInventoryTableAlone(t *testing.T) {
	opts, cfg := telepaneOpts(t)
	for name, tc := range map[string]struct {
		inventory string
		manual    bool
	}{
		"publishes the role":      {"[inventory]\noptions = [\"@other\", \"@pane_role\"]\n", false},
		"publishes other options": {"[inventory]\noptions = [\"@other\"]\n", true},
		"has no options":          {"[inventory]\n", true},
	} {
		seed := tc.inventory + "\n" + TelepaneMirrorBlock(opts)
		seedTelepaneConfig(t, cfg, seed)
		res, err := InstallTelepane(opts)
		if err != nil || res.Changed() || res.ManualInventory != tc.manual {
			t.Errorf("%s: %+v %v", name, res, err)
		}
		if got, _ := os.ReadFile(cfg); string(got) != seed {
			t.Errorf("%s: file changed:\n%s", name, got)
		}
	}
}
