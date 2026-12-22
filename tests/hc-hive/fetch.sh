#!/usr/bin/env bash
# tests/hc-hive/fetch.sh <cache-dir> — the pinned hc, Claude Code, opencode and codex binaries for the hc-hive suite.
#
# Each is fetched by version and checked against a pinned sha256 before it is unpacked; a cached
# tarball is checked again on every run. Afterwards <cache-dir>/bin holds `hc`, `claude`, `opencode`
# and `codex`.
# Nothing here runs any of them: hc started outside the sandbox would start a core in the real
# HOME (and turn on systemd lingering).
set -euo pipefail

HC_VERSION=0.1.23
HC_URL="https://releases.herdr.dev/core/$HC_VERSION/herdr-core-linux-x86_64.tar.gz"
HC_SHA256=c2779a183d8dae5183e08a3492b7fcb24e95d5da26386428365a884a9c02066d

CLAUDE_VERSION=2.1.353
CLAUDE_URL="https://registry.npmjs.org/@anthropic-ai/claude-code-linux-x64/-/claude-code-linux-x64-$CLAUDE_VERSION.tgz"
CLAUDE_SHA256=5f988c55cc8cd6f5bfaa8158ab31c46cfacb715d1123f068c1eccfb7c79e7e87

OPENCODE_VERSION=2.5.1
OPENCODE_URL="https://github.com/anomalyco/opencode/releases/download/v$OPENCODE_VERSION/opencode-linux-x64.tar.gz"
OPENCODE_SHA256=44fb9fb3de611c98ea42a1f5b5fc016952044f69afafd392b86f867b64291def

CODEX_VERSION=0.179.0
CODEX_URL="https://github.com/openai/codex/releases/download/rust-v$CODEX_VERSION/codex-x86_64-unknown-linux-musl.tar.gz"
CODEX_SHA256=8b465d21c85547983e2b4c789f5c05075b746fcff7cd67455b65481c78c93e74

cache=${1:?usage: fetch.sh <cache-dir>}
[ "$(uname -sm)" = "Linux x86_64" ] || { echo "fetch.sh: only linux x86_64 is pinned" >&2; exit 2; }
mkdir -p "$cache/bin"

# get <name> <url> <sha256>: <cache>/<name>.tgz, verified.
get() {
  local f="$cache/$1.tgz"
  if [ -f "$f" ] && echo "$3  $f" | sha256sum -c --status; then
    return
  fi
  curl -fsSL --retry 3 -o "$f.part" "$2"
  if ! echo "$3  $f.part" | sha256sum -c --status; then
    echo "fetch.sh: $1 from $2 does not match the pinned sha256 $3" >&2
    exit 1
  fi
  mv "$f.part" "$f"
}

get "hc-$HC_VERSION" "$HC_URL" "$HC_SHA256"
get "claude-$CLAUDE_VERSION" "$CLAUDE_URL" "$CLAUDE_SHA256"
get "opencode-$OPENCODE_VERSION" "$OPENCODE_URL" "$OPENCODE_SHA256"
get "codex-$CODEX_VERSION" "$CODEX_URL" "$CODEX_SHA256"

if [ ! -x "$cache/bin/hc" ] || [ "$(cat "$cache/bin/.hc" 2>/dev/null)" != "$HC_SHA256" ]; then
  tar -xzf "$cache/hc-$HC_VERSION.tgz" -C "$cache/bin" herdr-core
  mv "$cache/bin/herdr-core" "$cache/bin/hc"
  echo "$HC_SHA256" >"$cache/bin/.hc"
fi
if [ ! -x "$cache/bin/claude" ] || [ "$(cat "$cache/bin/.claude" 2>/dev/null)" != "$CLAUDE_SHA256" ]; then
  tar -xzf "$cache/claude-$CLAUDE_VERSION.tgz" -C "$cache/bin" --strip-components=1 package/claude
  chmod +x "$cache/bin/claude"
  echo "$CLAUDE_SHA256" >"$cache/bin/.claude"
fi
if [ ! -x "$cache/bin/opencode" ] || [ "$(cat "$cache/bin/.opencode" 2>/dev/null)" != "$OPENCODE_SHA256" ]; then
  tar -xzf "$cache/opencode-$OPENCODE_VERSION.tgz" -C "$cache/bin" opencode
  echo "$OPENCODE_SHA256" >"$cache/bin/.opencode"
fi
if [ ! -x "$cache/bin/codex" ] || [ "$(cat "$cache/bin/.codex" 2>/dev/null)" != "$CODEX_SHA256" ]; then
  tar -xzf "$cache/codex-$CODEX_VERSION.tgz" -C "$cache/bin" codex-x86_64-unknown-linux-musl
  mv "$cache/bin/codex-x86_64-unknown-linux-musl" "$cache/bin/codex"
  echo "$CODEX_SHA256" >"$cache/bin/.codex"
fi
