#!/usr/bin/env bash
set -euo pipefail

PLUGIN_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

if [[ -x "$PLUGIN_DIR/bin/tmux-agents" ]]; then
    SIDEBAR_BINARY="$PLUGIN_DIR/bin/tmux-agents"
elif command -v tmux-agents &>/dev/null; then
    SIDEBAR_BINARY="$(command -v tmux-agents)"
elif command -v go &>/dev/null; then
    mkdir -p "$PLUGIN_DIR/bin"
    (cd "$PLUGIN_DIR" && CGO_ENABLED=0 go build -o "$PLUGIN_DIR/bin/tmux-agents" ./cmd/tmux-agents)
    SIDEBAR_BINARY="$PLUGIN_DIR/bin/tmux-agents"
else
    tmux display-message "tmux-agents: binary not found and go is not installed"
    exit 0
fi

tmux set -g @agent_sidebar_bin "$SIDEBAR_BINARY"
tmux source-file "$PLUGIN_DIR/tmux-agents.conf"
