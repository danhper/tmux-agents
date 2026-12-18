//go:build darwin

package proc

import (
	"encoding/binary"
	"strings"

	"golang.org/x/sys/unix"
)

const maxAncestorDepth = 64

// ReadAncestors returns the top-down ancestor chain for pid without spawning `ps`,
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
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || int(info.Proc.P_pid) != pid {
		return Entry{}, false
	}
	comm := unix.ByteSliceToString(info.Proc.P_comm[:])
	args := ""
	if buf, err := unix.SysctlRaw("kern.procargs2", pid); err == nil {
		args = parseProcArgs2Cmdline(buf)
	}
	return Entry{
		PID:  pid,
		PPID: int(info.Eproc.Ppid),
		Comm: comm,
		Args: args,
	}, true
}

// parseProcArgs2Cmdline extracts the space-joined argv vector from macOS kern.procargs2 bytes.
func parseProcArgs2Cmdline(buf []byte) string {
	if len(buf) < 4 {
		return ""
	}
	argc := int(binary.LittleEndian.Uint32(buf[:4]))
	if argc <= 0 || argc > 4096 {
		return ""
	}
	pos := 4
	// Skip exec_path.
	for pos < len(buf) && buf[pos] != 0 {
		pos++
	}
	// Skip NUL padding between exec_path and argv[0].
	for pos < len(buf) && buf[pos] == 0 {
		pos++
	}
	args := make([]string, 0, min(argc, 16))
	for i := 0; i < argc && pos < len(buf); i++ {
		start := pos
		for pos < len(buf) && buf[pos] != 0 {
			pos++
		}
		args = append(args, string(buf[start:pos]))
		if pos < len(buf) {
			pos++
		}
	}
	return strings.TrimSpace(strings.Join(args, " "))
}
