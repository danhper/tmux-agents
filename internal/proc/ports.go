package proc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danhper/tmux-agents/internal/state"
)

// lsofFallbackPaths covers standard sbin/bin locations where lsof lives when
// minimal or custom PATH values (e.g. macOS tmux environments without /usr/sbin)
// omit it.
var lsofFallbackPaths = []string{
	"/usr/sbin/lsof",
	"/sbin/lsof",
	"/usr/bin/lsof",
	"/usr/local/bin/lsof",
	"/opt/homebrew/bin/lsof",
}

func resolveLsofBinary(lookPath func(string) (string, error), stat func(string) (os.FileInfo, error)) string {
	if p, err := lookPath("lsof"); err == nil && p != "" {
		return p
	}
	for _, candidate := range lsofFallbackPaths {
		info, err := stat(candidate)
		if err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate
		}
	}
	return ""
}

// ListeningPortsByPID queries `lsof -iTCP -sTCP:LISTEN -nP -F pn` and returns a map of PID -> ports.
func ListeningPortsByPID(ctx context.Context) map[int][]int {
	lsofBin := resolveLsofBinary(exec.LookPath, os.Stat)
	if lsofBin == "" {
		return nil
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, lsofBin, "-iTCP", "-sTCP:LISTEN", "-nP", "-F", "pn")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil && stdout.Len() == 0 {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return map[int][]int{}
		}
		return nil
	}
	return ParseLsofPorts(stdout.String())
}

// ParseLsofPorts parses `lsof -F pn` output into a PID -> unique sorted ports map.
func ParseLsofPorts(output string) map[int][]int {
	out := make(map[int][]int)
	currentPID := 0
	seen := make(map[int]map[int]bool)

	for _, line := range strings.Split(output, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid, err := strconv.Atoi(strings.TrimSpace(line[1:]))
			if err == nil {
				currentPID = pid
			}
		case 'n':
			if currentPID <= 0 {
				continue
			}
			addr := strings.TrimSpace(line[1:])
			idx := strings.LastIndexByte(addr, ':')
			if idx < 0 {
				continue
			}
			port, err := strconv.Atoi(addr[idx+1:])
			if err != nil || port <= 0 || port > 65535 {
				continue
			}
			if seen[currentPID] == nil {
				seen[currentPID] = make(map[int]bool)
			}
			if !seen[currentPID][port] {
				seen[currentPID][port] = true
				out[currentPID] = append(out[currentPID], port)
			}
		}
	}
	for pid := range out {
		slices.Sort(out[pid])
	}
	return out
}

// maxDevServerPort excludes OS ephemeral ports (Linux 32768-60999, macOS 49152-65535)
// commonly bound by internal RPC/IPC/MCP servers.
const maxDevServerPort = 32767

// PanePorts aggregates sorted unique listening dev-server ports across rootPID and
// its descendants, excluding ephemeral ports and ports bound directly by agent binaries.
func (s *Snapshot) PanePorts(rootPID int, byPID map[int][]int) []int {
	if s == nil || len(byPID) == 0 || rootPID <= 0 {
		return nil
	}
	seen := make(map[int]bool)
	var ports []int
	for _, pid := range s.Descendants(rootPID) {
		if e, ok := s.byPID[pid]; ok && classifyEntry(e) != state.AgentUnknown {
			continue
		}
		for _, port := range byPID[pid] {
			if port > maxDevServerPort {
				continue
			}
			if !seen[port] {
				seen[port] = true
				ports = append(ports, port)
			}
		}
	}
	slices.Sort(ports)
	return ports
}
