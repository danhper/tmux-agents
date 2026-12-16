package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// DefaultBin is the telepane binary looked up on PATH when no override is configured.
const DefaultBin = "telepane"

// ErrBinaryNotFound is returned by Open when the telepane binary cannot be run.
var ErrBinaryNotFound = errors.New("telepane binary not found")

// Open runs `<bin> open <target>` (target is "host:pane"), which opens or focuses a local
// tmux window showing the remote pane. An empty bin means DefaultBin.
func Open(ctx context.Context, bin, target string) error {
	if strings.TrimSpace(bin) == "" {
		bin = DefaultBin
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, bin, "open", target)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrBinaryNotFound, bin)
		}
		if msg := firstLine(out.String()); msg != "" {
			return fmt.Errorf("%s open %s: %s", bin, target, msg)
		}
		return fmt.Errorf("%s open %s: %w", bin, target, err)
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// captureTimeout bounds CapturePane: the caller is a popup that must stay responsive.
const captureTimeout = 2 * time.Second

// CapturePane runs `<bin> capture --lines <lines> <target>` (target is "host:pane") and
// returns the rows the remote pane shows, without trailing blank rows. A telepane too old
// to know `capture`, an unreachable host and a missing binary all fail the same way: with
// an error that callers are expected to ignore. An empty bin means DefaultBin.
func CapturePane(ctx context.Context, bin, target string, lines int) ([]string, error) {
	if strings.TrimSpace(bin) == "" {
		bin = DefaultBin
	}
	ctx, cancel := context.WithTimeout(ctx, captureTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "capture", "--lines", strconv.Itoa(lines), target)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// A child that outlives the timeout and keeps the pipes open must not hold us up.
	cmd.WaitDelay = 500 * time.Millisecond
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrBinaryNotFound, bin)
		}
		if msg := firstLine(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%s capture %s: %s", bin, target, msg)
		}
		return nil, fmt.Errorf("%s capture %s: %w", bin, target, err)
	}
	rows := strings.Split(strings.TrimRight(stdout.String(), "\r\n\t "), "\n")
	if len(rows) == 1 && rows[0] == "" {
		return nil, nil
	}
	for i, r := range rows {
		rows[i] = strings.TrimRight(r, "\r")
	}
	return rows, nil
}
