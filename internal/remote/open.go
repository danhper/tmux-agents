package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"
	"time"
)

// DefaultBin is the telepane binary looked up on PATH when no override is configured.
const DefaultBin = "telepane"

// ErrBinaryNotFound is returned by Open when the telepane binary cannot be run.
var ErrBinaryNotFound = errors.New("telepane binary not found")

// Open runs `<bin> open --print <target>` (target is "host:pane"), which opens or finds a
// local tmux window showing the remote pane and returns its window ID without changing
// focus. An empty bin means DefaultBin.
func Open(ctx context.Context, bin, target string) (string, error) {
	if strings.TrimSpace(bin) == "" {
		bin = DefaultBin
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, bin, "open", "--print", target)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", ErrBinaryNotFound, bin)
		}
		if msg := firstLine(stderr.String()); msg != "" {
			return "", fmt.Errorf("%s open %s: %s", bin, target, msg)
		}
		if msg := firstLine(stdout.String()); msg != "" {
			return "", fmt.Errorf("%s open %s: %s", bin, target, msg)
		}
		return "", fmt.Errorf("%s open %s: %w", bin, target, err)
	}
	return firstLine(stdout.String()), nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
