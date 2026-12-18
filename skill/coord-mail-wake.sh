#!/usr/bin/env bash
# coord-mail-wake.sh — the coordinator's ear: an asyncRewake hook that waits for swarm mail.
#
# Claude Code runs an asyncRewake hook in the background and, when it exits with code 2, wakes the
# session with the hook's stderr — an idle session too, and without touching the prompt. This hook
# waits in 'hive watch --once' and exits 2 with the HIVE-MAIL line. Nothing has to be armed by the
# model and nothing expires: every event it is installed for arms it when it is not armed yet, and
# does nothing when it is.
#  - Stop, StopFailure: the end of a woken turn, a failed one included.
#  - PostToolUse, PostToolUseFailure: right after 'hive inbox', so a long turn keeps hearing drones.
#  - UserPromptSubmit: closes the one gap left, a woken turn interrupted before its first tool call.
#  - SessionStart: a new, resumed or cleared session replaces the listener of the previous one.
#
# Scoping: only a registered coordinator session gets a listener. Drones, subagents, a Claude Code
# started from inside the coordinator, and unrelated sessions get none; a session in a pane no front
# is registered in leaves before any interpreter is started.
set -uo pipefail

[ -n "${HIVE_DRONE:-}" ] && exit 0
HIVE_DIR="${HIVE_DIR:-$HOME/.herdr-hive}"
SKILL_DIR="$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")"

# PostToolUse fires after every tool call of every session on the machine. Outside herdr only a
# recorded session id can make a session the coordinator.
shopt -s nullglob
registered=0
for f in "$HIVE_DIR/coord.pane" "$HIVE_DIR"/fronts/*/coord.pane; do
  [ -r "$f" ] || continue
  read -r pane < "$f" || true
  [ "${HERDR_PANE_ID:--}" = "${pane:-}" ] || [ -s "${f%.pane}.session" ] || continue
  registered=1; break
done
[ "$registered" = 1 ] || exit 0

# shellcheck source=coord-scope.sh
. "$SKILL_DIR/coord-scope.sh" 2>/dev/null || exit 0

# On stdin, never as an argument: the payload of a Stop or PostToolUse hook can exceed 128 KB.
{ read -r sid; read -r event; read -r agent; } < <(python3 -c "
import json,sys
try: d=json.loads(sys.stdin.read() or '{}')
except Exception: d={}
if not isinstance(d,dict): d={}
for k in ('session_id','hook_event_name','agent_id'): print(d.get(k) or '-')
" 2>/dev/null) || exit 0
[ "${agent:--}" = - ] || exit 0                      # a subagent's tool call

# The Claude Code process: the first ancestor that is not the shell the hook command runs in. The
# listener ends with it. HIVE_WAKE_FOR names it instead (tests).
parent() { ps -o ppid= -p "$1" 2>/dev/null | tr -d ' '; }
name_of() { local c; c=$(ps -o comm= -p "$1" 2>/dev/null) || return 1; c=${c##*/}; printf '%s\n' "${c#-}"; }
owner="${HIVE_WAKE_FOR:-}"
if [ -z "$owner" ]; then
  owner=$PPID
  while :; do
    comm=$(name_of "$owner") || exit 0
    case "$comm" in sh|bash|dash|zsh|ksh|fish) owner=$(parent "$owner") ;; *) break ;; esac
    [ "${owner:-0}" -gt 1 ] 2>/dev/null || exit 0
  done
  # A Claude Code started from inside the coordinator ('claude -p' in a Bash call) inherits its pane,
  # and must not take its listener over. Recognised by the process a listener was armed for, not by
  # name: a wrapper script called 'claude' is an ancestor too.
  known=" $(cat "$HIVE_DIR/.watch-coord.for" "$HIVE_DIR"/fronts/*/.watch-coord.for 2>/dev/null | tr '\n' ' ') "
  p=$(parent "$owner")
  while [ "${p:-0}" -gt 1 ] 2>/dev/null; do
    case "$known" in *" $p "*) exit 0 ;; esac
    p=$(parent "$p")
  done
fi

# The process that already had this front's listener, in the pane still registered for the front, is
# the coordinator whatever session id herdr holds for the pane by now (a nested session can have
# replaced it) — and herdr need not be asked on every tool call.
front=""
for f in "$HIVE_DIR/coord.pane" "$HIVE_DIR"/fronts/*/coord.pane; do
  d=${f%/coord.pane}
  [ -n "${HERDR_PANE_ID:-}" ] && [ ! -s "$d/coord.remote" ] \
    && [ "$(cat "$f" 2>/dev/null)" = "$HERDR_PANE_ID" ] \
    && [ "$(cat "$d/.watch-coord.for" 2>/dev/null)" = "$owner" ] || continue
  front=default; [ "$d" = "$HIVE_DIR" ] || front=${d##*/}
  break
done

# At startup herdr learns the session id from a SessionStart hook of its own, running beside this
# one: give it a few seconds before concluding the session is nobody's coordinator.
if [ -z "$front" ]; then
  tries=1; [ "$event" = SessionStart ] && tries=8
  until hive_is_coordinator_session "$sid"; do
    tries=$((tries - 1)); [ "$tries" -gt 0 ] || exit 0
    sleep 1
  done
  front="$HIVE_SESSION_FRONT"
fi

args=(--once --for "$owner" --hook "$$")
[ "$event" = SessionStart ] && args+=(--replace)
line=$(HIVE_FRONT="$front" "$SKILL_DIR/hive" watch "${args[@]}" 2>/dev/null)
[ -n "$line" ] || exit 0
# The moment the coordinator is about to write is the moment its style drifts: the owner's one-line
# reminder ($HIVE_COORD_DIR/[<front>/]mail-reminder.txt) rides along with the wake-up when there is one.
suffix=$(hive_coord_site_line "$front" mail-reminder.txt) && line="$line — $suffix"
printf '%s\n' "$line" >&2
exit 2
