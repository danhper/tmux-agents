#!/usr/bin/env bash
# Builds a throwaway sandbox (git repos + an isolated tmux server) with four
# scripted agents, for recording the README demo. Run from demo.tape, or by
# hand: `demo/setup.sh && tmux -L tmux-agents-demo attach`.
set -euo pipefail

DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$DEMO_DIR/.." && pwd)"
SANDBOX="${TMUX_AGENTS_DEMO_SANDBOX:-${TMPDIR:-/tmp}/tmux-agents-demo}"
SOCKET=tmux-agents-demo
BIN="$SANDBOX/bin/tmux-agents"

tmux -L "$SOCKET" kill-server 2>/dev/null || true
rm -rf "$SANDBOX"
mkdir -p "$SANDBOX/bin" "$SANDBOX/remotes" "$SANDBOX/state"

(cd "$ROOT" && CGO_ENABLED=0 go build -o "$BIN" ./cmd/tmux-agents)

export GIT_AUTHOR_NAME=Demo GIT_AUTHOR_EMAIL=demo@example.com
export GIT_COMMITTER_NAME=Demo GIT_COMMITTER_EMAIL=demo@example.com
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_SYSTEM=/dev/null

# make_repo <name> <branch> <ahead> <files...>
make_repo() {
    local name="$1" branch="$2" ahead="$3"
    shift 3
    git init -q --bare -b main "$SANDBOX/remotes/$name.git"
    git clone -q "$SANDBOX/remotes/$name.git" "$SANDBOX/$name" 2>/dev/null
    (
        cd "$SANDBOX/$name"
        for f in "$@"; do mkdir -p "$(dirname "$f")" && echo "// $f" > "$f"; done
        git add -A && git commit -qm "Initial commit"
        git push -q origin main
        if [[ "$branch" != main ]]; then
            git checkout -qb "$branch"
            git push -q -u origin "$branch"
        fi
        for i in $(seq 1 "$ahead"); do
            echo "change $i" >> CHANGELOG.md && git add -A && git commit -qm "WIP $i"
        done
    )
}

make_repo acme-web feat/dark-mode 2 src/pages/Settings.tsx src/theme/ThemeProvider.tsx package.json
make_repo acme-api main 1 internal/store/orders.go internal/http/orders.go go.mod
make_repo acme-infra main 0 charts/postgres/Chart.yaml charts/postgres/values.yaml
git -C "$SANDBOX/acme-web" worktree add -q -b docs/webhooks "$SANDBOX/acme-web-webhooks" main
mkdir -p "$SANDBOX/acme-web-webhooks/api" "$SANDBOX/acme-web-webhooks/guides"

agent() { # agent <argv0> <scenario>
    printf "exec -a %s bash %q %s" "$1" "$DEMO_DIR/fake-agent.sh" "$2"
}

T=(tmux -L "$SOCKET")
"${T[@]}" -f /dev/null new-session -d -s work -n web -x 160 -y 42 -c "$SANDBOX/acme-web"
"${T[@]}" set -g default-terminal tmux-256color
"${T[@]}" set -g status-style "bg=colour236,fg=colour250"
"${T[@]}" set -g pane-border-style "fg=colour238"
"${T[@]}" set -g pane-active-border-style "fg=colour75"
"${T[@]}" set -g mouse on
"${T[@]}" set -g status-left "[#S] "
"${T[@]}" set -g status-right " %H:%M "
"${T[@]}" set -g set-titles off
"${T[@]}" set -g @sidebar_width 42
"${T[@]}" set -g @sidebar_bottom_height 12
"${T[@]}" set -g @sidebar_bottom_tabs activity,git
"${T[@]}" set -g @sidebar_auto_create off
"${T[@]}" set -g @sidebar_notifications off
"${T[@]}" set-environment -g TMUX_AGENTS_NO_UPDATE_CHECK 1
"${T[@]}" set-environment -g TMUX_AGENTS_STATE_DIR "$SANDBOX/state"
"${T[@]}" set-environment -g TMUX_AGENTS_DEMO_BIN "$BIN"
"${T[@]}" set-environment -g CLAUDE_CONFIG_DIR "$SANDBOX/claude-config"
"${T[@]}" set-environment -g CODEX_HOME "$SANDBOX/codex-home"
"${T[@]}" run-shell "TMUX_AGENTS_STATE_DIR='$SANDBOX/state' '$BIN' init --binary '$BIN'"

"${T[@]}" respawn-pane -k -t work:web "$(agent claude web)"
"${T[@]}" split-window -h -t work:web -c "$SANDBOX/acme-api" "$(agent codex api)"
"${T[@]}" new-window -d -t work -n docs -c "$SANDBOX/acme-web-webhooks" "$(agent claude docs)"
"${T[@]}" new-session -d -s ops -n infra -x 160 -y 42 -c "$SANDBOX/acme-infra" "$(agent agy infra)"

for w in work:web work:docs ops:infra; do
    "${T[@]}" run-shell -t "$w" "TMUX_AGENTS_STATE_DIR='$SANDBOX/state' '$BIN' toggle --create-only '#{window_id}' '#{pane_current_path}'"
done
"${T[@]}" select-pane -t work:web.1
"${T[@]}" select-window -t work:docs
"${T[@]}" select-pane -t work:docs.1
echo "tmux-agents demo ready"
