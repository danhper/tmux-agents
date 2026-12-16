#!/usr/bin/env bash
# Scripted stand-in for a coding agent, used only to record the README demo.
#
# Launched via `exec -a <agent>` so tmux-agents' process scan sees a live
# claude/codex/agy process, and it fires real `tmux-agents hook` events, so
# everything the sidebar shows comes from the normal hook pipeline.
#
# Usage: fake-agent.sh <scenario>
set -uo pipefail

SCENARIO="$1"
BIN="${TMUX_AGENTS_DEMO_BIN:?}"
SID="demo-$SCENARIO-$$"

dim=$'\e[2m' bold=$'\e[1m' reset=$'\e[0m'
green=$'\e[32m' yellow=$'\e[33m' blue=$'\e[34m' magenta=$'\e[35m' cyan=$'\e[36m'

AGENT=claude

json() { python3 -c 'import json,sys; print(json.dumps(dict(zip(sys.argv[1::2], sys.argv[2::2]))))' "$@"; }

hook() { # hook <event> <json>
    printf '%s' "$2" | "$BIN" hook "$AGENT" "$1" >/dev/null 2>&1 || true
}

start() {
    if [[ "$AGENT" == agy ]]; then
        hook session-start "{\"conversationId\":\"$SID\",\"cwd\":\"$PWD\"}"
    else
        hook session-start "{\"session_id\":\"$SID\",\"cwd\":\"$PWD\",\"source\":\"startup\"}"
    fi
}

prompt() {
    printf '%s❯%s %s\n\n' "$bold$cyan" "$reset" "$1"
    if [[ "$AGENT" == agy ]]; then
        hook user-prompt-submit "$(json conversationId "$SID" cwd "$PWD" lastUserInput "$1")"
    else
        hook user-prompt-submit "$(json session_id "$SID" cwd "$PWD" prompt "$1")"
    fi
}

tool() { # tool <Name> <input-key> <input-value> <display>
    printf '  %s●%s %s%s%s(%s)\n' "$green" "$reset" "$bold" "$1" "$reset" "$4"
    if [[ "$AGENT" == agy ]]; then
        hook activity-log "{\"conversationId\":\"$SID\",\"toolCall\":{\"name\":\"$1\",\"args\":$(json "$2" "$3")}}"
    else
        hook activity-log "{\"session_id\":\"$SID\",\"cwd\":\"$PWD\",\"tool_name\":\"$1\",\"tool_input\":$(json "$2" "$3"),\"tool_response\":\"ok\"}"
    fi
}

say() { printf '  %s%s%s\n' "$dim" "$1" "$reset"; }

ask() { # ask <question>
    printf '\n  %s⚠ Permission needed:%s %s\n  %s[y] allow  [n] deny%s\n' "$yellow$bold" "$reset" "$1" "$dim" "$reset"
    hook notification "{\"session_id\":\"$SID\",\"cwd\":\"$PWD\",\"notification_type\":\"permission_prompt\"}"
}

subagent_start() { hook subagent-start "{\"session_id\":\"$SID\",\"agent_id\":\"$1\",\"agent_type\":\"$2\"}"; printf '  %s◆ Task%s(%s)\n' "$magenta" "$reset" "$2"; }
subagent_stop()  { hook subagent-stop  "{\"session_id\":\"$SID\",\"agent_id\":\"$1\",\"agent_type\":\"$2\"}"; }

done_msg() {
    printf '\n  %s✓%s %s\n\n' "$green$bold" "$reset" "$1"
    if [[ "$AGENT" == agy ]]; then
        hook stop "$(json conversationId "$SID" cwd "$PWD" terminationReason "COMPLETED" lastMessage "$1")"
    else
        hook stop "$(json session_id "$SID" cwd "$PWD" last_assistant_message "$1")"
    fi
}

header() { printf '%s%s%s %s· ~/src/%s%s\n\n' "$bold$blue" "$1" "$reset" "$dim" "${PWD##*/}" "$reset"; }

touch_file() { mkdir -p "$(dirname "$1")" && echo "// edited by agent" >> "$1"; }

cleanup() { [[ -n "${SERVER_PID:-}" ]] && kill "$SERVER_PID" 2>/dev/null; }
trap cleanup EXIT

clear
case "$SCENARIO" in
web)
    header "Claude Code"
    start
    tmux wait-for demo-go
    sleep 0.2
    prompt "Add a dark mode toggle to the settings page"
    sleep 0.35; tool Read file_path "$PWD/src/pages/Settings.tsx" "src/pages/Settings.tsx"
    sleep 0.35; tool Grep pattern "useTheme" "useTheme"
    sleep 0.35; touch_file src/theme/ThemeProvider.tsx; tool Edit file_path "$PWD/src/theme/ThemeProvider.tsx" "src/theme/ThemeProvider.tsx"
    sleep 0.35; touch_file src/pages/Settings.tsx; tool Edit file_path "$PWD/src/pages/Settings.tsx" "src/pages/Settings.tsx"
    sleep 0.3; touch_file src/components/ThemeToggle.tsx; tool Write file_path "$PWD/src/components/ThemeToggle.tsx" "src/components/ThemeToggle.tsx"
    python3 -m http.server 5173 --bind 127.0.0.1 >/dev/null 2>&1 &
    SERVER_PID=$!
    sleep 0.35; tool Bash command "npm run dev &" "npm run dev"
    sleep 0.35; ask "npm install @radix-ui/react-switch"
    while read -rsn1 key && [[ "$key" != y ]]; do :; done
    printf '  %sallowed%s\n\n' "$dim" "$reset"
    touch_file package.json
    tool Bash command "npm install @radix-ui/react-switch" "npm install @radix-ui/react-switch"
    sleep 0.4; tool Bash command "npm test -- settings" "npm test -- settings"
    sleep 0.4
    done_msg "Dark mode toggle added to Settings; all 14 settings tests pass."
    ;;
api)
    AGENT=codex
    header "Codex"
    start
    tmux wait-for demo-go
    sleep 0.3
    prompt "Fix the N+1 query in GET /orders"
    sleep 0.45; tool shell command "rg -n 'orders' internal/http" "rg -n 'orders' internal/http"
    sleep 0.5; tool apply_patch command "apply_patch internal/store/orders.go" "internal/store/orders.go"
    sleep 0.5; tool shell command "go test ./internal/store/..." "go test ./internal/store/..."
    sleep 0.5; tool shell command "rm -rf tmp/bench-cache" "rm -rf tmp/bench-cache"
    sleep 0.6
    done_msg "Orders now preload line items in one query (41 → 2 queries per request)."
    ;;
docs)
    header "Claude Code"
    start
    tmux wait-for demo-go
    sleep 0.4
    prompt "Document the new webhooks API"
    sleep 0.3; subagent_start a7c2e Explore
    sleep 0.4; tool Read file_path "$PWD/api/webhooks.md" "api/webhooks.md"
    sleep 0.4; tool Glob pattern "**/*.mdx" "**/*.mdx"
    sleep 0.5; subagent_stop a7c2e Explore
    sleep 0.4; touch_file guides/webhooks.mdx; tool Write file_path "$PWD/guides/webhooks.mdx" "guides/webhooks.mdx"
    sleep 0.4; tool WebFetch url "https://example.com/spec" "example.com/spec"
    sleep 2.6
    done_msg "Wrote guides/webhooks.mdx with retry and signature sections."
    ;;
infra)
    AGENT=agy
    header "Antigravity"
    start
    tmux wait-for demo-go
    sleep 0.5
    prompt "Bump the Postgres chart to 16.4"
    sleep 0.45; tool view_file AbsolutePath "$PWD/charts/postgres/values.yaml" "charts/postgres/values.yaml"
    sleep 0.5; tool run_command CommandLine "helm dependency update charts/postgres" "helm dependency update"
    sleep 0.5; tool replace_file_content TargetFile "$PWD/charts/postgres/Chart.yaml" "charts/postgres/Chart.yaml"
    sleep 0.5; tool run_command CommandLine "helm lint charts/postgres" "helm lint charts/postgres"
    sleep 0.4
    printf '\n  %s✗ helm lint: values.yaml: image.tag must be a string%s\n\n' "$bold"$'\e[31m' "$reset"
    hook stop "$(json conversationId "$SID" cwd "$PWD" terminationReason ERROR error "helm lint failed: image.tag must be a string")"
    ;;
esac

# Stay alive (as the "agent" process) until tmux kills the pane.
while :; do sleep 3600; done
