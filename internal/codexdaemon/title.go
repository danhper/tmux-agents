package codexdaemon

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// CodexHome resolves $CODEX_HOME or ~/.codex.
func CodexHome(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if v := strings.TrimSpace(getenv("CODEX_HOME")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// SocketPath returns the path to Codex's local control socket.
func SocketPath(getenv func(string) string) string {
	home := CodexHome(getenv)
	if home == "" {
		return ""
	}
	return filepath.Join(home, "app-server-control", "app-server-control.sock")
}

// TitleThreadPrefix extracts a full UUID or 29-char truncated `<prefix>...` token
// from the last ` | `-delimited segment of a tmux pane title.
func TitleThreadPrefix(title string) string {
	parts := strings.Split(title, " | ")
	if len(parts) == 0 {
		return ""
	}
	last := parts[len(parts)-1]
	for _, tok := range strings.Fields(last) {
		var prefix string
		switch {
		case len(tok) == 36:
			prefix = tok
		case len(tok) == 32 && strings.HasSuffix(tok, "..."):
			prefix = strings.TrimSuffix(tok, "...")
		default:
			continue
		}
		if isUUIDPrefix(prefix) {
			return prefix
		}
	}
	return ""
}

func isUUIDPrefix(s string) bool {
	if len(s) != 29 && len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// ThreadForTitle uniquely matches a pane title's UUID prefix against loaded daemon threads.
func ThreadForTitle(title string, threads map[string]Thread) (Thread, bool) {
	prefix := TitleThreadPrefix(title)
	if prefix == "" {
		return Thread{}, false
	}
	var match Thread
	count := 0
	for _, th := range threads {
		if strings.HasPrefix(th.ID, prefix) {
			match = th
			count++
			if count > 1 {
				return Thread{}, false
			}
		}
	}
	return match, count == 1
}

// ConfigureTitleConfig updates a Codex config.toml string to place "thread-id" last
// in [tui].terminal_title, preserving existing items and other tables.
func ConfigureTitleConfig(existing string) (string, error) {
	doc := map[string]any{}
	if strings.TrimSpace(existing) != "" {
		if err := toml.Unmarshal([]byte(existing), &doc); err != nil {
			return "", err
		}
	}

	var tuiTbl map[string]any
	if raw, ok := doc["tui"]; ok {
		m, ok := raw.(map[string]any)
		if !ok {
			return "", os.ErrInvalid
		}
		tuiTbl = m
	} else {
		tuiTbl = map[string]any{}
		doc["tui"] = tuiTbl
	}

	items := []string{"activity", "thread-name", "project-name"}
	if rawItems, ok := tuiTbl["terminal_title"]; ok {
		arr, ok := rawItems.([]any)
		if !ok {
			return "", os.ErrInvalid
		}
		items = make([]string, 0, len(arr)+1)
		for _, item := range arr {
			s, ok := item.(string)
			if !ok {
				return "", os.ErrInvalid
			}
			if s == "thread-id" || s == "session-id" {
				continue
			}
			items = append(items, s)
		}
	}
	items = append(items, "thread-id")
	tuiTbl["terminal_title"] = items

	out, err := toml.Marshal(doc)
	if err != nil {
		return "", err
	}
	return string(out), nil
}
