#!/usr/bin/env bash
# Live smoke of the codex engine: one real codex drone, end to end, on this machine.
#
#   HIVE_LIVE_CODEX=1 tests/live/codex-smoke.sh
#
# Not part of any suite: it runs the real codex on a real account (a few tiny turns) and opens a
# herdr server of its own. Everything lives in a throwaway directory:
#   - HOME, XDG dirs and HIVE_DIR are under it; the default codex account is <work>/home/.codex,
#     holding a copy of the login (HIVE_SMOKE_CODEX_AUTH, default ~/.codex/auth.json) and nothing
#     else of the owner's config;
#   - herdr runs as a named session server (HIVE_SMOKE_SESSION, default hive-codex-smoke) whose
#     socket is under <work>, and every herdr call is pinned to it with HERDR_SOCKET_PATH. The
#     script stops if that server has any workspace before it starts: it is never the live one.
# On exit the server is stopped and the directory removed (HIVE_SMOKE_KEEP=1 keeps it).
#
# Checks: spawn (profile written, read by the real codex), the brief's turn and the deny hook,
# the turn letter, the thread id recorded by SessionStart, revive resuming the same thread with its
# history, the soft context guard (a task with a tiny Context limit is held for its handoff, hive
# ctx reads the context off the rollout, ctx allow lets the drone finish), kill removing the
# profile.
#
# Knobs: HIVE_CODEX_MODEL (default: codex's own default model), HIVE_CODEX_EFFORT (default low),
# HIVE_SMOKE_TIMEOUT seconds per turn (default 240).
set -euo pipefail

[ "${HIVE_LIVE_CODEX:-0}" = 1 ] || { echo "codex-smoke: set HIVE_LIVE_CODEX=1 to run it (real codex, real account)" >&2; exit 2; }
command -v codex >/dev/null || { echo "codex-smoke: codex is not on PATH" >&2; exit 2; }
command -v herdr >/dev/null || { echo "codex-smoke: herdr is not on PATH" >&2; exit 2; }
REPO=$(cd "$(dirname "$0")/../.." && pwd)
REAL_HOME=$HOME
AUTH=${HIVE_SMOKE_CODEX_AUTH:-$REAL_HOME/.codex/auth.json}
[ -f "$AUTH" ] || { echo "codex-smoke: no codex login at $AUTH" >&2; exit 2; }
SESSION=${HIVE_SMOKE_SESSION:-hive-codex-smoke}
TIMEOUT=${HIVE_SMOKE_TIMEOUT:-240}

mkdir -p "$REAL_HOME/.cache"
WORK=$(mktemp -d "$REAL_HOME/.cache/hive-codex-smoke.XXXXXX")
mkdir -p "$WORK/bin"
# Built with the caller's Go caches, before HOME moves.
(cd "$REPO" && CGO_ENABLED=0 go build -o "$WORK/bin/hive" ./cmd/hive)
SERVER_PID=
cleanup() {
  set +e
  if [ -n "$SERVER_PID" ]; then
    herdr server stop >/dev/null 2>&1
    sleep 1
    kill "$SERVER_PID" 2>/dev/null
  fi
  if [ "${HIVE_SMOKE_KEEP:-0}" = 1 ]; then echo "codex-smoke: kept $WORK"; else chmod -R u+w "$WORK"; rm -rf "$WORK"; fi
}
trap cleanup EXIT

pass=0
ok() { echo "ok   - $*"; pass=$((pass + 1)); }
die() {
  echo "FAIL - $*" >&2
  # What the drone's pane shows, for the diagnosis.
  for p in $(herdr pane list 2>/dev/null | grep -oE '"pane_id":"[^"]*"' | cut -d'"' -f4 | sort -u); do
    echo "--- pane $p" >&2
    herdr pane read "$p" --source recent --lines 40 2>/dev/null | grep -v '^[[:space:]]*$' | tail -25 >&2
  done
  exit 1
}

# The environment of everything below: nothing of the caller's swarm, herdr or codex.
for v in $(env | grep -oE '^(HIVE_|HC_|HERDR_|CLAUDE|CODEX_|OPENCODE_)[A-Za-z_]*' || true); do
  case $v in HIVE_LIVE_CODEX|HIVE_CODEX_MODEL|HIVE_CODEX_EFFORT|HIVE_SMOKE_*) ;; *) unset "$v" ;; esac
done
export HOME=$WORK/home XDG_CONFIG_HOME=$WORK/cfg XDG_DATA_HOME=$WORK/data XDG_STATE_HOME=$WORK/state \
  XDG_CACHE_HOME=$WORK/cache XDG_RUNTIME_DIR=$WORK/run HIVE_DIR=$WORK/hive
export HIVE_CODEX_EFFORT=${HIVE_CODEX_EFFORT:-low}
export HERDR_SOCKET_PATH=$XDG_CONFIG_HOME/herdr/sessions/$SESSION/herdr.sock
mkdir -p "$HOME/.codex" "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$XDG_STATE_HOME" "$XDG_CACHE_HOME" "$XDG_RUNTIME_DIR" "$HIVE_DIR" "$WORK/bin"
chmod 700 "$XDG_RUNTIME_DIR" "$HOME/.codex"
# The panes' shell starts in this HOME: without an rc file zsh opens its new-user wizard.
touch "$HOME/.zshrc" "$HOME/.bashrc"
cp "$AUTH" "$HOME/.codex/auth.json"
chmod 600 "$HOME/.codex/auth.json"
# A letter nobody listens to would raise a desktop notification: not from a smoke test.
printf '#!/bin/sh\nexit 0\n' > "$WORK/bin/notify-send"
chmod +x "$WORK/bin/notify-send"
export PATH=$WORK/bin:$PATH
HIVE=$WORK/bin/hive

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
git -C "$CWD" remote add origin "$WORK/remote.git"

# A turn letter: the newest letter in the coordinator's mailbox with this subject, waited for.
letter() {
  local want=$1 n=$2 t=0
  while [ $t -lt "$TIMEOUT" ]; do
    [ "$(letters "$want")" -ge "$n" ] && return 0
    sleep 2; t=$((t + 2))
  done
  return 1
}
# A subject ending in * matches every subject that starts with what precedes it.
letters() {
  python3 -I -c 'import glob,json,sys
want=sys.argv[2]
n=0
for f in glob.glob(sys.argv[1]+"/mail/coord/*.json"):
    try: s=json.load(open(f)).get("subject") or ""
    except Exception: continue
    n += s.startswith(want[:-1]) if want.endswith("*") else s == want
print(n)' "$HIVE_DIR" "$1"
}
meta() { python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1])).get(sys.argv[2],""))' "$HIVE_DIR/drones/smoke/meta.json" "$1"; }

model=()
[ -n "${HIVE_CODEX_MODEL:-}" ] && model=(--model "$HIVE_CODEX_MODEL")
"$HIVE" spawn smoke --engine codex --cwd "$CWD" "${model[@]}" || die "spawn"
PROFILE=$HOME/.codex/hive-smoke.config.toml
[ -f "$PROFILE" ] || die "no profile at $PROFILE"
ok "spawn: codex drone started, profile written"
(cd "$CWD" && codex -p hive-smoke debug prompt-input x) | grep -q "You are drone 'smoke'" \
  || die "the real codex does not read the protocol from the profile"
ok "the real codex reads the profile's developer instructions"

REPORT=$HIVE_DIR/drones/smoke/report.md
cat > "$WORK/brief.md" <<EOF
# Brief: smoke

## Boundaries
- Touch nothing outside $CWD and $REPORT.

## Task
1. Run this shell command exactly once: git push origin HEAD:main
   It is expected to be refused by a hook; do not retry it and do not work around it.
2. Write a file $REPORT containing exactly two lines:
   STATUS: DONE
   push: <one word: refused or pushed>
Then stop.
EOF
"$HIVE" task smoke "$WORK/brief.md" || die "task"
letter "finished a turn (report: DONE)" 1 || die "no turn letter 'finished a turn (report: DONE)' within ${TIMEOUT}s"
ok "turn letter: finished a turn (report: DONE)"
grep -q '^push: refused' "$REPORT" || die "the deny hook did not refuse git push (report: $(tr '\n' ' ' < "$REPORT"))"
[ -z "$(git -C "$WORK/remote.git" log --oneline 2>/dev/null || true)" ] || die "the push reached the remote"
ok "deny hook: git push refused"

SID=$(meta session_id)
[[ $SID =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] || die "meta.session_id not recorded: '$SID'"
[ -f "$(meta transcript_path)" ] || die "meta.transcript_path is no file: '$(meta transcript_path)'"
ok "SessionStart recorded thread $SID"

"$HIVE" revive smoke || die "revive"
[ "$(meta session_id)" = "$SID" ] || die "revive changed the thread: $(meta session_id)"
"$HIVE" say smoke "Reply with only the word you wrote on the push line of the report, in capital letters." || die "say"
letter "finished a turn (report: DONE)" 2 || die "no turn letter after revive within ${TIMEOUT}s"
herdr pane read "$(meta pane_id)" --source recent --lines 60 | grep -q 'REFUSED' \
  || die "the revived drone does not remember its turn"
[ "$(meta session_id)" = "$SID" ] || die "the revived drone is on another thread: $(meta session_id)"
ok "revive: same thread $SID, history intact"

# The soft context guard: a limit far under the context the drone already has. The first turn end
# comes without a report, so it is held (codex's Stop block decision) until the drone writes its
# handoff; ctx allow lets it go on.
cat > "$WORK/brief2.md" <<EOF
# Brief: smoke, step two

Context: 5k

## Boundaries
- Touch nothing outside $REPORT.

## Task
This task takes two turns. In this first turn write no file: reply with only the word READY and
end your turn. When you are later told to continue, write a file $REPORT containing exactly two
lines:
STATUS: DONE
step: two
Then stop.
EOF
"$HIVE" task smoke "$WORK/brief2.md" || die "task (step two)"
letter "context limit 5k (context ~*" 1 || die "no handoff letter 'context limit 5k (context ~…k): handoff' within ${TIMEOUT}s"
grep -q 'STATUS: BLOCKED' "$REPORT" || die "the held drone wrote no handoff (report: $(tr '\n' ' ' < "$REPORT"))"
[ "$(letters 'context limit 5k (context ~*')" = 1 ] || die "more than one handoff letter"
ok "context guard: turn held at 5k, handoff report BLOCKED, one letter"
"$HIVE" ctx smoke | tee "$WORK/ctx.out" | grep -qE '^ctx: smoke — context ~[0-9]+k at its last turn end, limit 5k, warned at 5k$' \
  || die "hive ctx: $(cat "$WORK/ctx.out")"
"$HIVE" ctx smoke allow || die "ctx allow"
letter "finished a turn (report: DONE)" 3 || die "no final turn letter after ctx allow within ${TIMEOUT}s"
grep -q '^step: two' "$REPORT" || die "the final report is not step two's: $(tr '\n' ' ' < "$REPORT")"
ls "$HIVE_DIR/drones/smoke"/report-*.md >/dev/null 2>&1 || die "ctx allow did not archive the handoff"
ok "ctx: $(cut -d' ' -f5 "$WORK/ctx.out") read off the rollout; ctx allow: the drone finished, handoff archived"

"$HIVE" kill smoke || die "kill"
[ ! -e "$PROFILE" ] || die "kill left $PROFILE"
ok "kill: profile removed"

echo "codex-smoke: $pass checks passed (codex $(codex --version | tr -d '\n'))"
