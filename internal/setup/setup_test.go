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
