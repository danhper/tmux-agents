package sessions

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/danhper/tmux-agents/internal/codexdaemon"
)

// Options allows overriding default discovery paths (mainly for testing).
type Options struct {
	HomeDir           string
	Getenv            func(string) string
	ExtraClaudeDirs   []string
	CodexHome         string
	OpenCodeDBPath    string
	AgyDBPaths        []string
	CursorStorePath   string
	CursorProjectsDir string
}

// Scanner aggregates persisted session titles across all 5 supported agents.
type Scanner struct {
	mu       sync.Mutex
	claude   *claudeScanner
	codex    *codexScanner
	opencode *openCodeScanner
	agy      *agyScanner
	cursor   *cursorScanner
}

// NewScanner initializes a stateful Scanner with per-agent incremental caches.
func NewScanner() *Scanner {
	return &Scanner{
		claude:   newClaudeScanner(),
		codex:    newCodexScanner(),
		opencode: newOpenCodeScanner(),
		agy:      newAgyScanner(),
		cursor:   newCursorScanner(),
	}
}

// Scan returns a map of sessionID -> sanitized display title across all agents.
func (s *Scanner) Scan(opts Options) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()

	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	home := opts.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}

	out := map[string]string{}

	// 1. Claude Code (~/.claude + custom @pane_claude_config_dir dirs)
	claudeDirs := make([]string, 0, 1+len(opts.ExtraClaudeDirs))
	if home != "" {
		claudeDirs = append(claudeDirs, filepath.Join(home, ".claude"))
	}
	if envDir := getenv("CLAUDE_CONFIG_DIR"); envDir != "" {
		claudeDirs = append(claudeDirs, envDir)
	}
	claudeDirs = append(claudeDirs, opts.ExtraClaudeDirs...)
	s.claude.scan(claudeDirs, out)

	// 2. Codex CLI (session_index.jsonl)
	codexHome := opts.CodexHome
	if codexHome == "" {
		codexHome = codexdaemon.CodexHome(getenv)
	}
	s.codex.scan(codexHome, out)

	// 3. OpenCode (opencode.db)
	ocDB := opts.OpenCodeDBPath
	if ocDB == "" {
		ocDB = defaultOpenCodeDB(getenv)
	}
	s.opencode.scan(ocDB, out)

	// 4. Antigravity / agy (conversation_summaries.db across default + Orca roots)
	agyDBs := opts.AgyDBPaths
	if len(agyDBs) == 0 {
		agyDBs = defaultAgySummaryDBs(home, getenv)
	}
	s.agy.scan(agyDBs, out)

	// 5. Cursor (IDE state.vscdb + CLI agent-transcripts)
	cursorStore := opts.CursorStorePath
	if cursorStore == "" {
		cursorStore = defaultCursorStorePath()
	}
	cursorProjects := opts.CursorProjectsDir
	if cursorProjects == "" {
		cursorProjects = defaultCursorProjectsDir(home)
	}
	s.cursor.scan(cursorStore, cursorProjects, out)

	return out
}
