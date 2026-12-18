//go:build !darwin && !linux

package proc

import "context"

// ReadAncestors returns the top-down ancestor chain for pid using a process snapshot,
// stopping before any tmux server process or PID 1.
func ReadAncestors(pid int) []Entry {
	if pid <= 0 {
		return nil
	}
	snap, err := TakeSnapshot(context.Background())
	if err != nil {
		return nil
	}
	return snap.Ancestors(0, pid)
}
