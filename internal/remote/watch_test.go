package remote

import (
	"path/filepath"
	"testing"
	"time"
)

func waitEvent(t *testing.T, w *Watcher, what string) {
	t.Helper()
	select {
	case <-w.Events():
	case <-time.After(3 * time.Second):
		t.Fatalf("no event: %s", what)
	}
}

func drain(w *Watcher) {
	for {
		select {
		case <-w.Events():
		case <-time.After(150 * time.Millisecond):
			return
		}
	}
}

func TestWatchDirectoriesAppearLater(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "telepane")
	w, err := Watch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Close() }()

	// Unrelated activity next to the runtime directory is ignored.
	writeRaw(t, filepath.Join(parent, "other", "x"), "x")
	select {
	case <-w.Events():
		t.Fatal("unexpected event for unrelated parent change")
	case <-time.After(200 * time.Millisecond):
	}

	// The runtime directory and a host file appear later.
	writeJSON(t, filepath.Join(dir, "hosts", "atlas.json"), hostDoc("atlas", true))
	waitEvent(t, w, "runtime dir created")
	drain(w)

	// Changes to the hosts directory are now seen.
	writeJSON(t, filepath.Join(dir, "hosts", "atlas.json"), hostDoc("atlas", false))
	waitEvent(t, w, "host file rewritten")
	drain(w)

	// So is the mirror tree, including directories created after the watcher started.
	writeRaw(t, filepath.Join(dir, "mirror", "atlas", "tmux-agents", "k1", "panes", "_1.json"), "{}")
	waitEvent(t, w, "mirror tree created")
	drain(w)
	writeRaw(t, filepath.Join(dir, "mirror", "atlas", "tmux-agents", "k1", "panes", "_1.json"), `{"pane_id":"%1"}`)
	waitEvent(t, w, "mirror file rewritten")
}

func TestWatchExistingDirAndClose(t *testing.T) {
	dir := t.TempDir()
	writeJSON(t, filepath.Join(dir, "hosts", "a.json"), hostDoc("a", true))
	w, err := Watch(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(dir, "hosts", "a.json"), hostDoc("a", false))
	waitEvent(t, w, "existing hosts dir")
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
}
