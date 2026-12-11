package setup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/danhper/tmux-agents/internal/adapter"
	"github.com/danhper/tmux-agents/internal/codexdaemon"
	"github.com/danhper/tmux-agents/internal/state"
)

// Options configures paths and binary resolution for hook installation.
type Options struct {
	HomeDir string
	Getenv  func(string) string
	Binary  string // binary command placed into hook entries (default: resolved executable or "tmux-agents")
}

func (o Options) resolve() (home string, getenv func(string) string, bin string) {
	getenv = o.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	home = o.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	bin = strings.TrimSpace(o.Binary)
	if bin == "" {
		bin = "tmux-agents"
	}
	return home, getenv, bin
}

func hookCmd(bin string, agent state.AgentType, kind adapter.EventKind) string {
	return fmt.Sprintf("%s hook %s %s", shellQuoteIfNeeded(bin), agent, kind)
}

func shellQuoteIfNeeded(s string) string {
	if !strings.ContainsAny(s, " \t'\"\\") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Manifest returns a JSON manifest covering all hook-configured agents.
func Manifest(opts Options) ([]byte, error) {
	_, _, bin := opts.resolve()
	m := map[string]any{
		"binary": bin,
		"agents": map[string]any{
			"claude": map[string]any{
				"config_path": "~/.claude/settings.json",
				"snippet":     claudeSnippet(bin),
			},
			"codex": map[string]any{
				"config_path": "~/.codex/hooks.json",
				"snippet":     codexSnippet(bin),
			},
			"cursor": map[string]any{
				"config_path": "~/.cursor/hooks.json",
				"snippet":     cursorSnippet(bin),
			},
			"agy": map[string]any{
				"config_path": "~/.gemini/config/hooks.json",
				"snippet":     agySnippet(bin),
			},
			"opencode": map[string]any{
				"config_path": "~/.config/opencode/plugins/tmux-agents/tui.js",
				"note":        "Run `tmux-agents setup opencode --install` to install the bundled OpenCode 2.5+ TUI plugin.",
			},
		},
	}
	return marshalJSONIndent(m)
}

// Snippet returns the formatted JSON hook snippet for a single agent.
func Snippet(agentName string, opts Options) ([]byte, error) {
	_, _, bin := opts.resolve()
	switch state.ParseAgent(agentName) {
	case state.AgentClaude:
		return marshalJSONIndent(claudeSnippet(bin))
	case state.AgentCodex:
		return marshalJSONIndent(codexSnippet(bin))
	case state.AgentCursor:
		return marshalJSONIndent(cursorSnippet(bin))
	case state.AgentAgy:
		return marshalJSONIndent(agySnippet(bin))
	case state.AgentOpenCode:
		return nil, errors.New("opencode uses a TUI plugin; run `tmux-agents setup opencode --install`")
	default:
		return nil, fmt.Errorf("unknown agent %q (expected claude, codex, cursor, agy, or opencode)", agentName)
	}
}

// Install writes or merges hooks for the requested agent atomically with a .bak backup.
// Returns the primary config path modified.
func Install(agentName string, opts Options) (string, error) {
	home, getenv, bin := opts.resolve()
	switch state.ParseAgent(agentName) {
	case state.AgentClaude:
		return installClaude(home, getenv, bin)
	case state.AgentCodex:
		return installCodex(home, getenv, bin)
	case state.AgentCursor:
		return installCursor(home, bin)
	case state.AgentAgy:
		return installAgy(home, bin)
	case state.AgentOpenCode:
		return installOpenCode(home, getenv)
	default:
		return "", fmt.Errorf("unknown agent %q (expected claude, codex, cursor, agy, or opencode)", agentName)
	}
}

// SetupCodexDaemon enables `[tui] terminal_title = [..., "thread-id"]` in Codex's config.toml.
func SetupCodexDaemon(opts Options) (string, error) {
	home, getenv, _ := opts.resolve()
	codexHome := strings.TrimSpace(getenv("CODEX_HOME"))
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	cfgPath := filepath.Join(codexHome, "config.toml")
	existing, err := readFileOrEmpty(cfgPath)
	if err != nil {
		return "", err
	}
	updated, err := codexdaemon.ConfigureTitleConfig(existing)
	if err != nil {
		return "", err
	}
	if updated != existing {
		if err := replaceFileWithBackup(cfgPath, existing, updated); err != nil {
			return "", err
		}
	}
	return cfgPath, nil
}

func claudeSnippet(bin string) map[string]any {
	hooks := map[string]any{}
	for _, reg := range (adapter.Claude{}).Registrations() {
		hooks[reg.Trigger] = []any{
			map[string]any{
				"matcher": reg.Matcher,
				"hooks": []any{
					map[string]any{
						"type":    "command",
						"command": hookCmd(bin, state.AgentClaude, reg.Kind),
					},
				},
			},
		}
	}
	return map[string]any{"hooks": hooks}
}

func codexSnippet(bin string) map[string]any {
	hooks := map[string]any{}
	for _, reg := range (adapter.Codex{}).Registrations() {
		entry := map[string]any{
			"hooks": []any{
				map[string]any{
					"type":    "command",
					"command": hookCmd(bin, state.AgentCodex, reg.Kind),
				},
			},
		}
		if reg.Matcher != "" {
			entry["matcher"] = reg.Matcher
		}
		hooks[reg.Trigger] = []any{entry}
	}
	return map[string]any{"hooks": hooks}
}

func cursorSnippet(bin string) map[string]any {
	hooks := map[string]any{}
	for _, reg := range (adapter.Cursor{}).Registrations() {
		hooks[reg.Trigger] = []any{
			map[string]any{
				"command": hookCmd(bin, state.AgentCursor, reg.Kind),
			},
		}
	}
	return map[string]any{
		"version": 1,
		"hooks":   hooks,
	}
}

func agySnippet(bin string) map[string]any {
	group := map[string]any{}
	for _, reg := range (adapter.Agy{}).Registrations() {
		handler := map[string]any{
			"type":    "command",
			"command": hookCmd(bin, state.AgentAgy, reg.Kind),
			"timeout": 10,
		}
		if adapter.IsAgyFlatTrigger(reg.Trigger) {
			group[reg.Trigger] = []any{handler}
		} else {
			group[reg.Trigger] = []any{
				map[string]any{
					"matcher": reg.Matcher,
					"hooks":   []any{handler},
				},
			}
		}
	}
	return map[string]any{
		adapter.AgyHookGroupName: group,
	}
}

func installClaude(home string, getenv func(string) string, bin string) (string, error) {
	cfgDir := strings.TrimSpace(getenv("CLAUDE_CONFIG_DIR"))
	if cfgDir == "" {
		cfgDir = filepath.Join(home, ".claude")
	}
	path := filepath.Join(cfgDir, "settings.json")
	doc, existing, err := readJSONObject(path)
	if err != nil {
		return "", err
	}
	hooksMap := ensureObject(doc, "hooks")
	for _, reg := range (adapter.Claude{}).Registrations() {
		cmd := hookCmd(bin, state.AgentClaude, reg.Kind)
		hooksMap[reg.Trigger] = mergeMatcherHook(hooksMap[reg.Trigger], reg.Matcher, cmd, state.AgentClaude, reg.Kind)
	}
	if err := writeJSONWithBackup(path, existing, doc); err != nil {
		return "", err
	}
	return path, nil
}

func installCodex(home string, getenv func(string) string, bin string) (string, error) {
	codexHome := strings.TrimSpace(getenv("CODEX_HOME"))
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	hooksPath := filepath.Join(codexHome, "hooks.json")
	doc, existing, err := readJSONObject(hooksPath)
	if err != nil {
		return "", err
	}
	hooksMap := ensureObject(doc, "hooks")
	for _, reg := range (adapter.Codex{}).Registrations() {
		cmd := hookCmd(bin, state.AgentCodex, reg.Kind)
		hooksMap[reg.Trigger] = mergeMatcherHook(hooksMap[reg.Trigger], reg.Matcher, cmd, state.AgentCodex, reg.Kind)
	}
	if err := writeJSONWithBackup(hooksPath, existing, doc); err != nil {
		return "", err
	}

	// Also ensure [features] codex_hooks = true in config.toml.
	cfgPath := filepath.Join(codexHome, "config.toml")
	cfgExisting, err := readFileOrEmpty(cfgPath)
	if err != nil {
		return "", err
	}
	tomlDoc := map[string]any{}
	if strings.TrimSpace(cfgExisting) != "" {
		if err := toml.Unmarshal([]byte(cfgExisting), &tomlDoc); err != nil {
			return "", fmt.Errorf("parse %s: %w", cfgPath, err)
		}
	}
	features, _ := tomlDoc["features"].(map[string]any)
	if features == nil {
		features = map[string]any{}
		tomlDoc["features"] = features
	}
	if features["codex_hooks"] != true && features["hooks"] != true {
		features["codex_hooks"] = true
		encoded, err := toml.Marshal(tomlDoc)
		if err != nil {
			return "", err
		}
		if err := replaceFileWithBackup(cfgPath, cfgExisting, string(encoded)); err != nil {
			return "", err
		}
	}
	return hooksPath, nil
}

func installCursor(home, bin string) (string, error) {
	path := filepath.Join(home, ".cursor", "hooks.json")
	doc, existing, err := readJSONObject(path)
	if err != nil {
		return "", err
	}
	if _, ok := doc["version"]; !ok {
		doc["version"] = 1
	}
	hooksMap := ensureObject(doc, "hooks")
	for _, reg := range (adapter.Cursor{}).Registrations() {
		cmd := hookCmd(bin, state.AgentCursor, reg.Kind)
		hooksMap[reg.Trigger] = mergeFlatCommandHook(hooksMap[reg.Trigger], cmd, state.AgentCursor, reg.Kind)
	}
	if err := writeJSONWithBackup(path, existing, doc); err != nil {
		return "", err
	}
	return path, nil
}

func installAgy(home, bin string) (string, error) {
	path := filepath.Join(home, ".gemini", "config", "hooks.json")
	doc, existing, err := readJSONObject(path)
	if err != nil {
		return "", err
	}
	snippet := agySnippet(bin)
	doc[adapter.AgyHookGroupName] = snippet[adapter.AgyHookGroupName]
	if err := writeJSONWithBackup(path, existing, doc); err != nil {
		return "", err
	}
	return path, nil
}

func installOpenCode(home string, getenv func(string) string) (string, error) {
	cfgHome := strings.TrimSpace(getenv("XDG_CONFIG_HOME"))
	if cfgHome == "" {
		cfgHome = filepath.Join(home, ".config")
	}
	pluginDir := filepath.Join(cfgHome, "opencode", "plugins", "tmux-agents")
	if err := os.MkdirAll(pluginDir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(pluginDir, "tui.js")
	existing, err := readFileOrEmpty(target)
	if err != nil {
		return "", err
	}
	desired := string(OpenCodeTUIPlugin)
	if existing != desired {
		if err := replaceFileWithBackup(target, existing, desired); err != nil {
			return "", err
		}
	}
	return target, nil
}

func mergeMatcherHook(existing any, matcher, cmd string, agent state.AgentType, kind adapter.EventKind) []any {
	list, _ := existing.([]any)
	out := make([]any, 0, len(list)+1)
	matched := false

	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			out = append(out, item)
			continue
		}
		inner, hasInner := obj["hooks"].([]any)
		if !hasInner {
			out = append(out, item)
			continue
		}

		filtered := make([]any, 0, len(inner))
		entryMatched := false
		for _, h := range inner {
			hm, ok := h.(map[string]any)
			if !ok {
				filtered = append(filtered, h)
				continue
			}
			existingCmd, _ := hm["command"].(string)
			if !isSameTmuxAgentsHook(existingCmd, cmd, agent, kind) {
				filtered = append(filtered, h)
				continue
			}
			if !matched {
				hm["command"] = cmd
				filtered = append(filtered, hm)
				matched = true
				entryMatched = true
			}
		}
		if len(filtered) == 0 {
			continue
		}
		obj["hooks"] = filtered
		if entryMatched && len(filtered) == 1 && matcher != "" {
			obj["matcher"] = matcher
		}
		out = append(out, obj)
	}

	if matched {
		return out
	}
	entry := map[string]any{
		"hooks": []any{
			map[string]any{
				"type":    "command",
				"command": cmd,
			},
		},
	}
	if matcher != "" {
		entry["matcher"] = matcher
	}
	return append(out, entry)
}

func mergeFlatCommandHook(existing any, cmd string, agent state.AgentType, kind adapter.EventKind) []any {
	list, _ := existing.([]any)
	out := make([]any, 0, len(list)+1)
	matched := false

	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			out = append(out, item)
			continue
		}
		existingCmd, _ := obj["command"].(string)
		if !isSameTmuxAgentsHook(existingCmd, cmd, agent, kind) {
			out = append(out, item)
			continue
		}
		if !matched {
			obj["command"] = cmd
			out = append(out, obj)
			matched = true
		}
	}
	if matched {
		return out
	}
	return append(out, map[string]any{"command": cmd})
}

func isSameTmuxAgentsHook(existingCmd, targetCmd string, agent state.AgentType, kind adapter.EventKind) bool {
	if existingCmd == targetCmd {
		return true
	}
	suffix := fmt.Sprintf(" hook %s %s", agent, kind)
	prefix, ok := strings.CutSuffix(strings.TrimSpace(existingCmd), suffix)
	if !ok {
		return false
	}
	bin, ok := unquoteSingleShellWord(strings.TrimSpace(prefix))
	if !ok || bin == "" {
		return false
	}
	base := filepath.Base(bin)
	return base == "tmux-agents" || base == "tmux-agents.exe"
}

func unquoteSingleShellWord(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	var b strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			b.WriteByte(c)
			escaped = false
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				b.WriteByte(c)
			}
			continue
		}
		if inDouble {
			switch c {
			case '"':
				inDouble = false
			case '\\':
				if i+1 < len(s) {
					next := s[i+1]
					if next == '"' || next == '\\' || next == '$' || next == '`' {
						b.WriteByte(next)
						i++
						continue
					}
				}
				b.WriteByte(c)
			case '$', '`':
				return "", false
			default:
				b.WriteByte(c)
			}
			continue
		}
		switch c {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '\\':
			escaped = true
		case ' ', '\t', '\n', '\r', ';', '&', '|', '<', '>', '(', ')', '$', '`':
			return "", false
		default:
			b.WriteByte(c)
		}
	}
	if inSingle || inDouble || escaped {
		return "", false
	}
	return b.String(), true
}

func readFileOrEmpty(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return string(data), nil
}

func readJSONObject(path string) (map[string]any, string, error) {
	raw, err := readFileOrEmpty(path)
	if err != nil {
		return nil, "", err
	}
	doc := map[string]any{}
	if strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &doc); err != nil {
			return nil, "", fmt.Errorf("parse %s: %w", path, err)
		}
	}
	return doc, raw, nil
}

func ensureObject(parent map[string]any, key string) map[string]any {
	if obj, ok := parent[key].(map[string]any); ok && obj != nil {
		return obj
	}
	obj := map[string]any{}
	parent[key] = obj
	return obj
}

func marshalJSONIndent(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func writeJSONWithBackup(path, existing string, doc map[string]any) error {
	encoded, err := marshalJSONIndent(doc)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	if string(encoded) == existing {
		return nil
	}
	return replaceFileWithBackup(path, existing, string(encoded))
}

func replaceFileWithBackup(path, existing, updated string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if existing != "" {
		_ = os.WriteFile(path+".bak", []byte(existing), 0o600)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.WriteString(updated); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}
