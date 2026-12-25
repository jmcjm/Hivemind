# tests/lib/env.sh — sourced by the shell suites before anything else runs: takes away what the host would
# otherwise leak into a test.

# One locale and one time zone: a test that formats a date must not produce Polish month names on
# one machine and English ones on another. A suite that needs another zone sets TZ after this.
export LC_ALL=C.UTF-8 LANG=C.UTF-8 TZ=UTC
unset LANGUAGE LC_TIME LC_MESSAGES

# Every hc-hive, hc and stand-in setting the caller's shell carries (a suite started from inside a drone has
# HIVE_DRONE, HC_HIVE_ROLE and more): each test starts from the defaults and sets only what it means to.
for v in $(compgen -v | grep -E '^(HIVE_|HC_|HERDR_|FAKE_)'); do
  unset "$v" 2>/dev/null
done
unset v CLAUDE_CONFIG_DIR NO_COLOR
