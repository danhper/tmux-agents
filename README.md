# tmux-agents

A fast tmux sidebar TUI for monitoring AI coding agents (**Claude Code**, **Codex**, **OpenCode**, **Cursor**, and **Antigravity / `agy`**) across all sessions, windows, and panes in real time.

![tmux-agents demo: real Claude Code, Codex and Antigravity sessions on three projects; the sidebar jumps to the one awaiting approval, then shows its Git changes](demo/demo.gif)

## Features

- **Live agent overview**: track status (`Running`, `Waiting`, `Idle`, `Error`), subagents, and listening ports across every tmux pane, and jump straight to any agent with `Enter`.
- **Activity, Git & Plan Usage panel**: inspect recent tool calls (with shell tags like `[rm]`, `[git]`, `[net]`), git status/worktrees and clickable `#PR` links, plus multi-account plan quotas across all 5 agents.
- **Zero-bloat setup**: single static Go binary with instant file-watched updates, status/repo filtering, mouse support, and desktop notifications.

## Install

### Standalone

Download a binary from [GitHub Releases](https://github.com/danhper/tmux-agents/releases) or install with Go:

```bash
go install github.com/danhper/tmux-agents/cmd/tmux-agents@latest
```

Add to `~/.tmux.conf` (after any `@sidebar_*` options):

```tmux
run-shell 'tmux-agents init'
```

### TPM

Add to `~/.tmux.conf` (auto-downloads the matching release binary; optionally pin with `set -g @tmux_agents_version 'v0.1.0'`):

```tmux
set -g @plugin 'danhper/tmux-agents#plugin'
```

### Local checkout

```bash
just build
```

```tmux
run-shell '/path/to/tmux-agents/tmux-agents.tmux'
```

## Setup Agent Hooks

Run the setup command for each agent you use (idempotent; backs up existing configs to `.bak`):

```bash
tmux-agents setup claude --install
tmux-agents setup codex --install
tmux-agents setup codex-daemon      # optional: daemon session mapping
tmux-agents setup cursor --install
tmux-agents setup agy --install
tmux-agents setup opencode --install
```

- **Multiple Claude accounts**: `CLAUDE_CONFIG_DIR=~/.claude.personal tmux-agents setup claude --install`
- **TPM binary not on `$PATH`**: pass `--binary ~/.tmux/plugins/tmux-agents/bin/tmux-agents` to `setup`
- **Preview without writing**: omit `--install` (e.g. `tmux-agents setup claude`)

## Keybindings

| Key | Action |
| --- | --- |
| `prefix + e` / `E` | Toggle sidebar in current window / all windows |
| `j` / `k` / `↑` / `↓` | Navigate filter bar, panes, and bottom panel (`Ctrl-n`/`Ctrl-p` and mouse also work) |
| `Enter` | Jump to selected agent pane |
| `Tab` | Cycle status filter (`All`, `Running`, `Background`, `Waiting`, `Idle`, `Error`) |
| `r` | Open repository filter popup |
| `Shift-Tab` | Switch bottom tab (`Activity` / `Git` / `Usage`; `h`/`l` when focused) |
| `R` | Force-refresh `Usage` tab |
| `Esc` | Return focus to panes / close popup |

## Remote sessions (optional)

With [`telepane`](https://github.com/danhper/telepane), the sidebar and `/` jump popup also list agents (and other panes) on your other machines, grouped by repo with a muted host label. Press `Enter` or click to open a remote pane in a local tmux window; desktop notifications route to whichever machine you used last (falling back locally if unreachable). Without telepane set up, everything stays local.

Run on each machine:

```bash
tmux-agents setup telepane --install  # add mirror & pane inventory (creates .bak; omit --install to preview)
telepane service restart
```

```tmux
set -g @sidebar_remote 'on'                        # off disables all telepane integration
set -g @sidebar_jump_remote_panes 'on'             # include remote non-agent panes in `/` jump popup
set -g @sidebar_notifications_via_telepane 'on'    # route notifications via `telepane notify`
set -g @sidebar_telepane_bin 'telepane'            # override telepane binary path
```

## Configuration

Set options in `~/.tmux.conf` before `tmux-agents init`. Run `tmux-agents init --print` to view all `@sidebar_*` options (width, position, keys, permission badges, notifications, colors, icons).

```tmux
set -g @sidebar_width '15%'
set -g @sidebar_position 'left'                     # left | right
set -g @sidebar_bottom_tabs 'activity,git,usage'    # tabs & order
set -g @sidebar_usage_accounts 'claude:default,claude:personal,codex,agy,!cursor'
set -g @sidebar_usage_interval '120'                # seconds (min: 30)
```

Plan usage auto-discovers accounts across all 5 agents by default. You can inspect quotas from the CLI (`tmux-agents usage`, `--list`, `--refresh --json`).

<details>
<summary>Custom multi-account config (<code>~/.config/tmux-agents/usage.toml</code>)</summary>

Set `@sidebar_usage_config` to override the file path.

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

</details>

## Updating

The sidebar footer notifies you when a new release is available (set `TMUX_AGENTS_NO_UPDATE_CHECK=1` to disable).

```bash
tmux-agents self-update             # download, verify SHA-256, and replace binary
tmux-agents self-update --dry-run   # preview without modifying files
```

## Development

```bash
just check        # fmt-check, vet, test, build
just test-race    # race detector tests
just test-update  # regenerate TUI golden snapshots
just demo         # re-record demo/demo.gif with real agents (see demo/record.sh)
```

## Credits

Originally ported from [hiroppy/tmux-agent-sidebar](https://github.com/hiroppy/tmux-agent-sidebar) and extensively expanded.
