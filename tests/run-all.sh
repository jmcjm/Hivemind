#!/usr/bin/env bash
# tests/run-all.sh — every suite, one exit code: 0 when all passed.
# Usage: tests/run-all.sh [suite...]   (default: all of them; reported in the order below)
# HIVE_SKILL_DIR names the skill directory under test, a stage of 'hive install --stage <dir>' (see
# tests/lib/env.sh). Unset, this builds cmd/hive of this checkout (CGO_ENABLED=0) and writes a stage of
# it into a throwaway directory first.
# HIVE_SUITE_TIMEOUT (seconds, default 1800) ends a suite that hangs; it then counts as failed.
set -uo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/.." && pwd)"

. "$ROOT/tests/lib/parallel.sh"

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

STAGE_TMP=""
if [ -z "${HIVE_SKILL_DIR:-}" ]; then
  STAGE_TMP="$(mktemp -d)" || exit 2
  trap 'rm -rf "$STAGE_TMP"' EXIT
  (cd "$ROOT" && CGO_ENABLED=0 go build -o "$STAGE_TMP/hive" ./cmd/hive) || { echo "cannot build hive" >&2; exit 2; }
  "$STAGE_TMP/hive" install --stage "$STAGE_TMP/stage" >/dev/null || { echo "cannot write the test stage" >&2; exit 2; }
  export HIVE_SKILL_DIR="$STAGE_TMP/stage"
  echo "suites against $("$HIVE_SKILL_DIR/hive" version), staged in $HIVE_SKILL_DIR"
fi

limit="${HIVE_SUITE_TIMEOUT:-1800}"
RESULTS="$(mktemp -d)" || exit 2
trap 'rm -rf "$RESULTS" "$STAGE_TMP"' EXIT

suite() {  # suite <name> — runs it and leaves its line of the summary
  local s=$1 start=$SECONDS rc took
  local -a cmd
  read -r -a cmd <<<"${SUITE[$s]}"
  if [ ! -f "$ROOT/${cmd[0]}" ]; then
    echo "skip  $s (no ${cmd[0]})" >"$RESULTS/$s"
    return 0
  fi
  printf '\n=== %s: %s\n' "$s" "${SUITE[$s]}"
  timeout -k 10 "$limit" bash "$ROOT/${cmd[0]}" "${cmd[@]:1}"
  rc=$?
  took=$((SECONDS - start))
  case "$rc" in
    0)       echo "ok    $s (${took}s)" ;;
    124|137) echo "FAIL  $s (timed out after ${limit}s)" ;;
    *)       echo "FAIL  $s (exit $rc, ${took}s)" ;;
  esac >"$RESULTS/$s"
  return "$rc"
}

# Every suite works in throwaway directories of its own, so they all run at once.
parallel "${#ORDER[@]}" suite "${ORDER[@]}"
failed=$?

printf '\n=== summary\n'
for s in "${ORDER[@]}"; do cat "$RESULTS/$s" 2>/dev/null || echo "FAIL  $s (did not finish)"; done
exit "$failed"
