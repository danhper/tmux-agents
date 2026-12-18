//go:build linux

package proc

import (
	"os"
	"strconv"
	"strings"
)

const maxAncestorDepth = 64

var procFSRoot = "/proc"

// ReadAncestors returns the top-down ancestor chain for pid by reading /proc,
// stopping before any tmux server process or PID 1.
func ReadAncestors(pid int) []Entry {
	if pid <= 0 {
		return nil
	}
	var rev []Entry
	seen := make(map[int]bool, 8)
	cur := pid
	for cur > 1 && len(rev) < maxAncestorDepth && !seen[cur] {
		seen[cur] = true
		e, ok := readProcessEntry(cur)
		if !ok || isTmuxProcess(e) {
			break
		}
		rev = append(rev, e)
		if e.PPID == cur {
			break
		}
		cur = e.PPID
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

func readProcessEntry(pid int) (Entry, bool) {
	dir := procFSRoot + "/" + strconv.Itoa(pid)
	statBytes, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return Entry{}, false
	}
	comm, ppid, ok := parseLinuxStat(string(statBytes))
	if !ok {
		return Entry{}, false
	}
	args := ""
	if cmdBytes, err := os.ReadFile(dir + "/cmdline"); err == nil && len(cmdBytes) > 0 {
		args = parseLinuxCmdline(cmdBytes)
	}
	return Entry{
		PID:  pid,
		PPID: ppid,
		Comm: comm,
		Args: args,
	}, true
}

func parseLinuxStat(stat string) (comm string, ppid int, ok bool) {
	open, end := strings.IndexByte(stat, '('), strings.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return "", 0, false
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 2 {
		return "", 0, false
	}
	p, err := strconv.Atoi(fields[1])
	if err != nil {
		return "", 0, false
	}
	return stat[open+1 : end], p, true
}

func parseLinuxCmdline(data []byte) string {
	trimmed := strings.TrimRight(string(data), "\x00")
	if trimmed == "" {
		return ""
	}
	return strings.TrimSpace(strings.ReplaceAll(trimmed, "\x00", " "))
}
