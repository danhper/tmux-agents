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
	cmd := exec.CommandContext(ctx, "ps", "-ww", "-eo", "pid=,ppid=,comm=,args=")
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

// Ancestors returns the top-down ancestor chain for pid.
// When rootPID > 0, it returns the chain from rootPID down to pid (or nil if pid is not a descendant of rootPID).
// When rootPID <= 0, it walks up to PID 1, stopping before any tmux server process.
func (s *Snapshot) Ancestors(rootPID, pid int) []Entry {
	if s == nil || pid <= 0 {
		return nil
	}
	var rev []Entry
	seen := map[int]bool{}
	cur := pid
	reachedRoot := rootPID <= 0
	for cur > 0 && !seen[cur] {
		seen[cur] = true
		e, ok := s.byPID[cur]
		if !ok {
			break
		}
		if rootPID <= 0 && isTmuxProcess(e) {
			break
		}
		rev = append(rev, e)
		if rootPID > 0 && cur == rootPID {
			reachedRoot = true
			break
		}
		if e.PPID == cur || (rootPID <= 0 && e.PPID <= 1) {
			break
		}
		cur = e.PPID
	}
	if !reachedRoot || len(rev) == 0 {
		return nil
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// IsNestedAgent reports whether pid runs inside a subprocess agent below a higher-level
// agent process within rootPID's subtree (or up to the tmux server when rootPID <= 0).
func (s *Snapshot) IsNestedAgent(rootPID, pid int, hookAgent state.AgentType) bool {
	return IsNestedAgentChain(s.Ancestors(rootPID, pid), hookAgent)
}

// IsNestedAgentChain reports whether a top-down ancestor chain belongs to a subprocess agent
// running beneath a higher-level agent process.
//
// Direct runtime/shell wrappers launching the same agent binary (e.g. `node /.../codex` -> `codex`)
// are treated as part of a single top-level agent instance rather than a nested subprocess agent.
func IsNestedAgentChain(chain []Entry, hookAgent state.AgentType) bool {
	topIdx := -1
	topAgent := state.AgentUnknown
	for i, e := range chain {
		if ag := classifyEntry(e); ag != state.AgentUnknown {
			topIdx = i
			topAgent = ag
			break
		}
	}
	if topIdx < 0 {
		return false
	}
	if hookAgent != state.AgentUnknown && topAgent != hookAgent {
		return true
	}
	inWrapperChain := isAgentWrapper(chain[topIdx])
	for i := topIdx + 1; i < len(chain); i++ {
		ag := classifyEntry(chain[i])
		if ag == state.AgentUnknown {
			inWrapperChain = false
			continue
		}
		if ag != topAgent {
			return true
		}
		if !inWrapperChain {
			return true
		}
		inWrapperChain = isAgentWrapper(chain[i])
	}
	return false
}

// topAgentChain finds the highest agent process in rootPID's subtree (via BFS) and
// includes any direct wrapper-to-binary children of the same agent immediately beneath it,
// without descending across non-agent processes or into nested subprocess agents.
func (s *Snapshot) topAgentChain(rootPID int) ([]Entry, state.AgentType) {
	if s == nil || rootPID <= 0 {
		return nil, state.AgentUnknown
	}
	var top Entry
	topAgent := state.AgentUnknown
	for _, pid := range s.Descendants(rootPID) {
		e, ok := s.byPID[pid]
		if !ok {
			continue
		}
		if ag := classifyEntry(e); ag != state.AgentUnknown {
			top = e
			topAgent = ag
			break
		}
	}
	if topAgent == state.AgentUnknown {
		return nil, state.AgentUnknown
	}
	chain := []Entry{top}
	seen := map[int]bool{top.PID: true}
	for i := 0; i < len(chain); i++ {
		cur := chain[i]
		if !isAgentWrapper(cur) {
			continue
		}
		for _, childPID := range s.children[cur.PID] {
			if seen[childPID] {
				continue
			}
			child, ok := s.byPID[childPID]
			if !ok {
				continue
			}
			if classifyEntry(child) == topAgent {
				seen[childPID] = true
				chain = append(chain, child)
			}
		}
	}
	return chain, topAgent
}

// DetectAgent walks rootPID's process subtree in BFS order and identifies the highest
// live supported agent in the tree.
// Returns AgentUnknown if only `claude rc` / `claude remote-control` is running.
func (s *Snapshot) DetectAgent(rootPID int) state.AgentType {
	_, ag := s.topAgentChain(rootPID)
	return ag
}

// HasClaudeRemoteControl reports whether rootPID's subtree runs `claude rc` / `claude remote-control`
// without an interactive agent parent above it.
func (s *Snapshot) HasClaudeRemoteControl(rootPID int) bool {
	if s == nil || rootPID <= 0 {
		return false
	}
	// BFS from rootPID, pruning subtrees rooted at any live interactive agent.
	queue := []int{rootPID}
	seen := map[int]bool{rootPID: true}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if e, ok := s.byPID[pid]; ok {
			if isClaudeRemoteControlEntry(e) {
				return true
			}
			if classifyEntry(e) != state.AgentUnknown {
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

// HasCodexDaemonClient reports whether the highest-level agent in rootPID's subtree
// is a live Codex process without `--no-daemon`.
func (s *Snapshot) HasCodexDaemonClient(rootPID int) bool {
	chain, topAgent := s.topAgentChain(rootPID)
	if topAgent != state.AgentCodex || len(chain) == 0 {
		return false
	}
	for _, e := range chain {
		for _, tok := range strings.Fields(e.Args) {
			if tok == "--no-daemon" {
				return false
			}
		}
	}
	return true
}

// InferPermissionMode inspects CLI flags on the highest-level agent in rootPID's subtree
// for agents that don't report permission_mode in hook payloads (codex, cursor, agy).
func (s *Snapshot) InferPermissionMode(rootPID int, agent state.AgentType) state.PermissionMode {
	chain, topAgent := s.topAgentChain(rootPID)
	if topAgent != agent {
		return state.PermDefault
	}
	for _, e := range chain {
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

func isTmuxProcess(e Entry) bool {
	comm := strings.ToLower(filepath.Base(e.Comm))
	arg0 := strings.ToLower(argv0Base(e.Args))
	return comm == "tmux" || strings.HasPrefix(comm, "tmux:") || arg0 == "tmux" || strings.HasPrefix(arg0, "tmux:")
}

func isAgentWrapper(e Entry) bool {
	if classifyEntry(e) == state.AgentUnknown {
		return false
	}
	switch strings.ToLower(argv0Base(e.Args)) {
	case "node", "bun", "env", "sh", "bash", "zsh", "dash", "fish", "python", "python3", "ruby", "perl":
		return true
	default:
		return false
	}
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
	if comm == "agy" || arg0 == "agy" || comm == "antigravity" || arg0 == "antigravity" {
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
		case second == "agy" || second == "antigravity":
			return state.AgentAgy
		}
	}
	return state.AgentUnknown
}
