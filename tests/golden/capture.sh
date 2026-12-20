#!/usr/bin/env bash
# tests/golden/capture.sh [--check] — a scripted session against the hive under test, recorded byte
# for byte: the tables and listings people and hooks read (status, status --all, fronts, inbox, gate,
# clean --dry-run, prune --dry-run), the herdr calls it made (lossless log) and the files it left.
# Without arguments it (re)writes the goldens in tests/golden/session/ from the hive under test.
# With --check it records into a scratch directory and diffs against the goldens; exit 1 on any
# difference. The goldens were recorded from the bash hive; the compiled one has matched them since.
# HIVE_SKILL_DIR names the skill directory under test (tests/lib/env.sh).
#
# Masked before comparing, because they differ from run to run and say nothing about behaviour: the
# scratch directory (<T>), the path of hive itself (hive), wall-clock times (<TIME>, <STAMP>), letter
# file names (<NS>-<from>.json), the random suffix of temp directories (<RAND>) and the sizes
# 'clean' reports (<SIZE>: du counts blocks, which differ from one filesystem to another). The help
# text is not recorded: its wording and layout are not contract (cobra regenerates it, plan §1.2).
# Everything else is compared as written.
set -uo pipefail

HERE="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
. "$ROOT/tests/lib/env.sh"
SKILL="$(hive_skill_dir "$ROOT")" || exit 2
HIVE="$SKILL/hive"
GOLD="$HERE/session"

check=0
case "${1:-}" in
  --check) check=1 ;;
  '') ;;
  *) echo "usage: tests/golden/capture.sh [--check]" >&2; exit 2 ;;
esac

umask 022
T="$(mktemp -d)"
trap 'rm -rf "$T"' EXIT
OUT="$T/out"; mkdir -p "$OUT"
export HOME="$T/home" HIVE_DIR="$T/hive" FAKE_HERDR_LOG="$T/herdr.log"
export HIVE_RULES_DIR="$T/rules" HIVE_COORD_DIR="$T/coord" HIVE_CLEAN_WORKTREES="$T/worktrees"
export HIVE_WATCH_COALESCE=0 HIVE_DISK_WARN_PCT=100
export PATH="$ROOT/tests/fake-herdr:$PATH"
mkdir -p "$HOME" "$HIVE_DIR" "$HIVE_RULES_DIR"
: > "$FAKE_HERDR_LOG"
echo "w1:p1" > "$HIVE_DIR/coord.pane"
cd "$T" || exit 2

mask() {
  sed -E \
    -e "s#$SKILL/hive#hive#g" \
    -e "s#$T#<T>#g" \
    -e 's#[0-9]{4}-[0-9]{2}-[0-9]{2} [0-9]{2}:[0-9]{2}:[0-9]{2}#<TIME>#g' \
    -e 's#^(clean: would (remove|free)) +[0-9.]+[BKMGTP]?#\1 <SIZE>#' \
    -e 's#[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?([+-][0-9]{2}:[0-9]{2}|Z)?#<TIME>#g' \
    -e 's#\b[0-9]{19}-#<NS>-#g' \
    -e 's#\b[0-9]{8}-[0-9]{6}\b#<STAMP>#g' \
    -e 's#(<T>/hive/(fronts/[a-z0-9_-]+/)?tmp/[A-Za-z0-9_.-]+)\.[A-Za-z0-9]{6}\b#\1.<RAND>#g'
}

N=0
# step <name> <command...> — runs one hive command; its stdout, stderr and exit code become one file.
step() {
  local name="$1"; shift
  N=$((N + 1))
  local f; f=$(printf '%s/%02d-%s.txt' "$OUT" "$N" "$name")
  "$@" > "$T/.stdout" 2> "$T/.stderr" < /dev/null
  local rc=$?
  { printf '$'; printf ' %q' "$@"; printf '\n'
    printf -- '--- stdout\n'; cat "$T/.stdout"
    printf -- '--- stderr\n'; cat "$T/.stderr"
    printf -- '--- exit %s\n' "$rc"
  } | mask > "$f"
}

drone() {  # drone <front|default> <name> <pane> [report-status] — a drone with a brief, written by hand
  local d="$HIVE_DIR/drones/$2"
  [ "$1" = default ] || d="$HIVE_DIR/fronts/$1/drones/$2"
  mkdir -p "$d"
  printf '{"name":"%s","workspace_id":"%s","pane_id":"%s","session_id":"5e55e55e-0000-4000-8000-%012d","cwd":"%s","account":""}\n' \
    "$2" "${3%%:*}" "$3" "${#2}" "$T" > "$d/meta.json"
  printf '# Brief: %s — the long task title that is cut at forty characters\n' "$2" > "$d/brief.md"
  [ -n "${4:-}" ] && printf 'STATUS: %s\n## Result\nsomething\n' "$4" > "$d/report.md"
  return 0
}

# --- the session ----------------------------------------------------------------
step status-empty        "$HIVE" status

drone default kafka w2:p1
drone default sql   w3:p1 DONE
drone default ghost w4:p1 BLOCKED
export FAKE_DEAD_PANES="w4:p1"
step status              "$HIVE" status
step status-one          "$HIVE" status sql

step front-add           "$HIVE" front add wms "warehouse management"
drone wms picker w5:p1
step status-all          "$HIVE" status --all
step fronts              "$HIVE" fronts

step send-done           env HIVE_DRONE=kafka KIND=done "$HIVE" send coord "finished a turn (report: DONE)" --body "all green"
step send-decision       env HIVE_DRONE=sql KIND=decision "$HIVE" send coord "which index?" --body $'option A\noption B'
step send-msg            "$HIVE" send kafka "next step" --body "take the second task"
step inbox-keep          "$HIVE" inbox --keep
step inbox               "$HIVE" inbox
step inbox-empty         "$HIVE" inbox
step inbox-drone         "$HIVE" inbox kafka

step gate-status-none    "$HIVE" gate status
step gate-enter-a        env HIVE_DRONE=kafka "$HIVE" gate enter "full suite, ~5 min"
step gate-enter-b        env HIVE_DRONE=sql "$HIVE" gate enter "browser proofs"
step gate-enter-refused  env HIVE_DRONE=picker "$HIVE" gate enter "third"
step gate-status-full    "$HIVE" gate status
step gate-queue-set      "$HIVE" gate queue set picker kafka
step gate-queue          "$HIVE" gate queue
# The queue marks who had a window since it was set, at one-second resolution: set it a minute back,
# so the release below lands after it whatever the clock does.
touch -d '-1 minute' "$HIVE_DIR/gate.queue"
step gate-release        env HIVE_DRONE=kafka "$HIVE" gate release "done"
step gate-force-release  "$HIVE" gate force-release sql "its drone is gone"
step gate-status-free    "$HIVE" gate status

mkdir -p "$HIVE_DIR/drones/ghost/work/build" "$HIVE_DIR/tmp/ghost.abc123" "$HIVE_DIR/tmp/kafka.def456"
printf 'object code\n' > "$HIVE_DIR/drones/ghost/work/build/out.o"
step clean-dry-run       "$HIVE" clean --dry-run
step prune-dry-run       "$HIVE" prune --dry-run

# Every herdr call of the session, each argument whole, and the files it left.
mask < "$FAKE_HERDR_LOG.jsonl" > "$OUT/herdr-calls.jsonl"
( cd "$HIVE_DIR" && find . -mindepth 1 ! -name '*.lock' ! -name '.*-lock' -printf '%y %m %P\n' | LC_ALL=C sort ) | mask > "$OUT/tree.txt"

if [ "$check" = 0 ]; then
  rm -rf "$GOLD"; mkdir -p "$GOLD"
  cp "$OUT"/* "$GOLD/"
  echo "goldens written: $GOLD ($(ls "$GOLD" | wc -l) files, from $HIVE)"
  exit 0
fi
echo "testing: $SKILL"
if diff -r -u "$GOLD" "$OUT" > "$T/diff"; then
  echo "goldens: $(ls "$GOLD" | wc -l) files match"
  exit 0
fi
sed -e "s#$OUT#<recorded>#g" "$T/diff"
echo "goldens: the session differs from $GOLD"
exit 1
