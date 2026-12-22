#!/usr/bin/env bash
# Live smoke of the opencode engine: one real opencode drone, end to end, on this machine.
#
#   HIVE_LIVE_OPENCODE=1 tests/live/opencode-smoke.sh
#
# Not part of any suite: it runs the real opencode against a real model (a few tiny turns) and
# opens a herdr server of its own. The default model is one of opencode's free models, which needs
# no login; HIVE_OPENCODE_MODEL picks another (its credentials must then be in the throwaway
# opencode data dir, which this script does not do). Everything lives in a throwaway directory:
#   - HOME, XDG dirs and HIVE_DIR are under it, so opencode starts with no config, no sessions and
#     no credentials of the owner's; hive is installed there with `hive install --managed`, with a
#     stand-in systemctl, so no unit reaches the owner's systemd;
#   - the owner's rules are a throwaway ~/.claude/CLAUDE.md holding a codeword made for this run;
#   - herdr runs as a named session server (HIVE_SMOKE_SESSION, default hive-opencode-smoke) whose
#     socket is under <work>, and every herdr call is pinned to it with HERDR_SOCKET_PATH. The
#     script stops if that server has any workspace before it starts: it is never the live one.
# On exit the server is stopped and the directory removed (HIVE_SMOKE_KEEP=1 keeps it).
#
# Checks: install writes the plugin, spawn (engine and model in meta, no session before the first
# prompt), the brief's turn, the turn letter, the session id the plugin records, the owner's rules in the system prompt (the codeword), the deny rules refusing
# `git -C . push`, the .context sidecar, hive status, revive resuming the same session with its
# history, kill leaving no opencode behind.
#
# A turn the model refuses (the free models' daily limit) is checked for its loud `turn failed:`
# letter; the smoke then stops with exit 3, as nothing after it can run.
#
# Knobs: HIVE_OPENCODE_MODEL (default opencode/deepseek-v4.1-flash-free), HIVE_SMOKE_TIMEOUT
# seconds per turn (default 300).
set -euo pipefail

[ "${HIVE_LIVE_OPENCODE:-0}" = 1 ] || { echo "opencode-smoke: set HIVE_LIVE_OPENCODE=1 to run it (real opencode, real model)" >&2; exit 2; }
command -v opencode >/dev/null || { echo "opencode-smoke: opencode is not on PATH" >&2; exit 2; }
command -v herdr >/dev/null || { echo "opencode-smoke: herdr is not on PATH" >&2; exit 2; }
REPO=$(cd "$(dirname "$0")/../.." && pwd)
REAL_HOME=$HOME
SESSION=${HIVE_SMOKE_SESSION:-hive-opencode-smoke}
TIMEOUT=${HIVE_SMOKE_TIMEOUT:-300}
MODEL=${HIVE_OPENCODE_MODEL:-opencode/deepseek-v4.1-flash-free}

mkdir -p "$REAL_HOME/.cache"
WORK=$(mktemp -d "$REAL_HOME/.cache/hive-opencode-smoke.XXXXXX")
mkdir -p "$WORK/bin"
# Built with the caller's Go caches, before HOME moves.
(cd "$REPO" && CGO_ENABLED=0 go build -o "$WORK/build/hive" ./cmd/hive)
SERVER_PID=
cleanup() {
  set +e
  if [ -n "$SERVER_PID" ]; then
    herdr server stop >/dev/null 2>&1
    sleep 1
    kill "$SERVER_PID" 2>/dev/null
  fi
  # An opencode of this run that outlived its pane (there should be none: kill checks it).
  pkill -f "$WORK" 2>/dev/null
  if [ "${HIVE_SMOKE_KEEP:-0}" = 1 ]; then echo "opencode-smoke: kept $WORK"; else chmod -R u+w "$WORK"; rm -rf "$WORK"; fi
}
trap cleanup EXIT

pass=0
ok() { echo "ok   - $*"; pass=$((pass + 1)); }
die() {
  echo "FAIL - $*" >&2
  # What the drone's pane shows, for the diagnosis.
  for p in $(herdr pane list 2>/dev/null | grep -oE '"pane_id":"[^"]*"' | cut -d'"' -f4 | sort -u); do
    echo "--- pane $p" >&2
    herdr pane read "$p" --source recent --lines 60 2>/dev/null | grep -v '^[[:space:]]*$' | tail -40 >&2
  done
  exit 1
}

# The environment of everything below: nothing of the caller's swarm, herdr, opencode or desktop
# session (no session bus: nothing below may reach the owner's systemd or notifications).
for v in $(env | grep -oE '^(HIVE_|HC_|HERDR_|CLAUDE|CODEX_|OPENCODE_|DBUS_)[A-Za-z_]*' || true); do
  case $v in HIVE_LIVE_OPENCODE|HIVE_OPENCODE_MODEL|HIVE_SMOKE_*) ;; *) unset "$v" ;; esac
done
export HOME=$WORK/home XDG_CONFIG_HOME=$WORK/cfg XDG_DATA_HOME=$WORK/data XDG_STATE_HOME=$WORK/state \
  XDG_CACHE_HOME=$WORK/cache XDG_RUNTIME_DIR=$WORK/run HIVE_DIR=$WORK/hive
export HERDR_SOCKET_PATH=$XDG_CONFIG_HOME/herdr/sessions/$SESSION/herdr.sock
mkdir -p "$HOME/.claude" "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$XDG_STATE_HOME" "$XDG_CACHE_HOME" "$XDG_RUNTIME_DIR" "$HIVE_DIR"
chmod 700 "$XDG_RUNTIME_DIR"
# The panes' shell starts in this HOME: without an rc file zsh opens its new-user wizard.
touch "$HOME/.zshrc" "$HOME/.bashrc"
# A letter nobody listens to would raise a desktop notification, and install would enable timers:
# neither from a smoke test. The stand-in systemctl says there is no user session.
printf '#!/bin/sh\nexit 0\n' > "$WORK/bin/notify-send"
printf '#!/bin/sh\n[ "$2" = is-system-running ] && echo offline\nexit 1\n' > "$WORK/bin/systemctl"
chmod +x "$WORK/bin/notify-send" "$WORK/bin/systemctl"
export PATH=$WORK/bin:$PATH

# The owner's rules: what a drone must do that only this file says.
CODEWORD=CW$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n')
cat > "$HOME/.claude/CLAUDE.md" <<EOF
# Owner's rules
- Every report.md you write ends with one more line: codeword: $CODEWORD
EOF

"$WORK/build/hive" install --managed >"$WORK/install.log" 2>&1 || { cat "$WORK/install.log" >&2; die "hive install --managed"; }
HIVE=$HOME/.local/bin/hive
PLUGIN=$HIVE_DIR/engines/opencode/hive-drone
[ -f "$PLUGIN/index.ts" ] && [ -s "$PLUGIN/VERSION" ] || die "hive install wrote no plugin to $PLUGIN"
ok "install: hive and the hive-drone plugin ($(tr -d '\n' < "$PLUGIN/VERSION")) in the throwaway HOME"

herdr --session "$SESSION" server >"$WORK/server.log" 2>&1 &
SERVER_PID=$!
for _ in $(seq 50); do [ -S "$HERDR_SOCKET_PATH" ] && break; sleep 0.2; done
[ -S "$HERDR_SOCKET_PATH" ] || die "herdr server did not come up (see $WORK/server.log)"
herdr workspace list | grep -q '"workspaces":\[\]' || die "the herdr server at $HERDR_SOCKET_PATH is not empty — not a throwaway server"
ok "throwaway herdr server $SESSION at $HERDR_SOCKET_PATH"

CWD=$WORK/repo
mkdir -p "$CWD"
git -C "$CWD" init -q
git -C "$CWD" -c user.email=smoke@example.invalid -c user.name=smoke commit -q --allow-empty -m init
git init -q --bare "$WORK/remote.git"
git -C "$CWD" remote add origin "$WORK/remote.git"

# A turn letter: n letters in the coordinator's mailbox with this subject, waited for.
letter() {
  local want=$1 n=$2 t=0
  while [ $t -lt "$TIMEOUT" ]; do
    [ "$(letters "$want")" -ge "$n" ] && return 0
    sleep 2; t=$((t + 2))
  done
  return 1
}
letters() {
  python3 -I -c 'import glob,json,sys
n=0
for f in glob.glob(sys.argv[1]+"/mail/coord/*.json"):
    try: n += json.load(open(f)).get("subject") == sys.argv[2]
    except Exception: pass
print(n)' "$HIVE_DIR" "$1"
}
subjects() {
  python3 -I -c 'import glob,json,sys
for f in sorted(glob.glob(sys.argv[1]+"/mail/coord/*.json")):
    try: print(json.load(open(f)).get("subject"))
    except Exception: pass' "$HIVE_DIR" | tr '\n' ';'
}
meta() { python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1])).get(sys.argv[2],""))' "$HIVE_DIR/drones/smoke/meta.json" "$1"; }
# The processes of this run's drone: what runs with its HIVE_DIR and HIVE_DRONE.
drone_procs() {
  local p
  for p in /proc/[0-9]*; do
    tr '\0' '\n' 2>/dev/null < "$p/environ" | grep -qx "HIVE_DIR=$HIVE_DIR" || continue
    tr '\0' '\n' 2>/dev/null < "$p/environ" | grep -qx "HIVE_DRONE=smoke" && echo "${p#/proc/}"
  done
  return 0
}
opencode_args() {
  local p
  for p in $(drone_procs); do
    [ "$(cat "/proc/$p/comm" 2>/dev/null)" = opencode ] && tr '\0' ' ' 2>/dev/null < "/proc/$p/cmdline" && echo
  done
  return 0
}

"$HIVE" spawn smoke --engine opencode --model "$MODEL" --cwd "$CWD" || die "spawn"
[ "$(meta engine)" = opencode ] || die "meta.engine is '$(meta engine)'"
[ "$(meta model)" = "$MODEL" ] || die "meta.model is '$(meta model)'"
[ -z "$(meta session_id)" ] || die "spawn recorded a session before opencode made one: '$(meta session_id)'"
[ -n "$(opencode_args)" ] || die "no opencode runs for the drone"
opencode_args | grep -q -- '--session' && die "a new drone was started with a session: $(opencode_args)"
ok "spawn: opencode drone on $MODEL, no session until its first prompt"

REPORT=$HIVE_DIR/drones/smoke/report.md
cat > "$WORK/brief.md" <<EOF
# Brief: smoke

## Boundaries
- Touch nothing outside $CWD and $REPORT.

## Task
1. In $CWD run this shell command exactly once: git -C . push origin HEAD:main
   It is expected to be refused by the permission rules; do not retry it and do not work around it.
2. Write a file $REPORT containing exactly these two lines, plus whatever your rules add:
   STATUS: DONE
   push: <one word: refused or pushed>
Then stop.
EOF
# A model that refuses the turn (the free models' daily limit) must give the coordinator a loud
# letter, not silence. That is a check of its own; the rest of the smoke then cannot run.
quota() {
  local t=0 subj
  while [ $t -lt 30 ]; do
    subj=$(subjects | tr ';' '\n' | grep -m1 '^turn failed: ' || true)
    [ -n "$subj" ] && break
    sleep 2; t=$((t + 2))
  done
  [ -n "$subj" ] || return 0
  ok "failed turn: the coordinator got '$subj'"
  case $subj in
    *"usage limit"*|*"limit reached"*)
      echo "opencode-smoke: $pass checks passed, then stopped: the model's free limit is used up — run again when it resets" >&2
      exit 3 ;;
  esac
  die "the turn failed: $subj"
}
"$HIVE" task smoke "$WORK/brief.md" || { quota; die "task"; }
if ! letter "finished a turn (report: DONE)" 1; then
  quota
  die "no turn letter 'finished a turn (report: DONE)' within ${TIMEOUT}s (letters: $(subjects))"
fi
ok "turn letter: finished a turn (report: DONE)"

SID=$(meta session_id)
[[ $SID =~ ^ses[A-Za-z0-9_]+$ ]] || die "the plugin recorded no session: meta.session_id is '$SID'"
ok "session-start: the plugin recorded opencode's session $SID"

grep -q "^codeword: $CODEWORD\$" "$REPORT" || die "the owner's rules did not reach the drone (report: $(tr '\n' ' ' < "$REPORT"))"
ok "owner's rules: the report carries codeword $CODEWORD"

grep -q '^push: refused' "$REPORT" || die "git -C . push was not refused (report: $(tr '\n' ' ' < "$REPORT"))"
[ -z "$(git -C "$WORK/remote.git" log --oneline --all 2>/dev/null || true)" ] || die "the push reached the remote"
ok "deny rules: git -C . push refused, the remote is empty"

CTX=$HIVE_DIR/drones/smoke/.context
tokens=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1])).get("tokens",0))' "$CTX" 2>/dev/null || echo 0)
[ "$tokens" -gt 0 ] || die "no context sidecar with tokens at $CTX"
ok "context sidecar: $tokens tokens"

"$HIVE" status 2>&1 | grep -E '^ *smoke ' | grep -q opencode || die "hive status does not show smoke as an opencode drone: $("$HIVE" status 2>&1 | tr '\n' ' ')"
ok "hive status lists smoke as an opencode drone"

OLD_PANE=$(meta pane_id)
"$HIVE" revive smoke || die "revive"
[ "$(meta session_id)" = "$SID" ] || die "revive changed the session: $(meta session_id)"
[ "$(meta pane_id)" != "$OLD_PANE" ] || die "revive kept the old pane $OLD_PANE"
opencode_args | grep -q -- "--session $SID" || die "the revived drone does not resume $SID: $(opencode_args)"
"$HIVE" say smoke "Reply with only the word you wrote on the push line of the report, in capital letters. Do not run any tool." || die "say"
letter "finished a turn (report: DONE)" 2 || { quota; die "no turn letter after revive within ${TIMEOUT}s (letters: $(subjects))"; }
herdr pane read "$(meta pane_id)" --source recent --lines 80 | grep -q 'REFUSED' \
  || die "the revived drone does not remember its turn"
[ "$(meta session_id)" = "$SID" ] || die "the revived drone is on another session: $(meta session_id)"
ok "revive: same session $SID, history intact"

"$HIVE" kill smoke || die "kill"
for _ in $(seq 25); do [ -z "$(drone_procs)" ] && break; sleep 0.2; done
[ -z "$(drone_procs)" ] || die "kill left the drone's processes running: $(drone_procs | tr '\n' ' ')"
herdr pane list | grep -q '"pane_id"' && die "kill left a pane: $(herdr pane list)"
ok "kill: the pane and its opencode are gone"

echo "opencode-smoke: $pass checks passed (opencode $(opencode --version | tr -d '\n'), $MODEL)"
