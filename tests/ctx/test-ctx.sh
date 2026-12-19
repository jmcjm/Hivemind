#!/usr/bin/env bash
# tests/ctx/test-ctx.sh [skill-dir]  (default: $HIVE_SKILL_DIR, else skill/) — what keeps the coordinator's context small:
# the watcher's quiet filter and burst coalescing, the sweep's per-state deduplication and its
# background-shell check, 'Rules:' expansion and the refusal without boundaries, coord-start,
# the Stop backstop counting only loud mail, the context guard and coord-settings.json.
# Nothing real runs: herdr and notify-send are the stand-ins in fake-bin/, HOME and HIVE_DIR are
# throwaway directories. The scripts under test (default: the repo's skill/) are COPIED into a
# throwaway skill directory, so every script finds its siblings (hive) next to itself.
set -uo pipefail

HERE="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
. "$HERE/../lib/env.sh"
SRC="$(hive_skill_dir "$HERE/../.." "${1:-}")" || exit 2
T="$(mktemp -d)"; ERRF="$(mktemp)"
BG_PIDS=()
cleanup() {
  local p
  for p in ${BG_PIDS[@]+"${BG_PIDS[@]}"}; do kill "$p" 2>/dev/null; done
  chmod -R u+rwx "$T" 2>/dev/null; rm -rf "$T" "$ERRF"
}
trap cleanup EXIT

# hive, the hooks run here and the settings file asserted on are required. coord-scope.sh,
# ctx_size.py and drone-context-guard.sh are the bash hooks' helpers (drone-ping.sh runs the guard
# itself): copied when the stage has them, which a compiled hive's stage does not.
SK="$T/skill"; mkdir -p "$SK"
for f in hive coord-mail-check.sh coord-context-guard.sh coord-settings.json drone-ping.sh; do
  cp -p "$SRC/$f" "$SK/$f" || { echo "missing: $SRC/$f" >&2; exit 2; }
done
for f in coord-scope.sh ctx_size.py drone-context-guard.sh; do
  [ -e "$SRC/$f" ] && cp -p "$SRC/$f" "$SK/"
done
HIVE="$SK/hive"
SKILL="$SK"   # run_hook runs the hooks of the copy
echo "testing: $SRC"

export TZ=UTC
export HOME="$T/home" HIVE_DIR="$T/hive" FAKE_PANES="$T/panes" FAKE_HERDR_LOG="$T/herdr.log" FAKE_NOTIFY_LOG="$T/notify.log"
export HIVE_RULES_DIR="$T/rules" HIVE_COORD_DIR="$T/coord"
export PATH="$HERE/fake-bin:$PATH"
unset HIVE_DRONE HIVE_FRONT HERDR_PANE_ID HERDR_HIVE_ROLE HIVE_COORD_PANE HIVE_ACCOUNT CLAUDE_CONFIG_DIR FAKE_CURRENT_PANE HIVE_WATCH_ALL KIND
mkdir -p "$HOME" "$HIVE_DIR" "$FAKE_PANES" "$HIVE_RULES_DIR"
echo '{}' > "$HOME/.claude.json"

# --- assertions -------------------------------------------------------------
PASS=0; FAIL=0
ok()    { PASS=$((PASS+1)); printf '  ok    %s\n' "$1"; }
bad()   { FAIL=$((FAIL+1)); printf '  FAIL  %s\n' "$1"; shift; printf '        %s\n' "$@"; }
eq()    { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "expected: $2" "actual:   $3"; fi; }
has()   { case "$3" in *"$2"*) ok "$1" ;; *) bad "$1" "missing:  $2" "in:       $3" ;; esac; }
hasnt() { case "$3" in *"$2"*) bad "$1" "unwanted: $2" "in:       $3" ;; *) ok "$1" ;; esac; }
section() { printf '\n%s\n' "$1"; }
run() { OUT=$("$@" 2>"$ERRF"); RC=$?; ERR=$(cat "$ERRF"); }

# send_as <from> <kind> <subject> — a letter to coord, the way drone-ping.sh and drones send it
send_as() { HIVE_DRONE="$1" KIND="$2" "$HIVE" send coord "$3" --body "body of $3" >/dev/null 2>&1; }
coord_letters() { find "$HIVE_DIR/mail/coord" -maxdepth 1 -name '*.json' 2>/dev/null | wc -l | tr -d ' '; }
coord_subjects() {
  local f
  for f in "$HIVE_DIR"/mail/coord/*.json; do
    [ -e "$f" ] && python3 -c "import json,sys; print(json.load(open(sys.argv[1]))['subject'])" "$f"
  done
}
clear_coord() { rm -f "$HIVE_DIR"/mail/coord/*.json; }
NOREP="finished a turn (report: no report)"

# =============================================================================
section "classification: which letters wake the coordinator"
send_as a done "$NOREP"
send_as b done "finished a turn (report: DONE)"
send_as c done "finished a turn (report: BLOCKED)"
send_as d decision "needs a decision"
send_as e msg "question about the schema"
HIVE_DRONE=sweep KIND=sweep "$HIVE" send coord "SWEEP: drone x sits idle without a report" --body x >/dev/null 2>&1
run "$HIVE" _loud
eq "five of six letters are loud (the no-report turn is quiet)" 5 "$OUT"
eq "the quiet letter is still delivered to the mailbox" 6 "$(coord_letters)"
run env HIVE_WATCH_ALL=1 "$HIVE" _loud
eq "HIVE_WATCH_ALL=1 makes every letter loud" 6 "$OUT"
run "$HIVE" inbox --keep
has "hive inbox lists the quiet letter too" "$NOREP" "$OUT"
send_as m msg "$NOREP"
run "$HIVE" _loud
eq "the no-report subject is quiet only on a finished turn (kind done), not in a message" 6 "$OUT"
printf '{"from":"x","subj' > "$HIVE_DIR/mail/coord/1-cut.json"
echo '[]' > "$HIVE_DIR/mail/coord/2-list.json"
run "$HIVE" _loud
eq "a letter that cannot be read is loud, not skipped" 8 "$OUT"
run "$HIVE" inbox --keep
has "hive inbox names an unreadable letter instead of skipping it" "unreadable letter: 1-cut.json" "$OUT"
has "a letter that is valid JSON but no letter is named too" "unreadable letter: 2-list.json" "$OUT"
has "with --keep, at its place in the mailbox" "$HIVE_DIR/mail/coord/1-cut.json" "$OUT"
run "$HIVE" inbox
has "without --keep, at its place in the archive" "$HIVE_DIR/mail/.archive/1-cut.json" "$OUT"
clear_coord

# =============================================================================
section "watch: quiet letters wake nobody, a burst is one line, the reminder counts loud mail only"
send_as old-quiet done "$NOREP"
send_as old-loud msg "left from before the watcher"
export HIVE_WATCH_COALESCE=2 HIVE_MAIL_REMIND=1
"$HIVE" watch > "$T/watch.out" 2>&1 &
WPID=$!; BG_PIDS+=("$WPID")
sleep 1.5
send_as q1 done "$NOREP"
send_as l1 msg "first of a burst"
send_as l2 done "finished a turn (report: DONE)"
send_as l3 decision "needs a decision"
sleep 5
send_as solo msg "alone"
sleep 7
kill "$WPID" 2>/dev/null; wait "$WPID" 2>/dev/null
unset HIVE_WATCH_COALESCE HIVE_MAIL_REMIND
W=$(cat "$T/watch.out")
has "backlog counts the loud letter and names the quiet one" "HIVE-MAIL backlog: 1 unread (+1 quiet)" "$W"
hasnt "a turn ended without a report prints nothing" "q1 [finished]" "$W"
has "three letters within the coalescing window are one line" "HIVE-MAIL 3 letters: l1 [message] first of a burst | l2 [finished]" "$W"
eq "the burst produced exactly one notification" 1 "$(grep -c '^HIVE-MAIL 3 letters' "$T/watch.out")"
has "a lone letter keeps the classic line" "HIVE-MAIL solo [message] alone" "$W"
has "the reminder counts the five loud letters, not the two quiet ones" "HIVE-MAIL reminder: 5 unread" "$W"
eq "nothing but backlog, burst, solo and reminders was printed" 0 "$(grep -vcE '^HIVE-MAIL (backlog|3 letters|solo|reminder)' "$T/watch.out")"
clear_coord

# =============================================================================
section "the human is not pinged about quiet mail nobody listens to"
rm -f "$HIVE_DIR/.watch-coord" "$HIVE_DIR/.watch-coord.last" "$HIVE_DIR/.stranded-notice"
echo "wC:p1" > "$HIVE_DIR/coord.pane"; touch -d '1 hour ago' "$HIVE_DIR/coord.pane"
export HIVE_UNWATCHED_GRACE=0
: > "$FAKE_NOTIFY_LOG"
send_as a done "$NOREP"
eq "a quiet letter to an unwatched coordinator raises no alert" 0 "$(wc -l < "$FAKE_NOTIFY_LOG" | tr -d ' ')"
send_as b msg "a real question"
has "a loud one does" "no coordinator is listening" "$(cat "$FAKE_NOTIFY_LOG")"
has "the alert counts loud letters only" "1 letter(s) waiting" "$(cat "$FAKE_NOTIFY_LOG")"
unset HIVE_UNWATCHED_GRACE
clear_coord; rm -f "$HIVE_DIR/.stranded-notice"

# =============================================================================
section "sweep: one alert per drone and state"
mkdrone() {  # mkdrone <name> <pane> <status> <sid>
  mkdir -p "$HIVE_DIR/drones/$1"
  printf '{"name":"%s","workspace_id":"w","pane_id":"%s","session_id":"%s","cwd":"/tmp","account":""}\n' "$1" "$2" "$4" \
    > "$HIVE_DIR/drones/$1/meta.json"
  echo "# brief" > "$HIVE_DIR/drones/$1/brief.md"
  echo "$3" > "$FAKE_PANES/$2.status"
}
sweep_count() { coord_subjects | grep -c "SWEEP: drone $1 " || true; }
touch "$HIVE_DIR/.watch-coord"     # a live watcher: the sweep's mail section stays quiet
SID1="test-sid-$$-d1"
mkdrone d1 wD:p1 idle "$SID1"
"$HIVE" sweep >/dev/null 2>&1
eq "an idle drone without a report is reported" 1 "$(sweep_count d1)"
"$HIVE" sweep >/dev/null 2>&1; "$HIVE" sweep >/dev/null 2>&1
eq "the same state is not reported again on later passes" 1 "$(sweep_count d1)"
echo done > "$FAKE_PANES/wD:p1.status"
"$HIVE" sweep >/dev/null 2>&1
eq "idle and done are one state" 1 "$(sweep_count d1)"
echo working > "$FAKE_PANES/wD:p1.status"
"$HIVE" sweep >/dev/null 2>&1
eq "working (under the hour) raises nothing" 1 "$(sweep_count d1)"
echo idle > "$FAKE_PANES/wD:p1.status"
"$HIVE" sweep >/dev/null 2>&1
eq "back to idle after working: a new stall, reported again" 2 "$(sweep_count d1)"
touch -d '2 hours ago' "$HIVE_DIR/drones/d1/.sweep-idle"
"$HIVE" sweep >/dev/null 2>&1
eq "after HIVE_SWEEP_RENOTIFY (60 min) the same state is reported again" 3 "$(sweep_count d1)"
touch -d '40 minutes ago' "$HIVE_DIR/drones/d1/.sweep-idle"
"$HIVE" sweep >/dev/null 2>&1
eq "40 minutes is not enough for a re-alert (the old limit was 30)" 3 "$(sweep_count d1)"
clear_coord
rm -f "$HIVE_DIR/drones/d1/.sweep-idle"; chmod a-w "$HIVE_DIR/mail/coord"
run "$HIVE" sweep
chmod u+w "$HIVE_DIR/mail/coord"
has "an alert that cannot reach the mailbox is logged as not delivered" "sweep: NOT delivered" "$OUT"
eq "and keeps no marker" no "$([ -e "$HIVE_DIR/drones/d1/.sweep-idle" ] && echo yes || echo no)"
"$HIVE" sweep >/dev/null 2>&1
eq "so the next pass delivers it, not one an hour later" 1 "$(sweep_count d1)"
clear_coord

# =============================================================================
section "sweep: a drone waiting on its own background shells is not stalled"
SID2="test-sid-$$-d2"
mkdrone d2 wD:p2 idle "$SID2"
# A stand-in for the drone's Claude Code: argv[0] 'claude', the session id on its command line, one
# child that looks like a Bash tool shell (its command line names a shell snapshot).
( exec -a claude bash -c 'bash -c "sleep 60; :" /x/shell-snapshots/snapshot-zsh-test & wait' _ --session-id "$SID2" ) &
CPID=$!; BG_PIDS+=("$CPID")
sleep 0.5
run "$HIVE" sweep
eq "an idle drone with a background shell is not reported" 0 "$(sweep_count d2)"
has "the sweep says why in its log" "d2 waits on 1 background shell(s)" "$OUT"
"$HIVE" sweep >/dev/null 2>&1
eq "still waiting: still nothing" 0 "$(sweep_count d2)"
# Processes come and go while the sweep reads /proc (drones build and test): a process gone between
# the listing and the read of its cmdline must not crash the scan into "nothing runs".
( while :; do /bin/true; done ) &
CHURN=$!; BG_PIDS+=("$CHURN")
touch -d '10 minutes ago' "$HIVE_DIR/drones/d2/.sweep-bgwait"
BGM=$(stat -c %Y "$HIVE_DIR/drones/d2/.sweep-bgwait")
for i in 1 2 3 4 5 6 7 8 9 10; do "$HIVE" sweep >/dev/null 2>&1; done
kill "$CHURN" 2>/dev/null; wait "$CHURN" 2>/dev/null
eq "process churn during the scan raises no false stall (10 passes)" 0 "$(sweep_count d2)"
eq "and does not restart the bgwait clock" "$BGM" "$(stat -c %Y "$HIVE_DIR/drones/d2/.sweep-bgwait" 2>/dev/null)"
# A scan that fails outright: a process table that exists but cannot be listed (HIVE_PROC_ROOT).
mkdir -p "$T/noproc/self"; chmod 111 "$T/noproc"
badscan() { HIVE_PROC_ROOT="$T/noproc" "$HIVE" "$@"; }
run badscan sweep
has "a failed /proc scan is logged as unknown" "d2 background shells unknown" "$OUT"
eq "and raises nothing" 0 "$(sweep_count d2)"
eq "and leaves the bgwait marker as it was" "$BGM" "$(stat -c %Y "$HIVE_DIR/drones/d2/.sweep-bgwait" 2>/dev/null)"
noscan() { coord_subjects | grep -c 'SWEEP: cannot scan /proc for drone d2' || true; }
for i in 2 3 4 5; do badscan sweep >/dev/null 2>&1; done
eq "five failed scans in a row: still nothing" 0 "$(noscan)"
badscan sweep >/dev/null 2>&1
eq "the sixth (HIVE_SWEEP_NOSCAN) tells the coordinator the scan keeps failing" 1 "$(noscan)"
badscan sweep >/dev/null 2>&1
eq "once" 1 "$(noscan)"
touch -d '2 hours ago' "$HIVE_DIR/drones/d2/.sweep-noscan"
badscan sweep >/dev/null 2>&1
eq "and again after HIVE_SWEEP_RENOTIFY while the scan keeps failing" 2 "$(noscan)"
eq "still without a stall alert or a restarted bgwait clock" "0 $BGM" "$(sweep_count d2) $(stat -c %Y "$HIVE_DIR/drones/d2/.sweep-bgwait" 2>/dev/null)"
chmod 755 "$T/noproc"
"$HIVE" sweep >/dev/null 2>&1
eq "a scan that works again clears the count" no "$([ -e "$HIVE_DIR/drones/d2/.sweep-bgunknown" ] && echo yes || echo no)"
touch -d '3 hours ago' "$HIVE_DIR/drones/d2/.sweep-bgwait"
"$HIVE" sweep >/dev/null 2>&1
has "a wait longer than HIVE_SWEEP_BGWAIT (2 h) is reported" "SWEEP: drone d2 idle" "$(coord_subjects)"
"$HIVE" sweep >/dev/null 2>&1
eq "and only once" 1 "$(sweep_count d2)"
for c in $(pgrep -P "$CPID"); do pkill -P "$c" 2>/dev/null; kill "$c" 2>/dev/null; done   # by PID only
kill "$CPID" 2>/dev/null; wait "$CPID" 2>/dev/null
sleep 0.3
"$HIVE" sweep >/dev/null 2>&1
has "background work gone, turn ended, no report: now it is a stall" "SWEEP: drone d2 sits idle without a report" "$(coord_subjects)"
rm -rf "$HIVE_DIR/drones/d1" "$HIVE_DIR/drones/d2"
clear_coord

# =============================================================================
section "sweep: the overdue reminder re-nags on the one HIVE_SWEEP_RENOTIFY default (60 min)"
echo "wC:p1" > "$HIVE_DIR/coord.pane"; echo idle > "$FAKE_PANES/wC:p1.status"
send_as o msg "an old question"; touch -d '45 minutes ago' "$HIVE_DIR"/mail/coord/*.json
touch -d '40 minutes ago' "$HIVE_DIR/.overdue-notice"; : > "$FAKE_NOTIFY_LOG"
touch "$HIVE_DIR/.watch-coord"; "$HIVE" sweep >/dev/null 2>&1
eq "40 minutes after the last reminder: none (the overdue path used to say 30)" 0 "$(grep -c 'Swarm mail unread' "$FAKE_NOTIFY_LOG")"
touch -d '61 minutes ago' "$HIVE_DIR/.overdue-notice"
touch "$HIVE_DIR/.watch-coord"; "$HIVE" sweep >/dev/null 2>&1
eq "after 60 minutes: reminded again" 1 "$(grep -c 'Swarm mail unread' "$FAKE_NOTIFY_LOG")"
clear_coord; rm -f "$HIVE_DIR/.overdue-notice"

# =============================================================================
section "task: 'Rules:' pulls the boundary blocks from files"
printf -- '- COMMON-1\n- COMMON-2\n' > "$HIVE_RULES_DIR/common.md"
printf -- '- REPO-1\n' > "$HIVE_RULES_DIR/repo.md"
printf -- '- REVIEW-1\n' > "$HIVE_RULES_DIR/review.md"
mkdrone t1 wT:p1 working "test-sid-$$-t1"
brief() { printf '%s\n' "$@" > "$T/brief.md"; }
# turn_over <drone> — the drone's current turn ended and it took its queued task. Each task below
# stands for the next turn: a working drone takes one queued task (.task-queued), and the Go hive
# refuses a second one until it sees the drone idle, which the sections below are not about.
turn_over() { rm -f "$HIVE_DIR/drones/$1/.task-queued"; }
B="$HIVE_DIR/drones/t1/brief.md"

brief "# Task" "" "Do the thing." "" "Rules: repo review" "" "## Next"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a brief with 'Rules:' is accepted" 0 "$RC"
has "the task names the blocks it used" "common.md repo.md review.md" "$OUT"
G=$(cat "$B")
has "the common block comes first, then the named ones in order" $'## Boundaries (absolute)\n\n- COMMON-1\n- COMMON-2\n\n- REPO-1\n\n- REVIEW-1' "$G"
hasnt "the directive line is gone" "Rules: repo review" "$G"
has "the rest of the brief stays" $'Do the thing.' "$G"
has "the reporting protocol is still appended" "## Reporting protocol (mandatory)" "$G"

brief "# Task" "Rules: repo" "" "## Boundaries" "- TASK-SPECIFIC" "" "## Next"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
G=$(cat "$B")
eq "a brief with its own boundaries heading gets no second one" 1 "$(grep -c '^## Boundaries' "$B")"
has "the blocks go to the top of that section, before the task's own lines" $'## Boundaries\n\n- COMMON-1\n- COMMON-2\n\n- REPO-1\n\n- TASK-SPECIFIC' "$G"

brief "# Task" "" "## Boundaries (absolute)" "- written by hand"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a brief with a hand-written boundaries section is accepted as it is" 0 "$RC"
has "and left alone" $'## Boundaries (absolute)\n- written by hand' "$(cat "$B")"

brief "# Task" "Do the thing."
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a brief with no boundaries at all is refused" 1 "$RC"
has "the refusal says what to add" "brief has no boundaries" "$ERR"
has "and lists the blocks there are" "common repo review" "$ERR"
has "a refused brief leaves the drone's current brief as it was" "written by hand" "$(cat "$B" 2>/dev/null)"
hasnt "and is not installed" "Do the thing." "$(cat "$B" 2>/dev/null)"
eq "and leaves no staging file behind" no "$([ -e "$HIVE_DIR/drones/t1/.brief.staged" ] && echo yes || echo no)"

brief "# Task" '```' "Rules: repo" '```'
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a 'Rules:' line inside a code fence is text, not a directive" 1 "$RC"

brief "# Task" "Rules: repo nosuch"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "an unknown block is refused" 1 "$RC"
has "naming the missing one" "no boundary block for: nosuch" "$ERR"
has "and the drone's current brief stays" "written by hand" "$(cat "$B" 2>/dev/null)"

brief "# Task" "" "## Boundaries" "- Rules: keep the public API stable"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a sentence starting with 'Rules:' is a directive too, in a list as well: refused" 1 "$RC"
has "and the refusal says why and what to do" "Every line starting with 'Rules:' is a directive, a list item too: reword" "$ERR"

turn_over t1; run "$HIVE" task t1 "$T/no-such-brief.md"
eq "a brief file that cannot be read is refused" 1 "$RC"
has "and the drone's current brief stays too" "written by hand" "$(cat "$B" 2>/dev/null)"

brief "# Task" "Do the thing."
turn_over t1; run env HIVE_NO_RULES=1 "$HIVE" task t1 "$T/brief.md"
eq "HIVE_NO_RULES=1 lets a brief without boundaries through" 0 "$RC"

brief "# Task" "Rules: repo" "" "Do the thing." "" "Rules: review"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
G=$(cat "$B")
eq "two directive lines are one: accepted" 0 "$RC"
has "with the blocks of both, in order" $'- REPO-1\n\n- REVIEW-1' "$G"
hasnt "and the second line does not stay behind" "Rules: review" "$G"
eq "under one heading" 1 "$(grep -c '^## Boundaries' "$B")"

brief "# Task" "### Rules of the game" "- be nice"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a heading that only starts with 'Rules' is no boundaries section" 1 "$RC"

brief "# Task" "~~~" "Rules: repo" "~~~"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a 'Rules:' line inside a ~~~ fence is text" 1 "$RC"

brief "# Task" "Example:" "" "    Rules: nosuch" "" "Rules: repo"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "an indented code line is not a directive" 0 "$RC"

brief "# Task" 'Rules: `repo`, `review`'
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "block names in backticks work" 0 "$RC"

printf '\xef\xbb\xbfRules: repo\nDo the thing.\n' > "$T/brief.md"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a brief starting with a BOM works" 0 "$RC"

brief "# Task" "**Rules:** review"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a bold 'Rules:' line is a directive too" 0 "$RC"
has "with the common block and the named one only" $'## Boundaries (absolute)\n\n- COMMON-1\n- COMMON-2\n\n- REVIEW-1' "$(cat "$B")"

brief "# Task" "rules: review"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a lowercase 'rules:' line is a directive" 0 "$RC"
has "expanded like any other" $'## Boundaries (absolute)\n\n- COMMON-1\n- COMMON-2\n\n- REVIEW-1' "$(cat "$B")"

brief "# Task" "Rules: Common review"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "'Common' with a capital is the common block, not a missing one" 0 "$RC"
eq "and it comes once" 1 "$(grep -c -- '- COMMON-1' "$B")"

printf '5\n' > "$HIVE_DIR/drones/t1/.sweep-bgunknown"; : > "$HIVE_DIR/drones/t1/.sweep-noscan"
brief "# Task" "Rules: repo"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a new task resets the sweep's verdicts, the /proc count included" "" "$(ls -A "$HIVE_DIR/drones/t1" | grep '^\.sweep-')"

rm -f "$HIVE_RULES_DIR/common.md"
brief "# Task" "Rules: review"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "without common.md the named blocks still work" 0 "$RC"
has "on their own" $'## Boundaries (absolute)\n\n- REVIEW-1' "$(cat "$B")"
brief "# Task" "Rules:"
turn_over t1; run "$HIVE" task t1 "$T/brief.md"
eq "a 'Rules:' line naming nothing, without common.md, is refused" 1 "$RC"
has "saying so" "has no common.md" "$ERR"
rm -rf "$HIVE_DIR/drones/t1"

# =============================================================================
section "coord-start"
run "$HIVE" coord-start --dry-run
eq "outside a herdr pane it refuses" 1 "$RC"
has "saying where to run it" "run it in the herdr pane" "$ERR"
export FAKE_CURRENT_PANE="wK:p1"
run "$HIVE" coord-start --dry-run -- --resume abc
eq "in a pane, --dry-run succeeds" 0 "$RC"
has "it runs in the coordinator directory" "$HIVE_COORD_DIR" "$OUT"
has "with coord-settings.json" "--settings $SK/coord-settings.json" "$OUT"
has "and passes claude's own flags through" "--resume abc" "$OUT"
eq "a dry run registers nothing" "" "$(cat "$HIVE_DIR/coord.pane" 2>/dev/null | grep -x wK:p1)"
run env HIVE_DRONE=x "$HIVE" coord-start --dry-run
eq "a drone cannot start a coordinator" 1 "$RC"
unset FAKE_CURRENT_PANE

# =============================================================================
section "Stop backstop: only loud mail holds the coordinator's turn"
echo "wC:p1" > "$HIVE_DIR/coord.pane"; echo idle > "$FAKE_PANES/wC:p1.status"; echo "coord-sid" > "$FAKE_PANES/wC:p1.sid"
send_as a done "$NOREP"
mail_check() { printf '%s\n' "$1" | run_hook coord-mail-check; }   # mail_check <payload>
run mail_check '{"session_id":"coord-sid"}'
eq "only quiet mail: the turn may end" "" "$OUT"
send_as b msg "a real question"
run mail_check '{"session_id":"coord-sid"}'
has "loud mail: the turn is held" '"decision": "block"' "$OUT"
has "and the count is of loud letters" "1 unread letter(s)" "$OUT"
run mail_check "$(python3 -c 'import json; print(json.dumps({"session_id":"coord-sid","last_assistant_message":"x"*200000}))')"
has "a payload over 128 KB (a long last message) is still read" '"decision": "block"' "$OUT"
run mail_check '{"session_id":"other-sid"}'
eq "another session is never held" "" "$OUT"
clear_coord

# =============================================================================
section "context guard"
TR="$T/transcript.jsonl"
usage_line() { printf '{"type":"assistant","isSidechain":%s,"message":{"usage":{"input_tokens":%s,"cache_read_input_tokens":%s,"cache_creation_input_tokens":%s}}}\n' "$@"; }
guard() { printf '{"session_id":"s1","transcript_path":"%s","stop_hook_active":%s}' "$TR" "${1:-false}" \
          | HIVE_COORD_GUARD_NOTIFY=0 run_hook coord-context-guard; }
{ usage_line false 2 300000 1000; usage_line true 2 900000 0; } > "$TR"
eq "under the threshold: nothing (a sidechain's size is not the coordinator's)" "" "$(guard)"
usage_line false 2 349000 2000 >> "$TR"
O=$(guard)
has "over the threshold (330k): the end of the turn is blocked" '"decision": "block"' "$O"
has "with the size in the reason" "Context ~351k" "$O"
eq "a second stop in the same epoch passes" "" "$(guard)"
eq "a stop the hook already held passes" "" "$(guard true)"
usage_line false 2 40000 1000 >> "$TR"
eq "after the compaction the context is small: nothing" "" "$(guard)"
usage_line false 2 360000 1000 >> "$TR"
has "the next epoch warns again" '"decision": "block"' "$(guard)"
usage_line false 2 360000 1000 >> "$TR"
has "the reason text can be set (HIVE_COORD_GUARD_MSG)" "Save to STATE.md, context ~361k" \
  "$(printf '{"session_id":"s2","transcript_path":"%s"}' "$TR" | HIVE_COORD_GUARD_NOTIFY=0 HIVE_COORD_GUARD_MSG='Save to STATE.md, context ~{k}k' run_hook coord-context-guard)"
has "the reason text names the session's front ({front})" "Save the state of front wms" \
  "$(printf '{"session_id":"s4","transcript_path":"%s"}' "$TR" | HIVE_FRONT=wms HIVE_COORD_GUARD_NOTIFY=0 HIVE_COORD_GUARD_MSG='Save the state of front {front}' run_hook coord-context-guard)"
has "a session without a front is the default front's" "Save the state of front default" \
  "$(printf '{"session_id":"s5","transcript_path":"%s"}' "$TR" | HIVE_COORD_GUARD_NOTIFY=0 HIVE_COORD_GUARD_MSG='Save the state of front {front}' run_hook coord-context-guard)"
eq "no temporary file is left behind" "" "$(ls -A "$HIVE_DIR" | grep '^\.context-guard\.' || true)"
drone_guard() { printf '{"session_id":"s3","transcript_path":"%s"}' "$TR" | HIVE_DRONE=x run_hook coord-context-guard; }
run drone_guard
eq "a drone is never guarded" "" "$OUT"
rm -f "$HIVE_DIR/.context-guard"
usage_line false 2 360000 1000 > "$TR"
has "a fresh epoch over the threshold warns" '"decision": "block"' "$(guard)"
printf '{"type":"assistant","isApiErrorMessage":true,"message":{"model":"<synthetic>","usage":{"input_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}\n' >> "$TR"
eq "an API error (a synthetic message, usage 0) is no reading: the epoch goes on" "" "$(guard)"
usage_line false 2 361000 1000 >> "$TR"
eq "so the next turn over the threshold is not warned a second time" "" "$(guard)"
rm -f "$HIVE_DIR/.context-guard"
O=$(printf '{"session_id":"s9","transcript_path":"%s","last_assistant_message":"%s"}' "$TR" "$(printf 'x%.0s' $(seq 1 140000))" \
    | HIVE_COORD_GUARD_NOTIFY=0 run_hook coord-context-guard)
has "a payload over 128 KB (a long last message) still reaches the guard" '"decision": "block"' "$O"

# =============================================================================
section "coord-settings.json"
S=$(cat "$SK/coord-settings.json")
has "auto-compaction on" '"autoCompactEnabled": true' "$S"
has "the window is set in env (a shell's CLAUDE_CODE_AUTO_COMPACT_WINDOW would beat the key)" '"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "400000"' "$S"
has "the guard is the Stop hook" "coord-context-guard.sh" "$S"

# =============================================================================
section "drone context guard: a soft limit through the real Stop hook"
mkdir -p "$HOME/.claude/skills/hivemind"; ln -sf "$SK/hive" "$HOME/.claude/skills/hivemind/hive"
mkdrone g1 wG:p1 idle "test-sid-$$-g1"
GD="$HIVE_DIR/drones/g1"; GT="$T/g1.jsonl"
dstop() {  # dstop [stop_hook_active] — one end of g1's turn through drone-ping.sh, as Claude Code runs it
  printf '{"session_id":"g1","transcript_path":"%s","stop_hook_active":%s}' "$GT" "${1:-false}" \
    | HIVE_DRONE=g1 run_hook drone-ping done
}
ctxlim() { python3 -c "import json,sys; print(json.load(open(sys.argv[1])).get('ctx_limit',''))" "$GD/meta.json"; }
clear_coord
usage_line false 2 590000 1000 > "$GT"
eq "under the limit (600k): the turn ends" "" "$(dstop)"
eq "with the usual letter" "$NOREP" "$(coord_subjects)"
clear_coord
usage_line true 2 900000 0 >> "$GT"
eq "a subagent's context is not the drone's" "" "$(dstop)"
clear_coord
usage_line false 2 610000 2000 >> "$GT"
O=$(dstop)
has "over the limit: the end of the turn is held" '"decision": "block"' "$O"
has "the reason names the limit and the size" "Context limit 600k: this session's context is ~612k" "$O"
has "and asks for a BLOCKED report with a handoff" "STATUS: BLOCKED" "$O"
has "written to the drone's report.md" "$GD/report.md" "$O"
eq "no letter for the held stop: the turn goes on" 0 "$(coord_letters)"
eq "the stop that ends the held turn is not held again" "" "$(dstop true)"
eq "a drone that wrote no handoff yet: its letter names the limit" \
  "context limit 600k (context ~612k): no handoff report yet" "$(coord_subjects)"
eq "and it is loud (not the quiet 'no report' kind)" 1 "$("$HIVE" _loud)"
clear_coord
printf 'STATUS: BLOCKED\n## Issues\ncontext limit 600k\n## Handoff\nleft: all\n' > "$GD/report.md"
eq "one warning per limit: the next stop passes" "" "$(dstop)"
eq "the handoff letter names the limit" "context limit 600k (context ~612k): handoff (report: BLOCKED)" "$(coord_subjects)"
clear_coord
dstop >/dev/null
eq "and only once" "finished a turn (report: BLOCKED)" "$(coord_subjects)"
clear_coord
run "$HIVE" ctx g1
eq "hive ctx shows the context and the limit" "ctx: g1 — context ~612k at its last turn end, limit 600k, warned at 600k" "$OUT"
run "$HIVE" ctx g1 allow 800k
eq "allow: done" 0 "$RC"
eq "the new limit is in meta.json" 800000 "$(ctxlim)"
eq "the handoff report is archived (the drone has not finished)" "0 1" \
  "$(ls "$GD"/report.md 2>/dev/null | wc -l | tr -d ' ') $(ls "$GD"/report-*.md | wc -l | tr -d ' ')"
has "the drone is told to go on" "agent prompt g1 Context limit: the coordinator lets you go on (new limit: 800k)" "$(cat "$FAKE_HERDR_LOG")"
usage_line false 2 700000 1000 >> "$GT"
eq "under the raised limit: the turn ends" "" "$(dstop)"
usage_line false 2 805000 1000 >> "$GT"
has "the raised limit warns again at its own value" "Context limit 800k" "$(dstop)"
run "$HIVE" ctx g1 allow
eq "allow without a value: the last context + 200k, rounded up to 100k" 1100000 "$(ctxlim)"
run "$HIVE" ctx g1 allow off
usage_line false 2 1500000 1000 >> "$GT"
eq "allow off: no limit" "" "$(dstop)"
run "$HIVE" ctx g1 allow lots
eq "a limit that is not a number is refused" 1 "$RC"
eq "and changes nothing" off "$(ctxlim)"
clear_coord

# A drone that reported its task before the turn ended is not held: its report stays, and the
# letter carries its status with the limit.
mkdrone g3 wG:p3 idle "test-sid-$$-g3"
G3="$HIVE_DIR/drones/g3"; touch -d '-1 minute' "$G3/brief.md"
printf 'STATUS: DONE\n## Result\nall of it\n' > "$G3/report.md"
usage_line false 2 638000 2000 > "$T/g3.jsonl"
O=$(printf '{"session_id":"g3","transcript_path":"%s"}' "$T/g3.jsonl" | HIVE_DRONE=g3 run_hook drone-ping done)
eq "a drone that already reported is not held" "" "$O"
eq "its report stays" "STATUS: DONE" "$(head -1 "$G3/report.md")"
eq "its letter names the limit next to the status" \
  "finished a turn (report: DONE), context limit 600k (context ~640k)" "$(coord_subjects)"
clear_coord

# 'allow' answers the warning: the final report of a drone held without a handoff is no handoff.
mkdrone g4 wG:p4 idle "test-sid-$$-g4"
G4="$HIVE_DIR/drones/g4"; G4T="$T/g4.jsonl"
g4stop() { printf '{"session_id":"g4","transcript_path":"%s","stop_hook_active":%s}' "$G4T" "${1:-false}" \
             | HIVE_DRONE=g4 run_hook drone-ping done; }
usage_line false 2 610000 2000 > "$G4T"
has "g4 is held" '"decision": "block"' "$(g4stop)"
g4stop true >/dev/null
eq "and stops without a handoff" "context limit 600k (context ~612k): no handoff report yet" "$(coord_subjects)"
clear_coord
run "$HIVE" ctx g4 allow 800k
printf 'STATUS: DONE\n' > "$G4/report.md"
usage_line false 2 700000 1000 >> "$G4T"
g4stop >/dev/null
eq "after allow, its final letter is a plain DONE, not a handoff" "finished a turn (report: DONE)" "$(coord_subjects)"
run "$HIVE" ctx g4 allow 900k
eq "allow on a drone that was not stopped at its limit keeps its report" "STATUS: DONE" "$(head -1 "$G4/report.md")"
has "and says so" "it was not stopped at its limit" "$OUT"
clear_coord

mkdrone g2 wG:p2 working "test-sid-$$-g2"
G2="$HIVE_DIR/drones/g2"
echo '{"tokens":700000,"limit":600000,"warned_at":600000,"pending":false}' > "$G2/.ctx-guard"
brief "# Big analysis" "Rules: repo" "Context: large" "" "Read everything."
turn_over g2; run "$HIVE" task g2 "$T/brief.md"
eq "'Context: large' is recorded as no limit" off \
  "$(python3 -c "import json,sys; print(json.load(open(sys.argv[1]))['ctx_limit'])" "$G2/meta.json")"
eq "a new task starts the guard afresh" "" "$(ls "$G2/.ctx-guard" 2>/dev/null)"
brief "# Bigger" "Rules: repo" "- Context: 900k"
turn_over g2; run "$HIVE" task g2 "$T/brief.md"
eq "'Context: 900k' sets that limit" 900000 \
  "$(python3 -c "import json,sys; print(json.load(open(sys.argv[1]))['ctx_limit'])" "$G2/meta.json")"
brief "# Next" "Rules: repo" "Context: we moved the API last week."
turn_over g2; run "$HIVE" task g2 "$T/brief.md"
eq "a prose 'Context:' line is no header; a task without one has the default limit" "" \
  "$(python3 -c "import json,sys; print(json.load(open(sys.argv[1]))['ctx_limit'])" "$G2/meta.json")"
G3T="$T/g2.jsonl"; usage_line false 2 450000 1000 > "$G3T"
O=$(printf '{"session_id":"g2","transcript_path":"%s"}' "$G3T" | HIVE_DRONE=g2 HIVE_DRONE_WARN_TOKENS=400000 run_hook drone-ping done)
has "HIVE_DRONE_WARN_TOKENS sets the default limit" "Context limit 400k" "$O"
clear_coord

printf '\n%d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" = 0 ]
