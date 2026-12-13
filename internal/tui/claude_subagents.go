package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/danhper/tmux-agents/internal/state"
)

type claudeSubagentMeta struct {
	Finished bool `json:"finished"`
}

// reconcileClaudeSubagents checks Claude Code's per-subagent metadata files
// (`agent-<id>.meta.json`) and removes any subagents marked `"finished": true`
// whose SubagentStop hook was missed (e.g., due to crashes, timeouts, or
// pre-fix stale state). If pruning empties the subagent list while the parent
// turn is already done, the pane transitions back to idle.
func reconcileClaudeSubagents(store *state.Store, paneID string, ps *state.PaneState) {
	if store == nil || ps == nil || ps.Agent != state.AgentClaude || len(ps.Subagents) == 0 {
		return
	}
	subagentsDir := findClaudeSubagentsDir(ps)
	if subagentsDir == "" {
		return
	}

	finished := map[string]int64{}
	for _, sa := range ps.Subagents {
		if sa.ID == "" {
			continue
		}
		if isClaudeSubagentFinished(subagentsDir, sa) {
			finished[sa.ID] = sa.StartedAt
		}
	}
	if len(finished) == 0 {
		return
	}

	updated, err := store.UpdatePane(paneID, func(p *state.PaneState) {
		if len(p.Subagents) == 0 {
			return
		}
		next := p.Subagents[:0]
		for _, sa := range p.Subagents {
			if startedAt, ok := finished[sa.ID]; ok && sa.StartedAt == startedAt {
				continue
			}
			next = append(next, sa)
		}
		p.Subagents = next
		if len(p.Subagents) == 0 {
			if p.PendingWorktreeRemove {
				p.Worktree = nil
				p.PendingWorktreeRemove = false
			}
			if !p.ParentRunning && p.Status == state.StatusRunning {
				p.Status = state.StatusIdle
				p.StartedAt = 0
			}
		}
	})
	if err == nil && updated != nil {
		*ps = *updated
	}
}

func findClaudeSubagentsDir(ps *state.PaneState) string {
	if ps == nil {
		return ""
	}
	if tp := strings.TrimSpace(ps.TranscriptPath); tp != "" {
		dir := filepath.Join(strings.TrimSuffix(tp, ".jsonl"), "subagents")
		if isDir(dir) {
			return dir
		}
	}
	sessionID := strings.TrimSpace(ps.SessionID)
	if !isSafePathToken(sessionID) {
		return ""
	}
	cfgDir := strings.TrimSpace(ps.ClaudeConfigDir)
	if cfgDir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return ""
		}
		cfgDir = filepath.Join(home, ".claude")
	}
	projectsDir := filepath.Join(cfgDir, "projects")

	candidates := make([]string, 0, 2)
	if ps.Cwd != "" {
		candidates = append(candidates, encodeClaudeProjectDir(ps.Cwd))
	}
	if ps.Worktree != nil && ps.Worktree.OriginalRepoDir != "" && ps.Worktree.OriginalRepoDir != ps.Cwd {
		candidates = append(candidates, encodeClaudeProjectDir(ps.Worktree.OriginalRepoDir))
	}
	for _, proj := range candidates {
		dir := filepath.Join(projectsDir, proj, sessionID, "subagents")
		if isDir(dir) {
			return dir
		}
	}

	entries, err := os.ReadDir(projectsDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(projectsDir, entry.Name(), sessionID, "subagents")
		if isDir(dir) {
			return dir
		}
	}
	return ""
}

func isClaudeSubagentFinished(subagentsDir string, sa state.Subagent) bool {
	if !isSafePathToken(sa.ID) {
		return false
	}
	path := filepath.Join(subagentsDir, "agent-"+sa.ID+".meta.json")
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if sa.StartedAt > 0 && info.ModTime().Unix() < sa.StartedAt {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var meta claudeSubagentMeta
	if json.Unmarshal(data, &meta) != nil {
		return false
	}
	return meta.Finished
}

func encodeClaudeProjectDir(cwd string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, cwd)
}

func isSafePathToken(s string) bool {
	return s != "" && !strings.ContainsAny(s, "/\\") && s != "." && s != ".." && !strings.Contains(s, "..")
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
