#!/usr/bin/env bash
# Builds the sandbox for the README demo: throwaway clones of real projects and
# an isolated tmux server running real coding agents (Claude Code, Codex,
# Antigravity) with your own local credentials and hook configuration.
#
# Run by demo/record.sh, or by hand: `demo/setup.sh && tmux -L tmux-agents-demo attach`.
# Tear down with `demo/setup.sh --teardown`.
#
# Safety:
# - The agents work on clones under $SANDBOX/src whose `origin` is a local bare
#   repository, so nothing they commit or push reaches the real projects.
# - Hooks run the freshly built binary (first on PATH inside the demo server)
#   and write to an isolated state directory, so your own sidebar is untouched.
# - Codex runs its hooks from a shared app-server daemon, which would belong to
#   your main tmux server, so the demo gives it its own CODEX_HOME (a copy of
#   your config, hooks and login). Teardown stops that daemon and copies the
#   login back if Codex refreshed it, so your main login is never invalidated.
set -euo pipefail

DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$DEMO_DIR/.." && pwd)"
SANDBOX="${TMUX_AGENTS_DEMO_SANDBOX:-${TMPDIR:-/tmp}/tmux-agents-demo}"
# Sibling checkouts of the main repository (works from a linked worktree too).
PROJECTS="${TMUX_AGENTS_DEMO_PROJECTS:-$(cd "$(git -C "$ROOT" rev-parse --path-format=absolute --git-common-dir)/../.." && pwd)}"
REAL_CODEX_HOME="${CODEX_HOME:-$HOME/.codex}"
DEMO_CODEX_HOME="$SANDBOX/codex-home"
SOCKET=tmux-agents-demo
T=(tmux -L "$SOCKET")

teardown() {
    "${T[@]}" kill-server 2>/dev/null || true
    if [[ -f "$DEMO_CODEX_HOME/auth.json" ]]; then
        CODEX_HOME="$DEMO_CODEX_HOME" codex app-server daemon stop >/dev/null 2>&1 || true
        python3 - "$DEMO_CODEX_HOME/auth.json" "$REAL_CODEX_HOME/auth.json" <<'EOF'
import json, shutil, sys
demo, real = sys.argv[1:]
if json.load(open(demo)).get("last_refresh", "") > json.load(open(real)).get("last_refresh", ""):
    shutil.copy2(demo, real)
    print("codex refreshed its login during the demo; copied it back to", real)
EOF
    fi
}

if [[ "${1:-}" == --teardown ]]; then
    teardown
    exit 0
fi

teardown
rm -rf "$SANDBOX"
mkdir -p "$SANDBOX/bin" "$SANDBOX/remotes" "$SANDBOX/state" "$SANDBOX/src" "$DEMO_CODEX_HOME"

(cd "$ROOT" && CGO_ENABLED=0 go build -o "$SANDBOX/bin/tmux-agents" ./cmd/tmux-agents)

clone() { # clone <project>: a working copy of the project's current HEAD
    local src
    src="$(git -C "$PROJECTS/$1" rev-parse --show-toplevel)"
    git clone -q --bare "$src" "$SANDBOX/remotes/$1.git"
    git clone -q "$SANDBOX/remotes/$1.git" "$SANDBOX/src/$1"
}
for p in tmux-agents isess telepane; do clone "$p"; done

# Codex home for the demo: your config, hooks and login. Hook trust is keyed
# by the hooks file path, so re-key it to the copy.
for f in auth.json config.toml hooks.json AGENTS.md; do
    if [[ -e "$REAL_CODEX_HOME/$f" ]]; then cp -p "$REAL_CODEX_HOME/$f" "$DEMO_CODEX_HOME/"; fi
done
if [[ -d "$REAL_CODEX_HOME/rules" ]]; then cp -rp "$REAL_CODEX_HOME/rules" "$DEMO_CODEX_HOME/"; fi
sed -i "s|$REAL_CODEX_HOME/hooks.json|$DEMO_CODEX_HOME/hooks.json|g" "$DEMO_CODEX_HOME/config.toml"
sed -i '1i check_for_update_on_startup = false' "$DEMO_CODEX_HOME/config.toml"

"${T[@]}" -f /dev/null new-session -d -s work -n isess -x 180 -y 46 -c "$SANDBOX/src/isess"
"${T[@]}" set -g default-terminal tmux-256color
"${T[@]}" set -g status-style "bg=colour236,fg=colour250"
"${T[@]}" set -g pane-border-style "fg=colour238"
"${T[@]}" set -g pane-active-border-style "fg=colour75"
"${T[@]}" set -g mouse on
"${T[@]}" set -g escape-time 10
"${T[@]}" set -g focus-events on
"${T[@]}" set -g status-left "[#S] "
"${T[@]}" set -g status-left-length 20
"${T[@]}" set -g status-right " %H:%M "
"${T[@]}" set -g status-right-length 40
"${T[@]}" set -g set-titles off
"${T[@]}" set -g allow-rename off
"${T[@]}" set -g automatic-rename off
"${T[@]}" set -g @sidebar_width 44
"${T[@]}" set -g @sidebar_bottom_height 16
"${T[@]}" set -g @sidebar_bottom_tabs activity,git
"${T[@]}" set -g @sidebar_auto_create off
"${T[@]}" set -g @sidebar_notifications off
"${T[@]}" set-environment -g PATH "$SANDBOX/bin:$PATH"
"${T[@]}" set-environment -g TMUX_AGENTS_NO_UPDATE_CHECK 1
"${T[@]}" set-environment -g TMUX_AGENTS_STATE_DIR "$SANDBOX/state"
if [[ -n "${CLAUDE_CONFIG_DIR:-}" ]]; then "${T[@]}" set-environment -g CLAUDE_CONFIG_DIR "$CLAUDE_CONFIG_DIR"; fi
"${T[@]}" run-shell "TMUX_AGENTS_STATE_DIR='$SANDBOX/state' '$SANDBOX/bin/tmux-agents' init --binary '$SANDBOX/bin/tmux-agents'"

# Layout: window "isess" has Claude Code beside Codex, window "tmux-agents" has
# Claude Code, and session "side" has Antigravity (telepane). Pane ids are
# saved for demo/record.sh.
P=(-P -F '#{pane_id}')
CLAUDE_ISESS="$("${T[@]}" display -p -t work:isess '#{pane_id}')"
# Only the tmux-agents session asks for approval; the isess one runs in auto mode.
"${T[@]}" respawn-pane -k -t "$CLAUDE_ISESS" "claude --permission-mode auto"
CODEX="$("${T[@]}" split-window "${P[@]}" -h -t "$CLAUDE_ISESS" -c "$SANDBOX/src/isess" "CODEX_HOME='$DEMO_CODEX_HOME' codex")"
CLAUDE_TA="$("${T[@]}" new-window "${P[@]}" -d -t work -n tmux-agents -c "$SANDBOX/src/tmux-agents" "claude --permission-mode default")"
AGY="$("${T[@]}" new-session "${P[@]}" -d -s side -n telepane -x 180 -y 46 -c "$SANDBOX/src/telepane" "agy")"
printf 'CLAUDE_ISESS=%s\nCODEX=%s\nCLAUDE_TA=%s\nAGY=%s\n' "$CLAUDE_ISESS" "$CODEX" "$CLAUDE_TA" "$AGY" > "$SANDBOX/panes.env"

# wait_for <pane> <regex> [timeout]: until the pane shows the text.
wait_for() {
    local deadline=$((SECONDS + ${3:-60}))
    until "${T[@]}" capture-pane -p -t "$1" | grep -qE "$2"; do
        if ((SECONDS > deadline)); then
            echo "timed out waiting for /$2/ in $1:" >&2
            "${T[@]}" capture-pane -p -t "$1" >&2
            exit 1
        fi
        sleep 0.3
    done
}

# accept_trust <pane> <keys...>: answer the agent's "trust this folder?"
# prompt (shown only the first time it sees the folder) and wait until ready.
READY="for shortcuts|shift\+tab to cycle"
accept_trust() {
    local pane="$1"
    shift
    wait_for "$pane" "[Tt]rust (this folder|the contents)|$READY"
    if "${T[@]}" capture-pane -p -t "$pane" | grep -qE "[Tt]rust (this folder|the contents)"; then
        "${T[@]}" send-keys -t "$pane" "$@"
    fi
    wait_for "$pane" "$READY"
}
accept_trust "$CLAUDE_ISESS" Down Enter
accept_trust "$CLAUDE_TA" Down Enter
accept_trust "$CODEX" Enter
# Codex's /clear also drops its startup notices. Codex may echo the text late
# or drop the first Enter while it is still starting, so keep pressing Enter
# while "/clear" is in the composer, until it has stayed empty for two checks.
sleep 2
"${T[@]}" send-keys -t "$CODEX" -l /clear
empty=0
for _ in $(seq 40); do
    sleep 0.7
    screen="$("${T[@]}" capture-pane -p -t "$CODEX")"
    if grep -q "› /clear" <<<"$screen"; then
        empty=0
        "${T[@]}" send-keys -t "$CODEX" Enter
    elif grep -q "Ask Codex to do anything" <<<"$screen"; then
        empty=$((empty + 1))
        ((empty < 2)) || break
    fi
done
((empty >= 2)) || { echo "codex did not clear" >&2; exit 1; }
# Antigravity's banner shows the account e-mail: it lives in a session the
# recording never shows (the sidebar still tracks it).
accept_trust "$AGY" Enter

for w in work:isess work:tmux-agents side:telepane; do
    "${T[@]}" run-shell -t "$w" "TMUX_AGENTS_STATE_DIR='$SANDBOX/state' '$SANDBOX/bin/tmux-agents' toggle --create-only '#{window_id}' '#{pane_current_path}'"
done
"${T[@]}" select-window -t work:isess
"${T[@]}" select-pane -t "$CLAUDE_ISESS"
echo "tmux-agents demo ready"
