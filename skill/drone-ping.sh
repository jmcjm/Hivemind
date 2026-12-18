#!/usr/bin/env bash
# drone-ping.sh — hook for swarm drones. Reports end of work or a needed decision to the coordinator.
# Called from drone-settings.json (Stop / Notification). Argument: done|decision
#
# Safeguards:
#  - runs ONLY when $HIVE_DRONE is set (spawn injects it) -> the coordinator session never fires it
#  - all the heavy lifting (mailbox, locks, empty prompt) lives in `hive send` — this only reports
#  - it reports to the coordinator, never to the human: a desktop ping here would fire on every turn
#    of every drone while the coordinator listens. Mail nobody hears reaches the human through
#    `hive send` (see coord_unheard in hive), and only then.
set -uo pipefail

[ -n "${HIVE_DRONE:-}" ] || exit 0          # not a drone -> silence

KIND_ARG="${1:-done}"
HIVE_DIR="${HIVE_DIR:-$HOME/.herdr-hive}"
HIVE_BIN="$HOME/.claude/skills/hivemind/hive"
[ -x "$HIVE_BIN" ] || exit 0
# The drone's own front (spawn sets HIVE_FRONT; a drone from before fronts has none: the default).
# shellcheck source=coord-scope.sh
. "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/coord-scope.sh" 2>/dev/null || exit 0
FRONT_DIR=$(hive_front_dir "${HIVE_FRONT:-}")

# A conversational drone (a human sits in its panel) ends a turn after EVERY utterance,
# so automatic wake-ups are pure noise for the coordinator. The marker silences them;
# an explicit 'hive send coord' from inside the drone still works.
[ -f "$FRONT_DIR/drones/$HIVE_DRONE/.mute" ] && exit 0

payload=$(cat 2>/dev/null || true)          # hook JSON on stdin (Notification carries .message)
here="$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")"
drone_dir="$FRONT_DIR/drones/$HIVE_DRONE"

# The context guard (drone-context-guard.sh): over the drone's limit for the first time, the end of
# the turn is held so the drone writes its handoff. No letter for that stop — the turn goes on, and
# the letter comes when the handoff is written (below).
if [ "$KIND_ARG" = "done" ] && [ -f "$here/drone-context-guard.sh" ]; then
  verdict=$(printf '%s' "$payload" | bash "$here/drone-context-guard.sh" "$drone_dir" 2>/dev/null)
  [ -n "$verdict" ] && { printf '%s\n' "$verdict"; exit 0; }
fi

# Status from the drone's report, if it managed to write one
report="$drone_dir/report.md"
status="no report"
[ -f "$report" ] && status=$(grep -m1 -oE 'DONE|BLOCKED|FAILED' "$report" 2>/dev/null || echo "written")

note=$(python3 -c "
import json,sys
try: print((json.loads(sys.argv[1] or '{}') or {}).get('message','') or '')
except Exception: print('')
" "$payload" 2>/dev/null)

if [ "$KIND_ARG" = decision ]; then
  # Claude Code fires Notification for real dialogs (permission requests) AND for plain
  # idleness ("Claude is waiting for your input", after ~60s at an empty prompt). The idle
  # one is pure noise here: the Stop hook already reported the end of the turn, so forwarding
  # it again as "needs a decision" cries wolf at the coordinator after every task. Suppress
  # exactly that known message; anything else (unknown or permission-shaped) still goes
  # through — fail-open, a real dialog must never be silenced.
  case "$note" in
    *"waiting for your input"*) exit 0 ;;
  esac
  subject="needs a decision"
else
  subject="finished a turn (report: $status)"
  # The turn after a context warning: the letter says why the drone stopped. It names the limit until
  # a report exists — a drone that ignored the warning is loud, never a quiet 'no report' letter.
  # A drone that had reported before the limit was reached was not held: its status leads.
  ctx=$(python3 - "$drone_dir/.ctx-guard" "$([ -f "$report" ] && echo 1)" <<'PY' 2>/dev/null
import json, os, sys
p, has_report = sys.argv[1], sys.argv[2] == '1'
try:
    st = json.load(open(p))
except Exception:
    sys.exit(0)
if not isinstance(st, dict) or not st.get('pending') or not isinstance(st.get('warned_at'), int):
    sys.exit(0)
held = 'held' if st.get('held', True) else 'noted'
print(f"{held}\tcontext limit {st['warned_at'] // 1000}k (context ~{int(st.get('tokens') or 0) // 1000}k)")
if has_report:
    st['pending'] = False
    tmp = p + '.tmp'
    with open(tmp, 'w') as f: json.dump(st, f)
    os.replace(tmp, p)
PY
)
  if [ -n "$ctx" ]; then
    how=${ctx%%$'\t'*}; ctx=${ctx#*$'\t'}
    if [ "$how" = noted ]; then subject="$subject, $ctx"
    elif [ -f "$report" ]; then subject="$ctx: handoff (report: $status)"
    else subject="$ctx: no handoff report yet"; fi
  fi
fi

body="${note:-}"
[ -f "$report" ] && body="${body}${body:+
}report: $report"

send_turn() {  # send_turn <subject>
  KIND="$KIND_ARG" HIVE_DRONE="$HIVE_DRONE" HIVE_DIR="$HIVE_DIR" \
    "$HIVE_BIN" send coord "$1" --body "$body" >/dev/null 2>&1
}

# With ClickUp tracking on (clickup/config), clickup-sync applies the report to its task first, so the
# subject says how that went: 'ClickUp <id> → <status> ✓' or '✗ <why>'. In the background: the hook
# never waits for the API.
sync="$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/clickup-sync.sh"
if [ "$KIND_ARG" = done ] && [ -f "$report" ] && [ -f "$HIVE_DIR/clickup/config" ] && [ -x "$sync" ] \
   && [ -n "$(jq -r '.clickup_task // empty' "$FRONT_DIR/drones/$HIVE_DRONE/meta.json" 2>/dev/null)" ]; then
  (
    HIVE_DIR="$HIVE_DIR" timeout 120 "$sync" >/dev/null 2>&1
    mtime=$(stat -c %Y "$report" 2>/dev/null)
    outcome=$(awk -F'\t' -v m="$mtime" '$1 == m { print $2 }' "$(dirname "$report")/.clickup-sync" 2>/dev/null)
    send_turn "${subject%)}, ClickUp ${outcome:-sync pending})"
  ) </dev/null >/dev/null 2>&1 &
  exit 0
fi
send_turn "$subject"

exit 0
