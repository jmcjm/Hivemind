# tests/hc-hive/sandbox.sh — sourced: an isolated hc core with Claude Code, offline.
#
#   sb_up <bin-dir> <hc-hive>   start the sandbox: <bin-dir> holds the pinned hc, claude, opencode and codex
#   sb <cmd...>                 run a command inside it, with the sandbox environment only
#   sb_down                     stop the core, the stand-in API and the namespace
#
# What isolates it: a throwaway HOME and XDG dirs, HC_SESSION=hchive-test with a runtime dir of its
# own (which also keeps hc out of systemd and lingering), and a network namespace with only
# loopback up, so neither the core nor Claude Code can reach anything but the stand-in Messages
# API (fake-anthropic.py). Claude Code's default account is the throwaway HOME's (~/.claude.json,
# ~/.claude linked to $SB/claude), with onboarding, the dummy API key and folder trust settled, so
# no dialog waits for a person; sb_account adds a named one (~/.claude-<name>).
#
# Sets SB (sandbox root), SB_RT (runtime dir), SB_API_LOG.

SB_HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
SB_PORT=${SB_PORT:-18555}
SB_KEY=sk-ant-api03-hchive-sandbox-not-a-real-key-0123456789

sb_env() {
  printf '%s\n' \
    "HOME=$SB/home" "USER=${USER:-tester}" "LOGNAME=${USER:-tester}" SHELL=/bin/bash TERM=xterm-256color \
    "XDG_CONFIG_HOME=$SB/home/.config" "XDG_STATE_HOME=$SB/home/.local/state" \
    "XDG_DATA_HOME=$SB/home/.local/share" "XDG_CACHE_HOME=$SB/home/.cache" \
    "XDG_RUNTIME_DIR=$SB_RT" HC_SESSION=hchive-test \
    "PATH=$SB/bin:/usr/local/bin:/usr/bin:/bin" LC_ALL=C.UTF-8 TZ=UTC DO_NOT_TRACK=1 \
    "ANTHROPIC_API_KEY=$SB_KEY" \
    "ANTHROPIC_BASE_URL=http://127.0.0.1:$SB_PORT" CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 \
    DISABLE_AUTOUPDATER=1 "HIVE_DIR=$SB/hc-hive" "HIVE_SHARED_DIR=$SB/herdr-hive"
}

# The net namespace is owned by the outer user namespace: setns into it needs a capability there,
# so it is entered from the outer one first (older nsenter cannot do it from the inner one).
sb() {
  local -a envv
  mapfile -t envv < <(sb_env)
  nsenter -t "$(cat "$SB/keeper.pid")" -U -n --preserve-credentials -- \
    nsenter -t "$(cat "$SB/inner.pid")" -U --preserve-credentials -- env -i "${envv[@]}" "$@"
}

# sb_alive: the sandbox's namespace keepers still run.
sb_alive() { kill -0 "$(cat "$SB/keeper.pid")" 2>/dev/null && kill -0 "$(cat "$SB/inner.pid")" 2>/dev/null; }

# sb_trust <dir> [<.claude.json>]: Claude Code starts in <dir> without the folder-trust dialog.
sb_trust() {
  python3 -I - "${2:-$SB/home/.claude.json}" "$1" <<'EOF'
import json, sys
path, folder = sys.argv[1], sys.argv[2]
d = json.load(open(path))
d.setdefault("projects", {})[folder] = {"hasTrustDialogAccepted": True, "hasCompletedProjectOnboarding": True,
                                        "allowedTools": []}
json.dump(d, open(path, "w"))
EOF
}

# sb_seed <config dir> <.claude.json>: an account past onboarding, with the dummy key approved.
sb_seed() {
  printf '{"skipDangerousModePermissionPrompt":true,"autoUpdates":false}\n' >"$1/settings.json"
  printf '{"hasCompletedOnboarding":true,"theme":"dark","bypassPermissionsModeAccepted":true,"autoUpdates":false,"customApiKeyResponses":{"approved":["%s"],"rejected":[]},"projects":{}}\n' \
    "${SB_KEY: -20}" >"$2"
}

# sb_account <name>: a named Claude account, ~/.claude-<name>, that hive takes as logged in.
sb_account() {
  local d=$SB/home/.claude-$1
  mkdir -p "$d"
  printf '{}\n' >"$d/.credentials.json"
  sb_seed "$d" "$d/.claude.json"
}

sb_up() {
  local bin=$1 hchive=$2
  SB=$(mktemp -d)
  # Socket paths are capped at 107 bytes: the runtime dir must be short.
  SB_RT=$(mktemp -d /tmp/hch.XXXXXX)
  SB_API_LOG=$SB/api.log
  mkdir -p "$SB/bin" "$SB/home/.config/herdr-core" "$SB/claude" "$SB/work" "$SB/hc-hive" "$SB/herdr-hive/rules"
  ln -s "$bin/hc" "$SB/bin/hc"
  ln -s "$bin/claude" "$SB/bin/claude"
  ln -s "$bin/opencode" "$SB/bin/opencode"
  ln -s "$bin/codex" "$SB/bin/codex"
  ln -s "$hchive" "$SB/bin/hc-hive"
  printf 'shell = ["/bin/bash"]\n' >"$SB/home/.config/herdr-core/config.toml"
  # zsh reads the machine's rc files too: Ubuntu's /etc/zsh/zshrc runs compinit, which stops at a
  # question when /usr/share/zsh is world-writable, as on GitHub's runners.
  echo 'skip_global_compinit=1' >"$SB/home/.zshenv"
  ln -s "$SB/claude" "$SB/home/.claude"
  sb_seed "$SB/claude" "$SB/home/.claude.json"
  sb_trust "$SB/work"
  sb_trust "$SB/hc-hive/coord"
  # The keeper is the namespace: loopback up, then a user namespace mapped back to our own uid,
  # because hc refuses to resume terminals for an elevated core. The outer keeper stays alive, as
  # the owner of the net namespace; the inner one is the namespace the sandbox runs in.
  setsid unshare -rn sh -c 'ip link set lo up || exit 1
    unshare --user --map-user="$1" --map-group="$2" sleep infinity & echo $! >"$3"; wait' \
    sh "$(id -u)" "$(id -g)" "$SB/inner.pid" </dev/null >/dev/null 2>&1 &
  echo $! >"$SB/keeper.pid"
  local i inner
  for i in $(seq 50); do
    inner=$(cat "$SB/inner.pid" 2>/dev/null)
    [ -n "$inner" ] && [ "$(cat "/proc/$inner/comm" 2>/dev/null)" = sleep ] &&
      [ "$(readlink "/proc/$inner/ns/user")" != "$(readlink "/proc/$(cat "$SB/keeper.pid")/ns/user")" ] && break
    sleep 0.1
  done
  sb true || { echo "sb_up: cannot enter the sandbox's namespaces" >&2; return 1; }
  sb setsid python3 -I "$SB_HERE/fake-anthropic.py" "$SB_PORT" "$SB_API_LOG" </dev/null >"$SB/fake.out" 2>&1 &
  for i in $(seq 50); do
    sb python3 -I -c "import socket; socket.create_connection(('127.0.0.1', $SB_PORT), 1)" 2>/dev/null && break
    [ "$i" = 50 ] && { echo "sb_up: the stand-in API does not answer" >&2; return 1; }
    sleep 0.1
  done
  sb hc server start >/dev/null || { echo "sb_up: the hc core does not start" >&2; return 1; }
}

sb_down() {
  [ -n "${SB:-}" ] && [ -f "$SB/keeper.pid" ] || return 0
  sb hc server stop >/dev/null 2>&1 || true
  kill "$(cat "$SB/inner.pid" 2>/dev/null)" "$(cat "$SB/keeper.pid")" 2>/dev/null || true
  # The core, its holders, Claude Code, hooks and the stand-in API are started with setsid and
  # outlive the keeper: whatever still names the sandbox's paths goes.
  pkill -f -- "$SB_RT/" 2>/dev/null || true
  pkill -f -- "$SB/" 2>/dev/null || true
}
