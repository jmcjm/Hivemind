#!/usr/bin/env bash
# coord-prompt-reminder.sh — UserPromptSubmit hook for the COORDINATOR session.
#
# A long coordinator session drifts from the owner's style: the rules sit in a CLAUDE.md read once at
# the top, under everything the drones have reported since. This hook puts the owner's one-line
# reminder ($HIVE_COORD_DIR/[<front>/]prompt-reminder.txt, see hive_coord_site_line) next to each
# message the owner types, as additionalContext — right where the answer gets written.
#
# Wired in coord-settings.json, which only 'hive coord-start' sessions load, and still self-scoped
# like the other coordinator hooks: a drone, a subagent or a session that is not a registered
# coordinator gets nothing. The coordinator is recognised as coord-mail-wake.sh recognises it, by the
# process its mail listener was armed for, so a nested 'claude -p' cannot silence it. No file,
# nothing injected.
set -uo pipefail

[ -n "${HIVE_DRONE:-}" ] && exit 0
SKILL_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
# shellcheck source=coord-scope.sh
. "$SKILL_DIR/coord-scope.sh" 2>/dev/null || exit 0

payload=$(cat 2>/dev/null || true)
fields=$(hive_hook_field "$payload" session_id agent_id)
sid=$(sed -n 1p <<<"$fields")
agent=$(sed -n 2p <<<"$fields")
[ -n "${agent:-}" ] && exit 0                      # a subagent is not the coordinator
# The Claude Code process holding the front's mail listener is the coordinator whatever session id
# herdr holds for the pane; the registered session id is asked only when that does not decide it.
owner=$(hive_hook_owner) || owner=""
hive_is_listening_coordinator "$owner" || hive_is_coordinator_session "${sid:-}" || exit 0
line=$(hive_coord_site_line "$HIVE_SESSION_FRONT" prompt-reminder.txt) || exit 0
python3 -c '
import json, sys
print(json.dumps({"hookSpecificOutput": {"hookEventName": "UserPromptSubmit", "additionalContext": sys.argv[1]}}))
' "$line"
