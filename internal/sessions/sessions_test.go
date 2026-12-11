package sessions

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestScannerAllFiveAgents(t *testing.T) {
	root := t.TempDir()

	// 1. Claude Code custom config dir
	claudeDir := filepath.Join(root, "claude-personal")
	mustMkdir(t, filepath.Join(claudeDir, "sessions"))
	mustMkdir(t, filepath.Join(claudeDir, "projects", "proj-a"))
	mustWrite(t, filepath.Join(claudeDir, "sessions", "1.json"), `{"sessionId":"cl-1","name":"Fallback"}`)
	mustWrite(t, filepath.Join(claudeDir, "projects", "proj-a", "cl-1.jsonl"),
		"{\"type\":\"ai-title\",\"aiTitle\":\"AI Title\"}\n{\"type\":\"custom-title\",\"customTitle\":\"Renamed Session\"}\n")

	// 2. Codex session_index.jsonl
	codexDir := filepath.Join(root, "codex")
	mustMkdir(t, codexDir)
	mustWrite(t, filepath.Join(codexDir, "session_index.jsonl"),
		"{\"id\":\"cx-1\",\"thread_name\":\"First\"}\n{\"id\":\"cx-1\",\"thread_name\":\"Latest Codex\"}\n")

	// 3. OpenCode SQLite DB
	ocDB := filepath.Join(root, "opencode.db")
	createSQLite(t, ocDB, `
		CREATE TABLE session (id TEXT, title TEXT);
		INSERT INTO session VALUES ('oc-1', 'Fix auth middleware');
		INSERT INTO session VALUES ('oc-2', 'New session - 2026-12-10T10:00:00Z');
	`)

	// 4. Agy SQLite DB
	agyDB := filepath.Join(root, "conversation_summaries.db")
	createSQLite(t, agyDB, `
		CREATE TABLE conversation_summaries (conversation_id TEXT, title TEXT);
		INSERT INTO conversation_summaries VALUES ('agy-1', 'Rewrite sidebar in Go');
	`)

	// 5. Cursor IDE SQLite + Cursor CLI JSONL
	cursorDB := filepath.Join(root, "state.vscdb")
	createSQLite(t, cursorDB, `
		CREATE TABLE composerHeaders (composerId TEXT, value BLOB);
		CREATE TABLE cursorDiskKV (key TEXT, value BLOB);
		INSERT INTO composerHeaders VALUES ('cur-ide', '{"name":"IDE Composer Title"}');
	`)
	cursorProjects := filepath.Join(root, "cursor-projects")
	mustMkdir(t, filepath.Join(cursorProjects, "repo-a", "agent-transcripts"))
	mustWrite(t, filepath.Join(cursorProjects, "repo-a", "agent-transcripts", "cur-cli.jsonl"),
		"{\"role\":\"user\",\"message\":{\"content\":\"Refactor router\"}}\n")

	sc := NewScanner()
	got := sc.Scan(Options{
		HomeDir:           root,
		Getenv:            func(string) string { return "" },
		ExtraClaudeDirs:   []string{claudeDir},
		CodexHome:         codexDir,
		OpenCodeDBPath:    ocDB,
		AgyDBPaths:        []string{agyDB},
		CursorStorePath:   cursorDB,
		CursorProjectsDir: cursorProjects,
	})

	checks := map[string]string{
		"cl-1":    "Renamed Session",
		"cx-1":    "Latest Codex",
		"oc-1":    "Fix auth middleware",
		"agy-1":   "Rewrite sidebar in Go",
		"cur-ide": "IDE Composer Title",
		"cur-cli": "Refactor router",
	}
	for id, want := range checks {
		if got[id] != want {
			t.Errorf("title[%q] = %q, want %q", id, got[id], want)
		}
	}
	if _, exists := got["oc-2"]; exists {
		t.Errorf("expected OpenCode placeholder title filtered out, got %q", got["oc-2"])
	}
}

func mustMkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func createSQLite(t *testing.T, path, schema string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
}
