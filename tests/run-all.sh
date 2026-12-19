#!/usr/bin/env bash
# tests/run-all.sh — every suite, one exit code: 0 when all passed.
# Usage: tests/run-all.sh [suite...]   (default: all of them, in the order below)
# HIVE_SKILL_DIR names the skill directory under test for the suites that drive hive (default: skill/
# of this checkout); see tests/lib/env.sh. tests/install always tests the files of this checkout.
# tests/completion is bash-only: it always tests skill/hive of this checkout (the completion files are
# replaced by cobra in the Go hive), so its green says nothing about a compiled hive's parity.
# tests/site compares a patched bash hive with a compiled one under site configuration: it needs a Go
# stage in HIVE_SKILL_DIR and passes, saying so, without one.
# HIVE_SUITE_TIMEOUT (seconds, default 1800) ends a suite that hangs; it then counts as failed.
set -uo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/.." && pwd)"

# name → command, relative to the repo root. Optional suites run only when their script exists.
declare -A SUITE=(
  [main]="tests/run.sh"
  [ctx]="tests/ctx/test-ctx.sh"
  [accounts]="tests/accounts/test-accounts.sh"
  [clickup]="tests/clickup/test-clickup.sh"
  [install]="tests/install/test-install.sh"
  [golden]="tests/golden/capture.sh --check"
  [completion]="tests/completion/test-completion.sh"
  [site]="tests/site/run.sh"
)
ORDER=(install golden ctx clickup accounts main completion site)

if [ $# -gt 0 ]; then
  for s in "$@"; do [ -n "${SUITE[$s]:-}" ] || { echo "unknown suite: $s (known: ${ORDER[*]})" >&2; exit 2; }; done
  ORDER=("$@")
fi

limit="${HIVE_SUITE_TIMEOUT:-1800}"
declare -a results=()
failed=0
for s in "${ORDER[@]}"; do
  read -r -a cmd <<<"${SUITE[$s]}"
  if [ ! -f "$ROOT/${cmd[0]}" ]; then
    results+=("skip  $s (no ${cmd[0]})")
    continue
  fi
  printf '\n=== %s: %s\n' "$s" "${SUITE[$s]}"
  start=$SECONDS
  timeout -k 10 "$limit" bash "$ROOT/${cmd[0]}" "${cmd[@]:1}"
  rc=$?
  took=$((SECONDS - start))
  if [ "$rc" = 0 ]; then
    results+=("ok    $s (${took}s)")
  else
    failed=1
    case "$rc" in
      124|137) results+=("FAIL  $s (timed out after ${limit}s)") ;;
      *)       results+=("FAIL  $s (exit $rc, ${took}s)") ;;
    esac
  fi
done

printf '\n=== summary\n'
printf '%s\n' "${results[@]}"
exit "$failed"
