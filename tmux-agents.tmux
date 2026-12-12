#!/usr/bin/env bash
set -euo pipefail

PLUGIN_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="${TMUX_AGENTS_REPO:-danhper/tmux-agents}"
LOCAL_BIN="$PLUGIN_DIR/bin/tmux-agents"
TMPDIR_CLEANUP=""

cleanup() {
    if [[ -n "$TMPDIR_CLEANUP" ]]; then
        rm -rf "$TMPDIR_CLEANUP"
    fi
}
trap cleanup EXIT

fetch_url() {
    local url="$1"
    local dest="$2"
    if command -v curl &>/dev/null; then
        curl -fsSL --connect-timeout 10 --max-time 60 -o "$dest" "$url"
    elif command -v wget &>/dev/null; then
        wget -q --timeout=15 -O "$dest" "$url"
    else
        return 1
    fi
}

sha256_file() {
    local file="$1"
    if command -v sha256sum &>/dev/null; then
        sha256sum "$file" | awk '{print $1}'
    elif command -v shasum &>/dev/null; then
        shasum -a 256 "$file" | awk '{print $1}'
    else
        return 1
    fi
}

detect_platform() {
    local os arch
    case "$(uname -s)" in
        Darwin) os="darwin" ;;
        Linux)  os="linux" ;;
        *)      return 1 ;;
    esac
    case "$(uname -m)" in
        x86_64|amd64)  arch="amd64" ;;
        arm64|aarch64) arch="arm64" ;;
        *)             return 1 ;;
    esac
    printf '%s %s\n' "$os" "$arch"
}

download_release() {
    local version="$1"
    local platform os arch archive base_url expected actual staged
    platform="$(detect_platform)" || return 1
    read -r os arch <<< "$platform"
    archive="tmux-agents-${os}-${arch}.tar.gz"

    if [[ -n "${TMUX_AGENTS_RELEASE_BASE_URL:-}" ]]; then
        base_url="${TMUX_AGENTS_RELEASE_BASE_URL%/}"
    elif [[ -z "$version" || "$version" == "latest" ]]; then
        base_url="https://github.com/${REPO}/releases/latest/download"
    else
        base_url="https://github.com/${REPO}/releases/download/${version}"
    fi

    TMPDIR_CLEANUP="$(mktemp -d)"
    fetch_url "${base_url}/${archive}" "${TMPDIR_CLEANUP}/${archive}" || return 1
    fetch_url "${base_url}/checksums.txt" "${TMPDIR_CLEANUP}/checksums.txt" || return 1

    expected="$(awk -v f="$archive" '$2 == f || $2 == "*"f { print $1; exit }' "${TMPDIR_CLEANUP}/checksums.txt")"
    [[ -n "$expected" ]] || return 1
    actual="$(sha256_file "${TMPDIR_CLEANUP}/${archive}")" || return 1
    [[ "$actual" == "$expected" ]] || return 1

    tar -xzf "${TMPDIR_CLEANUP}/${archive}" -C "$TMPDIR_CLEANUP" tmux-agents || return 1
    [[ -f "${TMPDIR_CLEANUP}/tmux-agents" ]] || return 1

    mkdir -p "$PLUGIN_DIR/bin"
    staged="$PLUGIN_DIR/bin/.tmux-agents.tmp.$$"
    cp "${TMPDIR_CLEANUP}/tmux-agents" "$staged"
    chmod +x "$staged"
    mv -f "$staged" "$LOCAL_BIN"

    rm -rf "$TMPDIR_CLEANUP"
    TMPDIR_CLEANUP=""
}

build_from_source() {
    [[ -f "$PLUGIN_DIR/go.mod" ]] || return 1
    command -v go &>/dev/null || return 1
    mkdir -p "$PLUGIN_DIR/bin"
    (cd "$PLUGIN_DIR" && CGO_ENABLED=0 go build -o "$LOCAL_BIN" ./cmd/tmux-agents)
}

semver_lt() {
    local a="${1#v}" b="${2#v}"
    a="${a%%+*}"
    b="${b%%+*}"
    local a_core="${a%%-*}" b_core="${b%%-*}"
    local a_pre="" b_pre=""
    [[ "$a" == *-* ]] && a_pre="${a#*-}"
    [[ "$b" == *-* ]] && b_pre="${b#*-}"
    local a1 a2 a3 b1 b2 b3
    IFS='.' read -r a1 a2 a3 <<< "$a_core"
    IFS='.' read -r b1 b2 b3 <<< "$b_core"
    [[ "$a1" =~ ^[0-9]+$ && "$a2" =~ ^[0-9]+$ && "$a3" =~ ^[0-9]+$ ]] || return 0
    [[ "$b1" =~ ^[0-9]+$ && "$b2" =~ ^[0-9]+$ && "$b3" =~ ^[0-9]+$ ]] || return 1
    if (( a1 != b1 )); then (( a1 < b1 )); return; fi
    if (( a2 != b2 )); then (( a2 < b2 )); return; fi
    if (( a3 != b3 )); then (( a3 < b3 )); return; fi
    [[ -n "$a_pre" && -z "$b_pre" ]]
}

PINNED_VERSION="$(tmux show-option -gqv @tmux_agents_version 2>/dev/null || true)"
WANT_VERSION="$PINNED_VERSION"
if [[ -z "$WANT_VERSION" && -f "$PLUGIN_DIR/VERSION" ]]; then
    WANT_VERSION="$(tr -d '[:space:]' < "$PLUGIN_DIR/VERSION")"
fi

SIDEBAR_BINARY=""
if [[ -x "$LOCAL_BIN" ]]; then
    if [[ -n "$WANT_VERSION" && "$WANT_VERSION" != "latest" ]]; then
        INSTALLED_VERSION="$("$LOCAL_BIN" version 2>/dev/null || true)"
        if [[ -n "$PINNED_VERSION" ]]; then
            if [[ "$INSTALLED_VERSION" != "$WANT_VERSION" ]]; then
                download_release "$WANT_VERSION" || true
            fi
        elif semver_lt "$INSTALLED_VERSION" "$WANT_VERSION"; then
            download_release "$WANT_VERSION" || true
        fi
    fi
    SIDEBAR_BINARY="$LOCAL_BIN"
elif command -v tmux-agents &>/dev/null; then
    SIDEBAR_BINARY="$(command -v tmux-agents)"
elif download_release "${WANT_VERSION:-latest}"; then
    SIDEBAR_BINARY="$LOCAL_BIN"
elif build_from_source; then
    SIDEBAR_BINARY="$LOCAL_BIN"
else
    tmux display-message "tmux-agents: binary not found (download failed and Go source unavailable)"
    exit 0
fi

"$SIDEBAR_BINARY" init --binary "$SIDEBAR_BINARY"
