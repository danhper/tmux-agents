# tmux-agents

A fast, pure-Go (`CGO_ENABLED=0`) tmux sidebar TUI that monitors AI coding agents (**Claude Code**, **Codex**, **OpenCode**, **Cursor**, and **Antigravity / `agy`**) across all tmux sessions, windows, and panes in real time.

## Highlights

- **Single static Go binary** built with Bubble Tea v2, Lip Gloss v2, Cobra, and `modernc.org/sqlite`.
- **Fast local runtime state + `fsnotify`**: Hooks write atomic per-pane JSON state & activity rings under `$XDG_RUNTIME_DIR/tmux-agents/<server-hash>/` instead of spawning multiple `tmux set-option` calls per event, pushing instant updates to all open sidebars.
- **All 5 coding agents first-class**:
  - **Claude Code**: full lifecycle hooks, subagent tree + parent teardown protection, custom `CLAUDE_CONFIG_DIR` title scanning, and automatic `claude rc` / `remote-control` filtering.
  - **Codex CLI**: hooks + read-only local daemon Unix-domain WebSocket mapping (`setup codex-daemon`), pane-title UUID matching, and daemon hook routing.
  - **OpenCode 2.5+**: embedded TUI plugin (`//go:embed`) running per-pane so shared OpenCode servers still map cleanly to panes.
  - **Cursor**: observation hooks, Claude-replay filtering, and **session titles from both Cursor IDE `state.vscdb` and Cursor CLI JSONL transcripts**.
  - **Antigravity (`agy`)**: subagent filtering, MCP tool naming (`mcp__<server>__<tool>`), transcript tail response previews, and `conversation_summaries.db` titles (including Orca session containers).
- **Rich Activity & Git inspection**:
  - Shell commands (`Bash`, `run_command`, `shell`) are enriched with semantic effect tags (`[rm]`, `[git]`, `[net]`, `[pkg]`, `[write]`) via [`github.com/baum-ai/agentcmd`](https://github.com/baum-ai/agentcmd).
  - Listening TCP ports per pane (`:3000, 5173`), git worktree grouping, `↑ahead ↓behind`, clickable OSC 8 `#PR` links, and desktop notifications (`notify-send` / `osascript`) with 120s cooldown & run-scoped dedup.

## Installation

### Option 1: Standalone binary (no TPM needed)

Install the binary from [GitHub Releases](https://github.com/danhper/tmux-agents/releases) or with Go:

```bash
go install github.com/danhper/tmux-agents/cmd/tmux-agents@latest
# or from a local checkout:
just install
```

Then add a single line to `~/.tmux.conf` (after any `@sidebar_*` option overrides):

```tmux
run-shell 'tmux-agents init'
```

`tmux-agents init` sets `@agent_sidebar_bin` to the running binary and loads the embedded tmux configuration. Run `tmux-agents init --print` to inspect the bundled config and customizable `@sidebar_*` options.

### Option 2: TPM (lightweight `plugin` branch)

In `~/.tmux.conf`:

```tmux
set -g @plugin 'danhper/tmux-agents#plugin'
```

The orphan `plugin` branch contains only `tmux-agents.tmux` (no Go source tree). On load, it uses an existing `tmux-agents` binary on `$PATH` or automatically downloads and SHA-256 verifies the matching GitHub Release binary into `~/.tmux/plugins/tmux-agents/bin/tmux-agents`, then runs `tmux-agents init`. You can optionally pin a release tag with `set -g @tmux_agents_version 'v0.1.0'`.

If you rely on the TPM-downloaded binary without adding it to `$PATH`, pass `--binary` when configuring agent hooks:

```bash
~/.tmux/plugins/tmux-agents/bin/tmux-agents setup claude --install --binary ~/.tmux/plugins/tmux-agents/bin/tmux-agents
```

### Option 3: Local checkout

```bash
just build
```

```tmux
run-shell '/path/to/tmux-agents/tmux-agents.tmux'
```

### Updating

When a newer GitHub release is available, the sidebar TUI shows a compact footer banner (`↑ vX.Y.Z · tmux-agents self-update`, cached for 6 hours; set `TMUX_AGENTS_NO_UPDATE_CHECK=1` to disable).

```bash
tmux-agents self-update --dry-run  # preview available update without changing files
tmux-agents self-update            # download, verify SHA-256, and replace binary
```

## Agent Hook Setup

Each agent can be configured with a single idempotent command (existing configs are preserved and backed up to `.bak`):

```bash
tmux-agents setup claude --install
tmux-agents setup codex --install
tmux-agents setup codex-daemon
tmux-agents setup cursor --install
tmux-agents setup agy --install
tmux-agents setup opencode --install
```

For multiple Claude accounts, pass `CLAUDE_CONFIG_DIR`:

```bash
CLAUDE_CONFIG_DIR=~/.claude.personal tmux-agents setup claude --install
```

Run `tmux-agents setup` with no arguments to print the full JSON manifest, or `tmux-agents setup <agent>` to inspect the snippet without writing files.

## Keybindings (Sidebar TUI)

- `j` / `k` / `↑` / `↓` / `Ctrl-n` / `Ctrl-p`: navigate Filter bar ↔ Panes ↔ Bottom panel
- `Enter`: jump tmux client/window/pane to selected agent
- `Tab`: cycle status filter (`All`, `Running`, `Background`, `Waiting`, `Idle`, `Error`)
- `r`: open repository filter popup
- `Shift-Tab`: toggle bottom `Activity` / `Git` tab
- `Esc`: return focus to panes / close popup
- Mouse: click filter pills, repo dropdown, pane rows, bottom tab titles, or scroll with wheel

## Development

```bash
just check      # fmt-check, vet, test, build
just test-race  # race detector tests
just test-update # regenerate TUI golden snapshots
```

## Credits

This project was originally ported from [hiroppy/tmux-agent-sidebar](https://github.com/hiroppy/tmux-agent-sidebar) and has since been extensively modified and expanded.
