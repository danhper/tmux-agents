package proc

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
)

// Entry represents a single process from `ps -eo pid=,ppid=,comm=,args=`.
type Entry struct {
	PID  int
	PPID int
	Comm string
	Args string
}

// Snapshot holds a process table indexed for fast tree walks.
type Snapshot struct {
	byPID    map[int]Entry
	children map[int][]int
}

// TakeSnapshot runs `ps -eo pid=,ppid=,comm=,args=` once and builds a process tree.
func TakeSnapshot(ctx context.Context) (*Snapshot, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "ps", "-eo", "pid=,ppid=,comm=,args=")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return ParsePS(stdout.String()), nil
}

// ParsePS parses `ps -eo pid=,ppid=,comm=,args=` output into a Snapshot.
func ParsePS(output string) *Snapshot {
	snap := &Snapshot{
		byPID:    make(map[int]Entry),
		children: make(map[int][]int),
	}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		pidStr, rest, ok := cutField(line)
		if !ok {
			continue
		}
		ppidStr, rest, ok := cutField(rest)
		if !ok {
			continue
		}
		comm, args, _ := cutField(rest)
		pid, err1 := strconv.Atoi(pidStr)
		ppid, err2 := strconv.Atoi(ppidStr)
		if err1 != nil || err2 != nil {
			continue
		}
		e := Entry{
			PID:  pid,
			PPID: ppid,
			Comm: comm,
			Args: strings.TrimSpace(args),
		}
		snap.byPID[pid] = e
		snap.children[ppid] = append(snap.children[ppid], pid)
	}
	return snap
}

func cutField(s string) (field, rest string, ok bool) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", "", false
	}
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, "", true
	}
	return s[:i], strings.TrimLeft(s[i:], " \t"), true
}

// Descendants returns rootPID and all of its descendant PIDs in BFS order.
func (s *Snapshot) Descendants(rootPID int) []int {
	if s == nil || rootPID <= 0 {
		return nil
	}
	out := []int{rootPID}
	seen := map[int]bool{rootPID: true}
	for i := 0; i < len(out); i++ {
		cur := out[i]
		for _, child := range s.children[cur] {
			if !seen[child] {
				seen[child] = true
				out = append(out, child)
			}
		}
	}
	return out
}

// IsDescendant reports whether pid equals ancestorPID or has ancestorPID as an ancestor.
func (s *Snapshot) IsDescendant(ancestorPID, pid int) bool {
	if s == nil || ancestorPID <= 0 || pid <= 0 {
		return false
	}
	cur := pid
	seen := map[int]bool{}
	for cur > 0 && !seen[cur] {
		if cur == ancestorPID {
			return true
		}
		seen[cur] = true
		e, ok := s.byPID[cur]
		if !ok || e.PPID == cur {
			break
		}
		cur = e.PPID
	}
	return false
}

// DetectAgent walks rootPID's process subtree and identifies a live supported agent.
// Returns AgentUnknown if only `claude rc` / `claude remote-control` is running.
func (s *Snapshot) DetectAgent(rootPID int) state.AgentType {
	if s == nil || rootPID <= 0 {
		return state.AgentUnknown
	}
	for _, pid := range s.Descendants(rootPID) {
		e, ok := s.byPID[pid]
		if !ok {
			continue
		}
		if ag := classifyEntry(e); ag != state.AgentUnknown {
			return ag
		}
	}
	return state.AgentUnknown
}

// HasClaudeRemoteControl reports whether rootPID's subtree runs `claude rc` / `claude remote-control`
// without an interactive `claude` parent above it.
func (s *Snapshot) HasClaudeRemoteControl(rootPID int) bool {
	if s == nil || rootPID <= 0 {
		return false
	}
	// BFS from rootPID, pruning subtrees rooted at normal interactive `claude`.
	queue := []int{rootPID}
	seen := map[int]bool{rootPID: true}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if e, ok := s.byPID[pid]; ok {
			if isClaudeRemoteControlEntry(e) {
				return true
			}
			if isInteractiveClaudeEntry(e) {
				continue
			}
		}
		for _, child := range s.children[pid] {
			if !seen[child] {
				seen[child] = true
				queue = append(queue, child)
			}
		}
	}
	return false
}

// HasCodexDaemonClient reports whether rootPID's subtree runs a live Codex process
// without `--no-daemon`.
func (s *Snapshot) HasCodexDaemonClient(rootPID int) bool {
	if s == nil || rootPID <= 0 {
		return false
	}
	for _, pid := range s.Descendants(rootPID) {
		e, ok := s.byPID[pid]
		if !ok {
			continue
		}
		if classifyEntry(e) == state.AgentCodex {
			tokens := strings.Fields(e.Args)
			embedded := false
			for _, tok := range tokens {
				if tok == "--no-daemon" {
					embedded = true
					break
				}
			}
			if !embedded {
				return true
			}
		}
	}
	return false
}

// InferPermissionMode inspects CLI flags in rootPID's subtree for agents that don't
// report permission_mode in hook payloads (codex, cursor, agy).
func (s *Snapshot) InferPermissionMode(rootPID int, agent state.AgentType) state.PermissionMode {
	if s == nil || rootPID <= 0 {
		return state.PermDefault
	}
	for _, pid := range s.Descendants(rootPID) {
		e, ok := s.byPID[pid]
		if !ok {
			continue
		}
		if classifyEntry(e) != agent {
			continue
		}
		tokens := strings.Fields(e.Args)
		switch agent {
		case state.AgentCodex:
			for _, tok := range tokens {
				switch tok {
				case "--yolo", "--dangerously-bypass-approvals-and-sandbox":
					return state.PermBypassPermissions
				case "--full-auto":
					return state.PermAuto
				}
			}
		case state.AgentCursor:
			var mode state.PermissionMode
			for i := 0; i < len(tokens); i++ {
				tok := tokens[i]
				switch {
				case tok == "-f" || tok == "--force" || tok == "--yolo":
					return state.PermBypassPermissions
				case tok == "--auto-review":
					mode = state.PermAuto
				case tok == "--plan" || tok == "--mode=plan":
					mode = state.PermPlan
				case tok == "--mode" && i+1 < len(tokens) && tokens[i+1] == "plan":
					mode = state.PermPlan
					i++
				}
			}
			if mode != "" {
				return mode
			}
		case state.AgentAgy:
			// Use the last --mode flag when agy is given several.
			var mode state.PermissionMode
			for i := 0; i < len(tokens); i++ {
				tok := tokens[i]
				switch {
				case tok == "--dangerously-skip-permissions":
					return state.PermBypassPermissions
				case strings.HasPrefix(tok, "--mode="):
					mode = parseAgyMode(strings.TrimPrefix(tok, "--mode="))
				case tok == "--mode" && i+1 < len(tokens):
					mode = parseAgyMode(tokens[i+1])
					i++
				}
			}
			if mode != "" {
				return mode
			}
		}
	}
	return state.PermDefault
}

func parseAgyMode(raw string) state.PermissionMode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "plan":
		return state.PermPlan
	case "auto":
		return state.PermAuto
	case "accept-edits", "acceptedits":
		return state.PermAcceptEdits
	default:
		return state.PermDefault
	}
}

// HasBgCommand checks if a background command string appears in any descendant process's args
// at a token boundary.
func (s *Snapshot) HasBgCommand(rootPID int, bgCmd string) bool {
	if s == nil || rootPID <= 0 {
		return false
	}
	bgCmd = strings.TrimSpace(bgCmd)
	if bgCmd == "" {
		return false
	}
	firstTok := strings.Fields(bgCmd)[0]
	for _, pid := range s.Descendants(rootPID) {
		e, ok := s.byPID[pid]
		if !ok {
			continue
		}
		if strings.Contains(e.Args, bgCmd) {
			return true
		}
		for _, tok := range strings.Fields(e.Args) {
			if tok == firstTok || filepath.Base(tok) == firstTok {
				return true
			}
		}
	}
	return false
}

func argv0Base(args string) string {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return ""
	}
	return strings.TrimPrefix(filepath.Base(fields[0]), "-")
}

func isClaudeRemoteControlEntry(e Entry) bool {
	if !isClaudeBinary(e) {
		return false
	}
	fields := strings.Fields(e.Args)
	for _, f := range fields[1:] {
		if strings.HasPrefix(f, "-") {
			continue
		}
		return f == "rc" || f == "remote-control"
	}
	return false
}

func isInteractiveClaudeEntry(e Entry) bool {
	return isClaudeBinary(e) && !isClaudeRemoteControlEntry(e)
}

func isClaudeBinary(e Entry) bool {
	comm := strings.ToLower(filepath.Base(e.Comm))
	arg0 := strings.ToLower(argv0Base(e.Args))
	return comm == "claude" || arg0 == "claude"
}

func classifyEntry(e Entry) state.AgentType {
	comm := strings.ToLower(filepath.Base(e.Comm))
	arg0 := strings.ToLower(argv0Base(e.Args))

	if isClaudeBinary(e) {
		if isClaudeRemoteControlEntry(e) {
			return state.AgentUnknown
		}
		return state.AgentClaude
	}
	if comm == "codex" || arg0 == "codex" {
		return state.AgentCodex
	}
	if comm == "opencode" || arg0 == "opencode" {
		return state.AgentOpenCode
	}
	if comm == "cursor-agent" || arg0 == "cursor-agent" || arg0 == "agent" {
		return state.AgentCursor
	}
	if comm == "agy" || arg0 == "agy" {
		return state.AgentAgy
	}
	// Handle node/bun/env wrappers (e.g. `node /path/to/codex ...` or `node .../cursor-agent`)
	fields := strings.Fields(e.Args)
	if len(fields) >= 2 && (arg0 == "node" || arg0 == "bun" || arg0 == "env") {
		second := strings.ToLower(filepath.Base(fields[1]))
		switch {
		case second == "claude" && !isClaudeRemoteControlEntry(e):
			return state.AgentClaude
		case second == "codex":
			return state.AgentCodex
		case second == "opencode":
			return state.AgentOpenCode
		case second == "cursor-agent":
			return state.AgentCursor
		case second == "agy":
			return state.AgentAgy
		}
	}
	return state.AgentUnknown
}
