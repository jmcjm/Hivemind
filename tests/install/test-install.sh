#!/usr/bin/env bash
# tests/install/test-install.sh — what hive installs next to itself that is not hive:
# drone-settings.json (Claude Code's own notifications off in every drone), as the test stage of
# HIVE_SKILL_DIR holds it, which is the file 'hive install' writes into the skill directory.
# Usage: tests/install/test-install.sh [test-function...]   (default: every t_* function)
set -uo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../.." && pwd)"
. "$ROOT/tests/lib/env.sh"
SKILL="$(hive_skill_dir "$ROOT")" || exit 2
FAILED=0

setup()    { T=$(mktemp -d); TEST_OK=1; }
teardown() { rm -rf "$T"; }
fail()     { echo "    FAIL: $*"; TEST_OK=0; }
run() {
  setup
  "$1"
  if [ "$TEST_OK" = 1 ]; then echo "ok   $1"; else echo "FAIL $1"; FAILED=1; fi
  teardown
}

# --- drone-settings.json -----------------------------------------------------------

t_drone_settings_silence_claude_code() {
  python3 - "$SKILL/drone-settings.json" <<'SETTINGSPY' \
    || fail "drone-settings.json leaves Claude Code's own notifications on"
import json, sys
d = json.load(open(sys.argv[1]))
assert d.get("preferredNotifChannel") == "notifications_disabled"
assert d.get("inputNeededNotifEnabled") is False
assert d.get("agentPushNotifEnabled") is False
SETTINGSPY
}

# --- main --------------------------------------------------------------------

if [ $# -gt 0 ]; then tests=("$@"); else
  mapfile -t tests < <(declare -F | awk '{print $3}' | grep '^t_')
fi
for t in "${tests[@]}"; do run "$t"; done
exit "$FAILED"
