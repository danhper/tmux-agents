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
