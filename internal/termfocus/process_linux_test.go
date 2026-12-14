package termfocus

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLinuxProcHelpers(t *testing.T) {
	p, parent, ok := parseStat(42, "42 (tmux: client (1)) S 300 42 42 0 -1")
	if !ok || parent != 300 || p != (Process{PID: 42, Name: "tmux: client (1)"}) {
		t.Fatalf("parseStat = %+v, parent=%d, ok=%v", p, parent, ok)
	}
	if _, _, ok := parseStat(42, "42 (short)"); ok {
		t.Fatal("expected short stat line to fail")
	}

	self, _, ok := readProcess(os.Getpid())
	if !ok || self.PID != os.Getpid() || self.Name == "" {
		t.Fatalf("readProcess(self) = %+v, ok=%v", self, ok)
	}
	if executable(os.Getpid()) == "" {
		t.Fatal("expected non-empty executable for current process")
	}

	root := t.TempDir()
	orig := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = orig })

	if err := os.MkdirAll(filepath.Join(root, "77"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "77", "environ"), []byte("HYPRLAND_INSTANCE_SIGNATURE=abc\x00KITTY_PID=300\x00"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := readProcessEnv(77)
	if env["HYPRLAND_INSTANCE_SIGNATURE"] != "abc" || env["KITTY_PID"] != "300" {
		t.Fatalf("readProcessEnv = %+v", env)
	}
}
