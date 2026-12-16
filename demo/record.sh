#!/usr/bin/env bash
# Records the README demo (demo/demo.gif) with real coding agents.
#
#   demo/record.sh            # or: just demo
#
# Requires tmux, git, go, python3, asciinema (3.x) and agg, plus logged-in
# claude, codex and agy CLIs with tmux-agents hooks installed
# (`tmux-agents setup <agent> --install`). It uses checkouts of isess,
# tmux-agents and telepane next to this repository (see demo/setup.sh).
#
# The agents really run: their answers, tool calls and timings differ on every
# take. The driver below types the prompts, waits for real hook state, and
# marks the stretches where agents are just thinking; demo/retime.py then plays
# those faster (the tmux status bar shows the speed while it does).
set -euo pipefail

DEMO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SANDBOX="${TMUX_AGENTS_DEMO_SANDBOX:-${TMPDIR:-/tmp}/tmux-agents-demo}"
export TMUX_AGENTS_DEMO_SANDBOX="$SANDBOX"
OUT="${1:-$DEMO_DIR/demo.gif}"
FF=8 # fast-forward speed

for cmd in tmux git go python3 asciinema agg claude codex agy; do
    command -v "$cmd" >/dev/null || { echo "missing: $cmd" >&2; exit 1; }
done

"$DEMO_DIR/setup.sh"
trap '"$DEMO_DIR/setup.sh" --teardown' EXIT
# shellcheck disable=SC1091
source "$SANDBOX/panes.env"

T=(tmux -L tmux-agents-demo)
CAST="$SANDBOX/demo.cast"
SEGMENTS="$SANDBOX/segments"
: > "$SEGMENTS"

status_of() { # status_of <pane>: the pane's status as tmux-agents stores it
    python3 -c 'import json,sys
try: print(json.load(open(sys.argv[1]))["status"])
except Exception: print("")' "$SANDBOX/state/panes/_${1#%}.json"
}

wait_status() { # wait_status <pane> <status-regex> [timeout]
    local deadline=$((SECONDS + ${3:-300}))
    until [[ "$(status_of "$1")" =~ ^($2)$ ]]; do
        ((SECONDS < deadline)) || { echo "timed out waiting for $1 to be $2" >&2; exit 1; }
        sleep 0.2
    done
}

sidebar_of() { # sidebar_of <window>: the sidebar pane in that window
    "${T[@]}" list-panes -t "$1" -F '#{pane_id} #{@pane_role}' | awk '$2 == "sidebar" { print $1 }'
}

START=0
now() { python3 -c "import time; print(f'{time.time() - $START:.3f}')"; }
fast() { # fast-forward from here on, and say so in the status bar
    echo "$(now) $FF" >> "$SEGMENTS"
    "${T[@]}" set -g status-right "#[fg=colour214,bold] ▶▶ ${FF}x #[default] %H:%M "
}
normal() {
    "${T[@]}" set -g status-right " %H:%M "
    sleep 0.15
    echo "$(now) 1" >> "$SEGMENTS"
}

type_into() { # type_into <pane> <text>: visibly, then submit
    local text="$2" i
    for ((i = 0; i < ${#text}; i++)); do
        "${T[@]}" send-keys -t "$1" -l "${text:i:1}"
        sleep 0.025
    done
    sleep 0.3
    "${T[@]}" send-keys -t "$1" Enter
}
submit() { # submit <pane> <text>: at once (for panes off screen)
    "${T[@]}" send-keys -t "$1" -l "$2"
    sleep 0.3
    "${T[@]}" send-keys -t "$1" Enter
}

START="$(python3 -c 'import time; print(time.time())')"
asciinema rec -q --headless --overwrite -f asciicast-v2 --window-size 180x47 \
    -c "${T[*]} attach -t work:isess" "$CAST" >/dev/null 2>&1 &
REC=$!
until [[ -n "$("${T[@]}" list-clients -F x)" ]]; do sleep 0.1; done
sleep 1

# Two agents on screen, two elsewhere, all on real projects.
submit "$CLAUDE_TA" "Add a short Troubleshooting section to README.md noting that TMUX_AGENTS_STATE_DIR overrides where hook state is stored. Three lines max, don't commit."
submit "$AGY" "List the Go packages under internal/ with a one-line purpose each."
type_into "$CLAUDE_ISESS" "Use an Explore subagent to find where Codex sessions are parsed, then summarize it in two sentences."
type_into "$CODEX" "How does isess search rank results? Answer in 3 short bullets."
sleep 4

# Agents work: watch the sidebar until the Claude Code session in the other
# window asks for approval.
fast
wait_status "$CLAUDE_TA" waiting
sleep 2
normal
sleep 1.5

# Focus the sidebar, filter to Waiting (Tab x3) and jump to that agent.
"${T[@]}" select-pane -t "$(sidebar_of work:isess)"
sleep 0.6
for _ in 1 2 3; do "${T[@]}" send-keys -t "$(sidebar_of work:isess)" Tab; sleep 0.5; done
sleep 0.6
"${T[@]}" send-keys -t "$(sidebar_of work:isess)" Enter
sleep 2

# Approve the edit; the agent finishes.
"${T[@]}" send-keys -t "$CLAUDE_TA" 1
sleep 1
fast
deadline=$((SECONDS + 300))
until [[ "$(status_of "$CLAUDE_TA")" == idle ]]; do # approve any follow-up too
    ((SECONDS < deadline)) || { echo "timed out waiting for $CLAUDE_TA to finish" >&2; exit 1; }
    if [[ "$(status_of "$CLAUDE_TA")" == waiting ]]; then "${T[@]}" send-keys -t "$CLAUDE_TA" 1; sleep 1; fi
    sleep 0.2
done
sleep 1
normal
sleep 1.5

# Back to the sidebar: show every agent again, then this repository's Git tab.
SIDEBAR="$(sidebar_of work:tmux-agents)"
"${T[@]}" select-pane -t "$SIDEBAR"
sleep 0.5
# Each sidebar keeps its own filter: cycle until every project is listed.
for _ in 1 2 3 4 5 6; do
    "${T[@]}" capture-pane -p -t "$SIDEBAR" | grep -q '^telepane' && break
    "${T[@]}" send-keys -t "$SIDEBAR" Tab
    sleep 0.35
done
sleep 1
"${T[@]}" send-keys -t "$SIDEBAR" BTab
sleep 3.5

echo "$(now)" > "$SANDBOX/end"
"${T[@]}" detach-client -a 2>/dev/null || true
for c in $("${T[@]}" list-clients -F '#{client_name}'); do "${T[@]}" detach-client -t "$c"; done
wait "$REC" || true

# Cut the detach (tmux clears the screen), fast-forward, render.
python3 - "$CAST" "$(cat "$SANDBOX/end")" <<'PY'
import json, sys
path, end = sys.argv[1], float(sys.argv[2])
header, *events = open(path).read().splitlines()
events = [e for e in events if json.loads(e)[0] < end]
open(path, "w").write("\n".join([header, *events]) + "\n")
PY
python3 "$DEMO_DIR/retime.py" "$CAST" "$SEGMENTS" "$SANDBOX/demo.fast.cast"
agg -q --font-family "DejaVu Sans Mono,Noto Sans Mono" --font-size 14 \
    --idle-time-limit 3 --last-frame-duration 3 "$SANDBOX/demo.fast.cast" "$OUT"
echo "wrote $OUT"
