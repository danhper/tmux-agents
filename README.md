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
- **Rich Activity, Git, & Plan Usage inspection**:
  - Shell commands (`Bash`, `run_command`, `shell`) are enriched with semantic effect tags (`[rm]`, `[git]`, `[net]`, `[pkg]`, `[write]`) via [`github.com/baum-ai/agentcmd`](https://github.com/baum-ai/agentcmd).
  - Listening TCP ports per pane (`:3000, 5173`), git worktree grouping, `↑ahead ↓behind`, clickable OSC 8 `#PR` links, and desktop notifications (`notify-send` / `osascript`) with 120s cooldown & run-scoped dedup.
  - **Plan Usage tab** across all 5 harnesses (**Claude Code**, **Codex**, **Antigravity**, **Cursor**, and **OpenCode**) with multi-account auto-discovery, shared disk caching, and configurable tab/account visibility.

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

## Remote sessions

The sidebar can also list agent sessions running on your **other machines**, marked with a muted host label (`atlas`, or `atlas (offline)` and dimmed when the host is unreachable). Remote sessions join the local group of the same repository name, and local rows come first. Press Enter (or click) on one to open it in a local tmux window; the window of an opened session marks its row as active. The Activity tab works for remote rows, and the Git tab only shows a "remote session on <host>" note.

A remote row carries the session's title, like a local one, once the sidebar on the machine that runs the session has stored it. Titles come from the agent's own files, which only that machine can read, so its sidebar writes each title it finds into the pane's state (`session_title`), about ten seconds after it appears or changes. That needs this version of tmux-agents on that machine and a sidebar open there; without them the row is named after the agent, as before.

The `/` jump popup lists the remote sessions too, and after this machine's own panes it lists the other machines' panes that run no agent: shells and any other program. Choosing one opens it the same way. Sidebar panes, panes of unreachable machines and telepane's own viewer windows are left out.

For a pane that has no prompt or response to preview, the popup shows the last lines of its screen under the working directory, so that identical rows (three shells called `fish`) can be told apart. For another machine's pane this needs a `telepane` that knows `telepane capture`; with an older one the preview stays as it was.

A row for a pane that runs no agent ends with where the pane is, as tmux writes it: `session:window`, plus `.pane` when several listed panes share the window. These rows are in tmux's own order, so two shells in the same directory can be told apart by their window number.

The cross-machine plumbing is [`telepane`](https://github.com/danhper/telepane): tmux-agents only reads the files it maintains and runs `telepane open <host>:<pane>`. On **every machine** (including the one running the sidebar), run telepane and tell it to share tmux-agents state with its peers:

```bash
tmux-agents setup telepane            # print the telepane config blocks for this machine
tmux-agents setup telepane --install  # add them to the telepane config (keeps a .bak)
telepane service restart
```

There are two blocks. `[[mirror]]` shares the state of this machine's agent sessions. `[inventory]` publishes each pane's role, which is how the other machines tell this machine's sidebar panes from its shells; a config written before that block existed gets it added by running `--install` again.

Hooks record each pane's repository and branch so remote rows can be grouped without running git remotely. With no telepane runtime directory there is nothing to load and the sidebar looks exactly as before.

```tmux
# Binary used to open remote sessions (default: telepane from PATH)
set -g @sidebar_telepane_bin '/path/to/telepane'
# Other machines' shells and other non-agent panes in the jump popup (default: on)
set -g @sidebar_jump_remote_panes off
```

If the binary is missing or the command fails, the error is shown briefly in the sidebar footer.

## Plan Usage & Bottom Panel Configuration

The bottom panel displays `Activity`, `Git`, and `Usage` tabs by default. Both which bottom tabs appear and which harnesses/accounts are tracked in `Usage` are configurable.

### Tmux Options

```tmux
# Choose which bottom panel tabs to show and their order (default: activity,git,usage)
set -g @sidebar_bottom_tabs 'activity,git,usage'

# Choose which harnesses/accounts to show in the Usage tab (default: auto-discover all)
# Supports harness names, harness:label, inline harness:label=path, and !exclusions:
set -g @sidebar_usage_accounts 'claude:default,claude:personal,codex,agy,!cursor'

# Polling interval in seconds (default: 120, min: 30; cached across windows)
set -g @sidebar_usage_interval '120'
```

### Multi-Account Config (`~/.config/tmux-agents/usage.toml`)

By default, `tmux-agents` auto-discovers accounts across `~/.claude*`, `~/.codex*`, `~/.cursor*` (and Cursor IDE `state.vscdb`), `~/.local/share/opencode/auth.json` (Anthropic, OpenAI, and GitHub Copilot OAuth entries), and `agy` (`agy usage --json`).

For custom account labels, extra environments (e.g. multiple `agy` profiles), or disabling auto-discovery, create `~/.config/tmux-agents/usage.toml` (or set `@sidebar_usage_config`):

```toml
auto_discover = true
refresh_seconds = 120
show = ["claude:work", "claude:personal", "codex", "agy"]
# hide = ["cursor"]

[[accounts]]
harness = "claude"
label = "work"
config_dir = "~/.claude"

[[accounts]]
harness = "claude"
label = "personal"
config_dir = "~/.claude.personal"

[[accounts]]
harness = "agy"
label = "work"
env = { HOME = "/Users/you/.agy-work" }
```

Inspect resolved accounts or fetch current quotas from the CLI:

```bash
tmux-agents usage --list
tmux-agents usage
tmux-agents usage --refresh --json
```

## Keybindings (Sidebar TUI)

- `j` / `k` / `↑` / `↓` / `Ctrl-n` / `Ctrl-p`: navigate Filter bar ↔ Panes ↔ Bottom panel
- `Enter`: jump tmux client/window/pane to selected agent
- `Tab`: cycle status filter (`All`, `Running`, `Background`, `Waiting`, `Idle`, `Error`)
- `r`: open repository filter popup
- `Shift-Tab`: cycle bottom `Activity` / `Git` / `Usage` tabs (also `h` / `l` when bottom panel is focused)
- `R`: force-refresh plan usage when the `Usage` tab is active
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
