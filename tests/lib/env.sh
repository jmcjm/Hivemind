# tests/lib/env.sh — sourced by every suite before anything else runs.
# Pins what the host would otherwise leak into a test, and names the skill directory under test.
#
# HIVE_SKILL_DIR — the skill directory the suites drive (default: skill/ of this checkout). It holds
# 'hive' and the hook scripts and data files next to it: hooks and hive itself find their siblings
# through their own resolved path, so a binary alone is not enough. For a compiled hive, stage a
# directory with the binary as 'hive' plus the hook shims and data files, and point this at it.
#
# The hook shims of a test stage: one executable file per hook, under the hook's script name
# (coord-mail-check.sh, coord-mail-wake.sh, coord-creed-inject.sh, coord-compact-brief.sh,
# coord-context-guard.sh, coord-prompt-reminder.sh, drone-ping.sh), each exec'ing the 'hive' NEXT TO ITSELF:
#
#     #!/bin/sh
#     exec "$(dirname "$(readlink -f "$0")")/hive" hook coord-mail-check "$@"
#
# Not the installed form that execs "$HOME/.local/bin/hive": every test runs with a throwaway HOME,
# where no hive is installed. A symlink to the binary is not a shim either: the binary would run
# under the hook's name with no 'hook <name>' in front. run_hook executes an executable hook file
# directly, and runs a non-executable one (the bash scripts) through bash.

# Read before the clean-up below takes every HIVE_* variable away.
_HIVE_SKILL_DIR_IN="${HIVE_SKILL_DIR:-}"

# One locale and one time zone: a test that formats a date must not produce Polish month names on
# one machine and English ones on another. A suite that needs another zone sets TZ after this.
export LC_ALL=C.UTF-8 LANG=C.UTF-8 TZ=UTC
unset LANGUAGE LC_TIME LC_MESSAGES

# hive_env_clean — drops every hive, herdr and stand-in setting the caller's shell carries (a suite
# started from inside a drone has HIVE_DRONE, HERDR_PANE_ID and more), so each test starts from the
# defaults and sets only what it means to.
hive_env_clean() {
  local v
  for v in $(compgen -v | grep -E '^(HIVE_|HERDR_|FAKE_)'); do
    unset "$v" 2>/dev/null
  done
  unset CLAUDE_CONFIG_DIR KIND NO_COLOR
}
hive_env_clean

# hive_skill_dir <repo-root> [override] — the absolute skill directory under test: the override (a
# suite's own argument), else HIVE_SKILL_DIR, else <repo-root>/skill. Fails with a message when it
# holds no executable 'hive', or when that 'hive' does not answer like one (hive_preflight).
hive_skill_dir() {
  local root="$1" dir
  dir="${2:-${_HIVE_SKILL_DIR_IN:-$root/skill}}"
  dir="$(readlink -f "$dir")" && [ -d "$dir" ] || { echo "skill directory not found: ${2:-${_HIVE_SKILL_DIR_IN:-$root/skill}}" >&2; return 2; }
  [ -x "$dir/hive" ] || { echo "no executable hive in $dir" >&2; return 2; }
  hive_preflight "$root" "$dir" || return 2
  printf '%s\n' "$dir"
}

# hive_preflight <repo-root> <skill-dir> — one 'hive status' against an empty swarm, in a sandbox of
# its own with the stand-in herdr, at most 10 s. A stub or a broken build stops the suite here, at
# once and with what it said, instead of failing hundreds of assertions or hanging in a watcher test.
hive_preflight() {
  local root="$1" dir="$2" box out rc
  box="$(mktemp -d)" || return 1
  mkdir -p "$box/home" "$box/hive"
  out=$(cd "$box" && env -i PATH="$root/tests/fake-herdr:$PATH" HOME="$box/home" HIVE_DIR="$box/hive" \
          FAKE_HERDR_LOG="$box/herdr.log" LC_ALL=C.UTF-8 TZ=UTC \
          timeout -k 2 10 "$dir/hive" status </dev/null 2>&1)
  rc=$?
  rm -rf "$box"
  case "$rc:$out" in
    0:*"no drones"*) return 0 ;;
  esac
  if [ "$rc" = 124 ] || [ "$rc" = 137 ]; then
    echo "hive under test did not answer 'hive status' within 10 s: $dir/hive" >&2
  else
    echo "hive under test does not behave like hive ('hive status' on an empty swarm: exit $rc): $dir/hive" >&2
    [ -n "$out" ] && printf '  %s\n' "$out" | head -5 >&2
  fi
  return 1
}

# hook_argv <name> — HOOK=(the command that runs hook <name> of the skill directory $SKILL): the
# file itself when it is executable (a shim, see above), else bash on the script.
hook_argv() {
  local f="${SKILL:?SKILL must name the skill directory under test}/$1.sh"
  if [ -x "$f" ]; then HOOK=("$f"); else HOOK=(bash "$f"); fi
}
run_hook() {  # run_hook <name> [args] — runs hook <name> of $SKILL, stdin passed on
  local name="$1"; shift
  hook_argv "$name"
  "${HOOK[@]}" "$@"
}
