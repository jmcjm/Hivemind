# tests/hc-hive/sandbox.sh — sourced: an isolated hc core with Claude Code, offline.
#
#   sb_up <bin-dir> <hc-hive>   start the sandbox: <bin-dir> holds the pinned hc, claude, opencode and codex
#   sb <cmd...>                 run a command inside it, with the sandbox environment only
#   sb_machine <name>           connect a second machine to the sandbox's core (hc machine add --via)
#   sb_on <name> <cmd...>       run a command on that machine
#   sb_down                     stop the cores, the stand-in API and the namespace
#
# What isolates it: a throwaway HOME and XDG dirs, HC_SESSION=hchive-test with a runtime dir of its
# own (which also keeps hc out of systemd and lingering), and a network namespace with only
# loopback up, so neither the core nor Claude Code can reach anything but the stand-in Messages
# API (fake-anthropic.py). Claude Code's default account is the throwaway HOME's (~/.claude.json,
# ~/.claude linked to $SB/claude), with onboarding, the dummy API key and folder trust settled, so
# no dialog waits for a person; sb_account adds a named one (~/.claude-<name>).
#
# A machine is a core of its own in the same namespace, with the same stand-in API: its root is
# $SB/<name>, laid out as $SB is, its runtime dir $SB_RT/<name>.
#
# Sets SB (sandbox root), SB_RT (runtime dir), SB_API_LOG.

SB_HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
SB_PORT=${SB_PORT:-18555}
SB_KEY=sk-ant-api03-hchive-sandbox-not-a-real-key-0123456789

sb_env() { # sb_env <root> <runtime dir>
  printf '%s\n' \
    "HOME=$1/home" "USER=${USER:-tester}" "LOGNAME=${USER:-tester}" SHELL=/bin/bash TERM=xterm-256color \
    "XDG_CONFIG_HOME=$1/home/.config" "XDG_STATE_HOME=$1/home/.local/state" \
    "XDG_DATA_HOME=$1/home/.local/share" "XDG_CACHE_HOME=$1/home/.cache" \
    "XDG_RUNTIME_DIR=$2" HC_SESSION=hchive-test \
    "PATH=$1/bin:/usr/local/bin:/usr/bin:/bin" LC_ALL=C.UTF-8 TZ=UTC DO_NOT_TRACK=1 \
    "ANTHROPIC_API_KEY=$SB_KEY" \
    "ANTHROPIC_BASE_URL=http://127.0.0.1:$SB_PORT" CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 \
    DISABLE_AUTOUPDATER=1 "HIVE_DIR=$1/hc-hive" "HIVE_SHARED_DIR=$1/herdr-hive"
}

# The net namespace is owned by the outer user namespace: setns into it needs a capability there,
# so it is entered from the outer one first (older nsenter cannot do it from the inner one).
sb_in() { # sb_in <root> <runtime dir> <cmd...>
  local -a envv
  mapfile -t envv < <(sb_env "$1" "$2")
  shift 2
  nsenter -t "$(cat "$SB/keeper.pid")" -U -n --preserve-credentials -- \
    nsenter -t "$(cat "$SB/inner.pid")" -U --preserve-credentials -- env -i "${envv[@]}" "$@"
}
sb() { sb_in "$SB" "$SB_RT" "$@"; }
sb_on() { local m=$1; shift; sb_in "$SB/$m" "$SB_RT/$m" "$@"; }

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

# sb_account <name>: a named Claude account, ~/.claude-<name>, that hc-hive takes as logged in.
sb_account() {
  local d=$SB/home/.claude-$1
  mkdir -p "$d"
  printf '{}\n' >"$d/.credentials.json"
  sb_seed "$d" "$d/.claude.json"
}

# sb_ask_bypass <config dir>: nobody has accepted the bypass mode on this account.
sb_ask_bypass() {
  printf '{"autoUpdates":false}\n' >"$1/settings.json"
  sed -i 's/"bypassPermissionsModeAccepted":true,//' "$1/.claude.json"
}

sb_root() { # sb_root <root> <bin-dir> <hc-hive>: a machine's HOME, programs and data directories
  mkdir -p "$1/bin" "$1/home/.config/herdr-core" "$1/claude" "$1/work" "$1/hc-hive" "$1/herdr-hive/rules"
  ln -s "$2/hc" "$1/bin/hc"
  ln -s "$2/claude" "$1/bin/claude"
  ln -s "$2/opencode" "$1/bin/opencode"
  ln -s "$2/codex" "$1/bin/codex"
  ln -s "$3" "$1/bin/hc-hive"
  printf 'shell = ["/bin/bash"]\n' >"$1/home/.config/herdr-core/config.toml"
  # zsh reads the machine's rc files too: Ubuntu's /etc/zsh/zshrc runs compinit, which stops at a
  # question when /usr/share/zsh is world-writable, as on GitHub's runners.
  echo 'skip_global_compinit=1' >"$1/home/.zshenv"
  ln -s "$1/claude" "$1/home/.claude"
  sb_seed "$1/claude" "$1/home/.claude.json"
  sb_trust "$1/work" "$1/home/.claude.json"
  sb_trust "$1/hc-hive/coord" "$1/home/.claude.json"
}

sb_up() {
  local bin=$1 hchive=$2
  SB=$(mktemp -d)
  # Socket paths are capped at 107 bytes: the runtime dir must be short.
  SB_RT=$(mktemp -d /tmp/hch.XXXXXX)
  SB_API_LOG=$SB/api.log
  sb_root "$SB" "$bin" "$hchive"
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

sb_machine() {
  local root=$SB/$1 rt=$SB_RT/$1
  local -a envv
  mkdir "$root" "$rt" || return 1
  sb_root "$root" "$(dirname "$(readlink "$SB/bin/hc")")" "$(readlink "$SB/bin/hc-hive")"
  ln -s hc "$root/bin/herdr-core" # the name the core looks for at the other end
  mapfile -t envv < <(sb_env "$root" "$rt")
  printf '#!/bin/bash\nexec env -i %s sh -c "$1"\n' "${envv[*]@Q}" >"$root/via"
  chmod +x "$root/via"
  # Started here, not by the link, which would leave the core without the stand-in API's variables.
  sb_on "$1" hc server start >/dev/null && sb hc machine add --name "$1" --via "$root/via" >/dev/null ||
    { echo "sb_machine: $1 does not connect" >&2; return 1; }
}

sb_down() {
  [ -n "${SB:-}" ] && [ -f "$SB/keeper.pid" ] || return 0
  sb hc server stop >/dev/null 2>&1 || true
  # After the sandbox's own core, whose link would start a machine's again.
  local via m
  for via in "$SB"/*/via; do
    [ -e "$via" ] || continue
    m=${via%/via}
    sb_on "${m##*/}" hc server stop >/dev/null 2>&1 || true
  done
  kill "$(cat "$SB/inner.pid" 2>/dev/null)" "$(cat "$SB/keeper.pid")" 2>/dev/null || true
  # The core, its holders, Claude Code, hooks and the stand-in API are started with setsid and
  # outlive the keeper: whatever still names the sandbox's paths goes.
  pkill -f -- "$SB_RT/" 2>/dev/null || true
  pkill -f -- "$SB/" 2>/dev/null || true
}
