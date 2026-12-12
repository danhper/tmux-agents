package usage

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/danhper/tmux-agents/internal/state"
	"github.com/danhper/tmux-agents/internal/tmux"
)

// LoadOptions configures how usage accounts and settings are resolved.
type LoadOptions struct {
	HomeDir         string
	GOOS            string
	Getenv          func(string) string
	LookPath        func(string) (string, error)
	TmuxOptions     map[string]string
	ConfigPath      string
	AccountsSpec    string // optional override (e.g. CLI --accounts flag); takes precedence over @sidebar_usage_accounts
	ExtraClaudeDirs []string
	ExtraCodexDirs  []string
}

type fileConfig struct {
	Show           []string      `toml:"show"`
	Hide           []string      `toml:"hide"`
	AutoDiscover   *bool         `toml:"auto_discover"`
	RefreshSeconds int           `toml:"refresh_seconds"`
	Accounts       []AccountSpec `toml:"accounts"`
}

// DefaultConfigPath returns the default TOML config path for plan usage settings.
func DefaultConfigPath(getenv func(string) string, homeDir string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if override := strings.TrimSpace(getenv("TMUX_AGENTS_USAGE_CONFIG")); override != "" {
		return expandHome(override, homeDir)
	}
	if xdg := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(expandHome(xdg, homeDir), "tmux-agents", "usage.toml")
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir == "" {
		return ""
	}
	return filepath.Join(homeDir, ".config", "tmux-agents", "usage.toml")
}

// LoadConfig resolves plan usage accounts, filters, and refresh interval from
// the optional TOML config, auto-discovery, and tmux/CLI options.
func LoadConfig(opts LoadOptions) Config {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	homeDir := opts.HomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	cfgPath := strings.TrimSpace(opts.ConfigPath)
	if cfgPath == "" && opts.TmuxOptions != nil {
		cfgPath = strings.TrimSpace(opts.TmuxOptions[tmux.OptSidebarUsageConfig])
	}
	if cfgPath == "" {
		cfgPath = DefaultConfigPath(getenv, homeDir)
	} else {
		cfgPath = expandHome(cfgPath, homeDir)
	}

	var fc fileConfig
	if cfgPath != "" {
		if raw, err := os.ReadFile(cfgPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			_ = toml.Unmarshal(raw, &fc)
		}
	}

	autoDiscover := true
	if fc.AutoDiscover != nil {
		autoDiscover = *fc.AutoDiscover
	}

	refresh := DefaultRefreshInterval
	if fc.RefreshSeconds > 0 {
		refresh = time.Duration(fc.RefreshSeconds) * time.Second
	}
	if opts.TmuxOptions != nil {
		if raw := strings.TrimSpace(opts.TmuxOptions[tmux.OptSidebarUsageInterval]); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				refresh = time.Duration(n) * time.Second
			}
		}
	}
	if refresh < MinRefreshInterval {
		refresh = MinRefreshInterval
	}

	var explicit []AccountSpec
	for _, a := range fc.Accounts {
		norm, ok := normalizeAccountSpec(a, homeDir)
		if !ok {
			continue
		}
		explicit = append(explicit, norm)
	}

	var discovered []AccountSpec
	if autoDiscover {
		discovered = DiscoverAccounts(DiscoverOptions{
			HomeDir:         homeDir,
			GOOS:            goos,
			Getenv:          getenv,
			LookPath:        lookPath,
			ExtraClaudeDirs: opts.ExtraClaudeDirs,
			ExtraCodexDirs:  opts.ExtraCodexDirs,
		})
	}

	merged := mergeAccountSpecs(explicit, discovered)

	// Parse @sidebar_usage_accounts (or CLI --accounts override).
	accountsSpec := strings.TrimSpace(opts.AccountsSpec)
	if accountsSpec == "" && opts.TmuxOptions != nil {
		accountsSpec = strings.TrimSpace(opts.TmuxOptions[tmux.OptSidebarUsageAccounts])
	}

	show := append([]string(nil), fc.Show...)
	hide := append([]string(nil), fc.Hide...)
	if accountsSpec != "" {
		tmuxShow, tmuxHide, inlineSpecs := parseAccountsOption(accountsSpec, homeDir)
		if len(inlineSpecs) > 0 {
			merged = mergeAccountSpecs(merged, inlineSpecs)
		}
		if len(tmuxShow) > 0 {
			// Explicit tmux/CLI positive filter overrides TOML show list.
			show = tmuxShow
		}
		if len(tmuxHide) > 0 {
			hide = append(hide, tmuxHide...)
		}
	}

	// If a show token references "<harness>:<label>" that wasn't discovered yet,
	// check whether ~/.<harness>.<label> or ~/.<harness>-<label> exists.
	for _, tok := range show {
		h, lbl, hasLbl := splitHarnessLabel(tok)
		if !hasLbl || h == state.AgentUnknown {
			continue
		}
		if hasMatchingAccount(merged, tok) {
			continue
		}
		if synth, ok := synthesizeNamedAccount(h, lbl, homeDir); ok {
			merged = append(merged, synth)
		}
	}

	visible := filterAndOrderAccounts(merged, show, hide)

	return Config{
		Accounts:        visible,
		RefreshInterval: refresh,
		AutoDiscover:    autoDiscover,
		Show:            show,
		Hide:            hide,
	}
}

// DiscoverOptions controls local auto-discovery of accounts across all 5 harnesses.
type DiscoverOptions struct {
	HomeDir         string
	GOOS            string
	Getenv          func(string) string
	LookPath        func(string) (string, error)
	ExtraClaudeDirs []string
	ExtraCodexDirs  []string
}

// DiscoverAccounts scans standard local config locations for all supported harnesses.
func DiscoverAccounts(opts DiscoverOptions) []AccountSpec {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	home := opts.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	var out []AccountSpec

	// 1. Claude Code (~/.claude, $CLAUDE_CONFIG_DIR, pane dirs, ~/.claude.*, ~/.claude-*)
	claudeDirs := discoverConfigDirs(home, ".claude", getenv("CLAUDE_CONFIG_DIR"), opts.ExtraClaudeDirs, func(dir string, isDefault bool) bool {
		if fileExists(filepath.Join(dir, ".credentials.json")) ||
			fileExists(filepath.Join(dir, ".claude.json")) ||
			fileExists(filepath.Join(dir, "settings.json")) {
			return true
		}
		if isDefault && fileExists(filepath.Join(home, ".claude.json")) {
			return true
		}
		return false
	})
	for _, dir := range claudeDirs {
		lbl := deriveDirLabel(home, ".claude", dir)
		out = append(out, AccountSpec{
			ID:             "claude:" + lbl,
			Harness:        state.AgentClaude,
			Label:          lbl,
			ConfigDir:      dir,
			AutoDiscovered: true,
		})
	}

	// 2. Codex (~/.codex, $CODEX_HOME, pane dirs, ~/.codex.*, ~/.codex-*)
	codexDirs := discoverConfigDirs(home, ".codex", getenv("CODEX_HOME"), opts.ExtraCodexDirs, func(dir string, _ bool) bool {
		return fileExists(filepath.Join(dir, "auth.json")) || fileExists(filepath.Join(dir, "config.toml"))
	})
	for _, dir := range codexDirs {
		lbl := deriveDirLabel(home, ".codex", dir)
		out = append(out, AccountSpec{
			ID:             "codex:" + lbl,
			Harness:        state.AgentCodex,
			Label:          lbl,
			ConfigDir:      dir,
			AutoDiscovered: true,
		})
	}

	// 3. Antigravity (agy)
	if _, err := lookPath("agy"); err == nil || dirExists(filepath.Join(home, ".gemini", "antigravity-cli")) {
		out = append(out, AccountSpec{
			ID:             "agy:default",
			Harness:        state.AgentAgy,
			Label:          "default",
			AutoDiscovered: true,
		})
	}

	// 4. Cursor (~/.cursor, Cursor IDE state.vscdb, ~/.cursor.*, ~/.cursor-*)
	cursorDirs := discoverConfigDirs(home, ".cursor", getenv("CURSOR_CONFIG_DIR"), nil, func(dir string, isDefault bool) bool {
		if fileExists(filepath.Join(dir, "auth.json")) {
			return true
		}
		if isDefault {
			if fileExists(defaultCursorStateDB(home, goos, getenv)) ||
				strings.TrimSpace(getenv("CURSOR_AUTH_TOKEN")) != "" ||
				dirExists(dir) {
				return true
			}
		}
		return false
	})
	if len(cursorDirs) == 0 && (fileExists(defaultCursorStateDB(home, goos, getenv)) || strings.TrimSpace(getenv("CURSOR_AUTH_TOKEN")) != "") {
		cursorDirs = append(cursorDirs, filepath.Join(home, ".cursor"))
	}
	for _, dir := range cursorDirs {
		lbl := deriveDirLabel(home, ".cursor", dir)
		spec := AccountSpec{
			ID:             "cursor:" + lbl,
			Harness:        state.AgentCursor,
			Label:          lbl,
			ConfigDir:      dir,
			AutoDiscovered: true,
		}
		if lbl == "default" {
			spec.StateDB = defaultCursorStateDB(home, goos, getenv)
		}
		out = append(out, spec)
	}

	// 5. OpenCode ($XDG_DATA_HOME/opencode/auth.json or ~/.local/share/opencode/auth.json)
	for _, authFile := range discoverOpenCodeAuthFiles(home, goos, getenv) {
		out = append(out, AccountSpec{
			ID:             "opencode:default",
			Harness:        state.AgentOpenCode,
			Label:          "default",
			AuthFile:       authFile,
			AutoDiscovered: true,
		})
		break
	}

	return out
}

func discoverConfigDirs(home, dotPrefix, envDir string, extraDirs []string, valid func(dir string, isDefault bool) bool) []string {
	var candidates []string
	seen := map[string]bool{}
	add := func(raw string, isDefault bool) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		p := cleanAbs(expandHome(raw, home))
		if seen[p] {
			return
		}
		if !dirExists(p) {
			return
		}
		if valid != nil && !valid(p, isDefault) {
			return
		}
		seen[p] = true
		candidates = append(candidates, p)
	}

	defaultDir := ""
	if home != "" {
		defaultDir = filepath.Join(home, dotPrefix)
		add(defaultDir, true)
	}
	if envDir != "" {
		add(envDir, cleanAbs(expandHome(envDir, home)) == cleanAbs(defaultDir))
	}
	for _, d := range extraDirs {
		add(d, cleanAbs(expandHome(d, home)) == cleanAbs(defaultDir))
	}

	if home != "" {
		entries, err := os.ReadDir(home)
		if err == nil {
			var extras []string
			for _, e := range entries {
				name := e.Name()
				if name == dotPrefix {
					continue
				}
				if !strings.HasPrefix(name, dotPrefix+".") && !strings.HasPrefix(name, dotPrefix+"-") {
					continue
				}
				full := filepath.Join(home, name)
				if !dirExists(full) {
					continue
				}
				extras = append(extras, full)
			}
			slices.Sort(extras)
			for _, full := range extras {
				add(full, false)
			}
		}
	}
	return candidates
}

func discoverOpenCodeAuthFiles(home, goos string, getenv func(string) string) []string {
	var paths []string
	if xdg := strings.TrimSpace(getenv("XDG_DATA_HOME")); xdg != "" {
		paths = append(paths, filepath.Join(expandHome(xdg, home), "opencode", "auth.json"))
	}
	if home != "" {
		paths = append(paths, filepath.Join(home, ".local", "share", "opencode", "auth.json"))
		if goos == "darwin" {
			paths = append(paths, filepath.Join(home, "Library", "Application Support", "opencode", "auth.json"))
		}
	}
	var found []string
	seen := map[string]bool{}
	for _, p := range paths {
		clean := cleanAbs(p)
		if seen[clean] {
			continue
		}
		if fileExists(clean) {
			seen[clean] = true
			found = append(found, clean)
		}
	}
	return found
}

func defaultCursorStateDB(home, goos string, getenv func(string) string) string {
	if home == "" {
		return ""
	}
	if goos == "darwin" {
		return filepath.Join(home, "Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb")
	}
	if xdg := strings.TrimSpace(getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(expandHome(xdg, home), "Cursor", "User", "globalStorage", "state.vscdb")
	}
	return filepath.Join(home, ".config", "Cursor", "User", "globalStorage", "state.vscdb")
}

func deriveDirLabel(home, dotPrefix, dir string) string {
	clean := cleanAbs(dir)
	if home != "" && clean == cleanAbs(filepath.Join(home, dotPrefix)) {
		return "default"
	}
	base := filepath.Base(clean)
	if rest, ok := strings.CutPrefix(base, dotPrefix+"."); ok && rest != "" {
		return rest
	}
	if rest, ok := strings.CutPrefix(base, dotPrefix+"-"); ok && rest != "" {
		return rest
	}
	trimmed := strings.TrimPrefix(base, ".")
	if trimmed == "" {
		return "default"
	}
	return trimmed
}

func normalizeAccountSpec(a AccountSpec, homeDir string) (AccountSpec, bool) {
	a.Harness = state.ParseAgent(string(a.Harness))
	if a.Harness == state.AgentUnknown {
		return AccountSpec{}, false
	}
	a.Label = strings.TrimSpace(a.Label)
	a.ConfigDir = expandHome(strings.TrimSpace(a.ConfigDir), homeDir)
	a.AuthFile = expandHome(strings.TrimSpace(a.AuthFile), homeDir)
	a.StateDB = expandHome(strings.TrimSpace(a.StateDB), homeDir)
	if a.ConfigDir != "" {
		a.ConfigDir = cleanAbs(a.ConfigDir)
	}
	if a.AuthFile != "" {
		a.AuthFile = cleanAbs(a.AuthFile)
	}
	if a.StateDB != "" {
		a.StateDB = cleanAbs(a.StateDB)
	}
	if a.Label == "" {
		if a.ConfigDir != "" {
			switch a.Harness {
			case state.AgentClaude:
				a.Label = deriveDirLabel(homeDir, ".claude", a.ConfigDir)
			case state.AgentCodex:
				a.Label = deriveDirLabel(homeDir, ".codex", a.ConfigDir)
			case state.AgentCursor:
				a.Label = deriveDirLabel(homeDir, ".cursor", a.ConfigDir)
			default:
				a.Label = filepath.Base(a.ConfigDir)
			}
		} else {
			a.Label = "default"
		}
	}
	a.ID = strings.TrimSpace(a.ID)
	if a.ID == "" {
		a.ID = a.EffectiveID()
	}
	return a, true
}

func mergeAccountSpecs(primary, secondary []AccountSpec) []AccountSpec {
	out := make([]AccountSpec, 0, len(primary)+len(secondary))
	seenID := map[string]bool{}
	seenDir := map[string]bool{}
	seenDefault := map[state.AgentType]bool{}

	record := func(a AccountSpec) {
		seenID[strings.ToLower(a.EffectiveID())] = true
		if a.ConfigDir != "" {
			seenDir[string(a.Harness)+"\x00"+cleanAbs(a.ConfigDir)] = true
		}
		if a.AuthFile != "" {
			seenDir[string(a.Harness)+"\x00file:"+cleanAbs(a.AuthFile)] = true
		}
		if a.Label == "default" && a.ConfigDir == "" && a.AuthFile == "" {
			seenDefault[a.Harness] = true
		}
		out = append(out, a)
	}

	for _, a := range primary {
		record(a)
	}
	for _, a := range secondary {
		if seenID[strings.ToLower(a.EffectiveID())] {
			continue
		}
		if a.ConfigDir != "" && seenDir[string(a.Harness)+"\x00"+cleanAbs(a.ConfigDir)] {
			continue
		}
		if a.AuthFile != "" && seenDir[string(a.Harness)+"\x00file:"+cleanAbs(a.AuthFile)] {
			continue
		}
		if a.Label == "default" && a.ConfigDir == "" && a.AuthFile == "" && seenDefault[a.Harness] {
			continue
		}
		record(a)
	}
	return out
}

// parseAccountsOption parses a comma-separated option like:
// "claude:work=~/.claude.work,claude:personal=~/.claude.personal,codex,agy,!cursor"
func parseAccountsOption(raw, homeDir string) (show, hide []string, inline []AccountSpec) {
	for _, part := range strings.Split(raw, ",") {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		if strings.HasPrefix(tok, "!") || strings.HasPrefix(tok, "-") {
			pat := strings.TrimSpace(tok[1:])
			if pat != "" {
				hide = append(hide, pat)
			}
			continue
		}
		if eq := strings.IndexByte(tok, '='); eq > 0 {
			lhs := strings.TrimSpace(tok[:eq])
			rhs := strings.TrimSpace(tok[eq+1:])
			h, lbl, hasLbl := splitHarnessLabel(lhs)
			if h == state.AgentUnknown {
				continue
			}
			if !hasLbl || lbl == "" {
				lbl = "default"
			}
			expanded := expandHome(rhs, homeDir)
			spec := AccountSpec{
				ID:      string(h) + ":" + lbl,
				Harness: h,
				Label:   lbl,
			}
			if strings.HasSuffix(strings.ToLower(expanded), ".json") {
				spec.AuthFile = cleanAbs(expanded)
			} else if strings.HasSuffix(strings.ToLower(expanded), ".vscdb") || strings.HasSuffix(strings.ToLower(expanded), ".db") {
				spec.StateDB = cleanAbs(expanded)
			} else if h == state.AgentAgy {
				spec.Env = map[string]string{"HOME": cleanAbs(expanded)}
			} else {
				spec.ConfigDir = cleanAbs(expanded)
			}
			if norm, ok := normalizeAccountSpec(spec, homeDir); ok {
				inline = append(inline, norm)
				show = append(show, norm.EffectiveID())
			}
			continue
		}
		show = append(show, tok)
	}
	return show, hide, inline
}

func splitHarnessLabel(tok string) (state.AgentType, string, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return state.AgentUnknown, "", false
	}
	if idx := strings.IndexByte(tok, ':'); idx >= 0 {
		h := state.ParseAgent(tok[:idx])
		return h, strings.TrimSpace(tok[idx+1:]), true
	}
	return state.ParseAgent(tok), "", false
}

func synthesizeNamedAccount(h state.AgentType, label, homeDir string) (AccountSpec, bool) {
	if homeDir == "" || label == "" {
		return AccountSpec{}, false
	}
	var prefix string
	switch h {
	case state.AgentClaude:
		prefix = ".claude"
	case state.AgentCodex:
		prefix = ".codex"
	case state.AgentCursor:
		prefix = ".cursor"
	default:
		return AccountSpec{}, false
	}
	for _, sep := range []string{".", "-"} {
		cand := filepath.Join(homeDir, prefix+sep+label)
		if dirExists(cand) {
			return AccountSpec{
				ID:        string(h) + ":" + label,
				Harness:   h,
				Label:     label,
				ConfigDir: cleanAbs(cand),
			}, true
		}
	}
	return AccountSpec{}, false
}

func hasMatchingAccount(accounts []AccountSpec, pattern string) bool {
	for _, a := range accounts {
		if matchesAccountPattern(a, pattern) {
			return true
		}
	}
	return false
}

func filterAndOrderAccounts(accounts []AccountSpec, show, hide []string) []AccountSpec {
	enabled := make([]AccountSpec, 0, len(accounts))
	for _, a := range accounts {
		if !a.IsEnabled() {
			continue
		}
		if matchesAnyPattern(a, hide) {
			continue
		}
		enabled = append(enabled, a)
	}

	if len(show) == 0 {
		return enabled
	}

	var out []AccountSpec
	added := map[string]bool{}
	for _, pat := range show {
		if strings.EqualFold(strings.TrimSpace(pat), "all") || strings.TrimSpace(pat) == "*" {
			for _, a := range enabled {
				key := strings.ToLower(a.EffectiveID())
				if !added[key] {
					added[key] = true
					out = append(out, a)
				}
			}
			continue
		}
		for _, a := range enabled {
			if !matchesAccountPattern(a, pat) {
				continue
			}
			key := strings.ToLower(a.EffectiveID())
			if !added[key] {
				added[key] = true
				out = append(out, a)
			}
		}
	}
	return out
}

func matchesAnyPattern(a AccountSpec, patterns []string) bool {
	for _, p := range patterns {
		if matchesAccountPattern(a, p) {
			return true
		}
	}
	return false
}

func matchesAccountPattern(a AccountSpec, pattern string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return false
	}
	if p == "all" || p == "*" {
		return true
	}
	if strings.EqualFold(a.EffectiveID(), p) || strings.EqualFold(a.ID, p) {
		return true
	}
	h, lbl, hasLbl := splitHarnessLabel(p)
	if hasLbl {
		if h != a.Harness {
			return false
		}
		return strings.EqualFold(a.Label, lbl) ||
			(a.Provider != "" && strings.EqualFold(a.Provider, lbl))
	}
	if h != state.AgentUnknown {
		return a.Harness == h
	}
	return strings.EqualFold(a.Label, p)
}

func expandHome(path, homeDir string) string {
	if path == "" {
		return ""
	}
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if path == "~" {
		return homeDir
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(homeDir, path[2:])
	}
	return path
}

func cleanAbs(p string) string {
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func fileExists(p string) bool {
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	if p == "" {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
