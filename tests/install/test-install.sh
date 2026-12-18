#!/usr/bin/env bash
# tests/install/test-install.sh — what install.sh ships and reads besides hive: lib/herdr-pings.py
# (what herdr itself would announce, read off its config) and skill/drone-settings.json (Claude
# Code's own notifications off in every drone). Neither is hive, so neither belongs to the suites
# that HIVE_SKILL_DIR points at another build: these always test the files of this checkout.
# Usage: tests/install/test-install.sh [test-function...]   (default: every t_* function)
set -uo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../.." && pwd)"
. "$ROOT/tests/lib/env.sh"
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

# --- lib/herdr-pings.py: what herdr itself would announce -------------------------

expect_pings() {  # expect_pings <expected line> — herdr-pings.py on $T/config.toml
  local out; out=$(python3 "$ROOT/lib/herdr-pings.py" "$T/config.toml")
  [ "$out" = "$1" ] || fail "expected '$1', got '$out'"
}

t_pings_herdr_defaults_without_config() {
  expect_pings "off on"
}

t_pings_reports_toast_delivery_and_never_writes() {
  printf '[ui.toast]\ndelivery = "system"\n\n[ui.sound]\nenabled = false\n' > "$T/config.toml"
  cp "$T/config.toml" "$T/before"
  expect_pings "system off"
  cmp -s "$T/config.toml" "$T/before" || fail "the config was changed"
}

t_pings_agent_sound_overrides_the_global_switch() {
  printf '[ui.sound]\nenabled = false\n\n[ui.sound.agents]\nclaude = "on"\n' > "$T/config.toml"
  expect_pings "off on"
  printf '[ui.sound.agents]\nclaude = "off"\n' > "$T/config.toml"
  expect_pings "off off"
}

t_pings_config_with_bom() {
  printf '\xef\xbb\xbf[ui.toast]\ndelivery = "system"\n' > "$T/config.toml"
  expect_pings "system on"
}

t_pings_broken_config_is_unknown() {
  printf '[ui.toast\ndelivery = \n' > "$T/config.toml"
  expect_pings "unknown unknown"
}


# --- skill/drone-settings.json -----------------------------------------------------

t_drone_settings_silence_claude_code() {
  python3 - "$ROOT/skill/drone-settings.json" <<'SETTINGSPY' \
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
