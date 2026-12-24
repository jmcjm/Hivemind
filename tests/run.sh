#!/usr/bin/env bash
# tests/run.sh — hermetic tests for hive's coordinator mail path.
# A fake herdr (tests/fake-herdr/herdr) records every call, so no herdr server is needed.
# Usage: tests/run.sh [test-function...]   (default: every t_* function)
# HIVE_SKILL_DIR names the skill directory under test, a stage of 'hive install --stage <dir>': its
# 'hive' and the hook shims next to it, which find their sibling 'hive' through their own path.
set -uo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/.." && pwd)"
. "$ROOT/tests/lib/env.sh"
. "$ROOT/tests/lib/parallel.sh"
SKILL="$(hive_skill_dir "$ROOT")" || exit 2
HIVE="$SKILL/hive"
# What a coordinator without a listener is told: nothing to arm by hand.
ARM="it arms itself through the coordinator's hooks"

# --- harness ---------------------------------------------------------------

setup() {
  T=$(mktemp -d)
  # Whatever an earlier test exported goes; every command runs with a throwaway HOME.
  hive_env_clean
  export HOME="$T/home"
  mkdir -p "$HOME"
  export HIVE_DIR="$T/hive" FAKE_HERDR_LOG="$T/herdr.log"
  export PATH="$ROOT/tests/fake-herdr:$ORIG_PATH"
  unset HIVE_DRONE HIVE_FRONT HERDR_PANE_ID KIND FAKE_HERDR_DOWN FAKE_NO_CURRENT_PANE FAKE_WORKSPACE_CREATE_FAIL FAKE_TAB_CREATE_FAIL FAKE_AGENT_START_FAIL FAKE_AGENT_START_BUSY FAKE_WORKSPACE_PANES FAKE_WORKSPACE_TABS FAKE_TAB_PANES FAKE_WORKSPACE_GET_FAIL FAKE_DEAD_PANES FAKE_PANE_TABS HIVE_DRONE_LAYOUT FAKE_AGENT_STATUS FAKE_SESSION_ID FAKE_TOAST_SHOWN FAKE_NOTIFY_FAIL \
        HIVE_UNWATCHED_GRACE HIVE_MAIL_REMIND HIVE_MAIL_OVERDUE HIVE_MAIL_OVERDUE_BUSY \
        HIVE_SWEEP_RENOTIFY HIVE_WATCH_ALL HIVE_WATCH_COALESCE_MAX CLAUDE_CONFIG_DIR
  # The watcher prints what each one-second pass found, without waiting for a burst to settle:
  # the tests below read one letter at a time. Coalescing has its own test.
  export HIVE_WATCH_COALESCE=0
  # The sweep warns about a full disk; the machine running the tests may well have one.
  export HIVE_DISK_WARN_PCT=100
  unset HIVE_CLEAN_TIMER HIVE_CLEAN_REPORT_DAYS HIVE_CLEAN_TMP_DAYS HIVE_DISK_PATH HIVE_DISK_WARN_EVERY
  export HIVE_CLEAN_WORKTREES="$T/worktrees"
  mkdir -p "$HIVE_DIR"
  : > "$FAKE_HERDR_LOG"
  echo "w1:p1" > "$HIVE_DIR/coord.pane"
  WATCH_PIDS=()
  TEST_OK=1
}

teardown() {
  local p
  for p in "${WATCH_PIDS[@]}"; do kill "$p" 2>/dev/null; wait "$p" 2>/dev/null; done
  rm -rf "$T"
}

start_watch() {  # start_watch <outfile> — hive watch in the background, given time to start
  "$HIVE" watch > "$1" 2>&1 &
  WATCH_PIDS+=($!)
  sleep 1.5
}

send_coord() {  # send_coord <from> <kind> <subject> [body]
  HIVE_DRONE="$1" KIND="$2" "$HIVE" send coord "$3" --body "${4:-}" >/dev/null
}

letters() { find "$HIVE_DIR/mail/coord" -maxdepth 1 -name '*.json' 2>/dev/null | wc -l | tr -d ' '; }

# Every way hive can reach the human: a herdr toast or the desktop notifier (both faked).
alerts() { grep -cE '^(notification show|notify-send|osascript) ' "$FAKE_HERDR_LOG"; }

# The coordinator registered an hour ago and its last watcher stopped ten minutes ago: nobody
# has listened for longer than the grace period.
coord_gone() {
  touch -d '-1 hour' "$HIVE_DIR/coord.pane"
  touch -d '-10 minutes' "$HIVE_DIR/.watch-coord.last"
}

mail_aged() {  # mail_aged <touch -d offset> — one unread coord letter of that age
  send_coord kafka done "finished"
  touch -d "$1" "$HIVE_DIR"/mail/coord/*.json
}

# A PATH on which the named tools do not exist, the stand-ins included: every directory of the
# test PATH mirrored as symlinks, minus those names. For a machine without notify-send.
path_without() {  # path_without <tool>...
  local -a skip=()
  local tool d mirror out=""
  for tool in "$@"; do skip+=(! -name "$tool"); done
  while IFS= read -r -d : d; do
    [ -d "$d" ] || continue
    mirror=$(mktemp -d "$T/path.XXXXXX")
    find "$d/" -mindepth 1 -maxdepth 1 "${skip[@]}" -exec ln -s -t "$mirror" {} +
    out="$out${out:+:}$mirror"
  done <<<"$PATH:"
  printf '%s\n' "$out"
}

fail()                { echo "    FAIL: $*"; TEST_OK=0; }
assert_contains()     { grep -qF -- "$2" "$1" || fail "$(basename "$1") lacks: $2"; }
assert_not_contains() { ! grep -qF -- "$2" "$1" || fail "$(basename "$1") has: $2"; }
assert_count()        { local n; n=$(grep -cF -- "$2" "$1"); [ "$n" = "$3" ] || fail "$(basename "$1"): '$2' x$n, expected x$3"; }

run() {  # run <test-function>
  setup
  "$1"
  if [ "$TEST_OK" = 1 ]; then echo "ok   $1"; else echo "FAIL $1"; fi
  teardown
  [ "$TEST_OK" = 1 ]
}

# --- hive watch ------------------------------------------------------------

t_watch_prints_pointer_not_body() {
  start_watch "$T/out"
  send_coord kafka done "finished a turn (report: DONE)" "SECRET-BODY"
  sleep 2
  assert_contains "$T/out" "HIVE-MAIL kafka [finished] finished a turn (report: DONE)"
  assert_not_contains "$T/out" "SECRET-BODY"
}

t_watch_burst_is_one_line_and_inbox_consumes() {
  export HIVE_WATCH_COALESCE=2
  start_watch "$T/out"
  local i; for i in 1 2 3 4 5; do send_coord "d$i" decision "question $i"; done
  sleep 4
  assert_count "$T/out" "HIVE-MAIL" 1
  assert_contains "$T/out" "HIVE-MAIL 5 letters: d1 [DECISION] question 1 | d2 [DECISION] question 2 |"
  assert_contains "$T/out" "d3 [DECISION] question 3"
  "$HIVE" inbox > "$T/inbox"
  assert_count "$T/inbox" "question" 5
  [ "$(letters)" = 0 ] || fail "inbox left $(letters) letter(s)"
  sleep 2
  assert_count "$T/out" "HIVE-MAIL" 1
}

t_watch_turn_without_report_is_quiet() {
  start_watch "$T/out"
  send_coord kafka done "finished a turn (report: no report)"
  sleep 2
  assert_not_contains "$T/out" "HIVE-MAIL"
  [ "$(letters)" = 1 ] || fail "the quiet letter is not in the mailbox"
  "$HIVE" inbox > "$T/inbox"
  assert_contains "$T/inbox" "finished a turn (report: no report)"
}

t_watch_backlog_is_one_line() {
  local i; for i in 1 2 3; do send_coord "d$i" msg "old $i"; done
  start_watch "$T/out"
  assert_contains "$T/out" "HIVE-MAIL backlog: 3 unread — run hive inbox"
  assert_count "$T/out" "HIVE-MAIL" 1
}

t_watch_creates_mailbox() {
  rm -rf "$HIVE_DIR/mail"
  start_watch "$T/out"
  send_coord kafka msg "hello"
  sleep 2
  assert_contains "$T/out" "HIVE-MAIL kafka [message] hello"
}

t_watch_flattens_subject() {
  start_watch "$T/out"
  send_coord kafka msg "$(printf 'line one\nline two\tTAB %0300d' 0)"
  sleep 2
  assert_count "$T/out" "HIVE-MAIL" 1
  assert_contains "$T/out" "HIVE-MAIL kafka [message] line one line two TAB 000"
  local len; len=$(grep -F "HIVE-MAIL" "$T/out" | awk '{print length($0)}')
  [ "$len" -le 120 ] || fail "line is $len characters"
}

t_watch_takeover() {
  start_watch "$T/a"
  local a="${WATCH_PIDS[0]}"
  start_watch "$T/b"
  sleep 1.5
  assert_contains "$T/a" "HIVE-WATCH: taken over by another watcher — stopping"
  kill -0 "$a" 2>/dev/null && fail "first watcher still running"
  kill -0 "${WATCH_PIDS[1]}" 2>/dev/null || fail "second watcher died"
  "$HIVE" _watched || fail "the old watcher's exit took the new watcher's heartbeat with it"
}

t_watch_heartbeat_cleared_on_exit() {
  start_watch "$T/out"
  kill "${WATCH_PIDS[0]}"; wait "${WATCH_PIDS[0]}" 2>/dev/null
  "$HIVE" _watched && fail "_watched true right after the watcher was stopped"
  # ...and the stop is remembered, so a re-arm gap is not mistaken for a coordinator gone.
  local age; age=$(( $(date +%s) - $(stat -c %Y "$HIVE_DIR/.watch-coord.last" 2>/dev/null || echo 0) ))
  [ "$age" -lt 5 ] || fail "the stopped watcher left no fresh .watch-coord.last"
}

t_watch_heartbeat_refreshes() {
  start_watch "$T/out"
  sleep 10.5
  local age; age=$(( $(date +%s) - $(stat -c %Y "$HIVE_DIR/.watch-coord" 2>/dev/null || echo 0) ))
  [ "$age" -lt 5 ] || fail "heartbeat is $age s old after 12 s of watching"
}

t_watch_exits_when_reader_gone() {
  # A closed reader reaches the watcher as SIGPIPE, or as a failed write (EPIPE) when a parent
  # handed SIGPIPE down ignored — both must end it.
  local mode w i
  for mode in default ignored; do
    mkfifo "$T/fifo-$mode"
    exec 7<>"$T/fifo-$mode"             # read end that never blocks the watcher's open
    ( [ "$mode" = ignored ] && trap '' PIPE
      exec timeout 20 "$HIVE" watch > "$T/fifo-$mode" 2>/dev/null 7>&- ) &
    w=$!; WATCH_PIDS+=("$w")
    sleep 1.5
    exec 7>&-                           # the reader goes away, like a killed hook
    send_coord kafka msg "nobody reads this ($mode)"
    for i in 1 2 3 4 5 6 7 8 9 10; do kill -0 "$w" 2>/dev/null || break; sleep 0.5; done
    kill -0 "$w" 2>/dev/null && fail "SIGPIPE $mode: watcher still running with nobody reading its output"
    "$HIVE" _watched && fail "SIGPIPE $mode: the orphaned watcher left a live heartbeat"
  done
}

t_watch_exits_when_parent_gone() {
  bash -c '"$0" watch > "$1" 2>&1 & echo $! > "$2"; sleep 1.5' "$HIVE" "$T/out" "$T/wpid"
  local w; w=$(cat "$T/wpid"); WATCH_PIDS+=("$w")
  local i; for i in 1 2 3 4 5 6; do kill -0 "$w" 2>/dev/null || break; sleep 0.5; done
  kill -0 "$w" 2>/dev/null && fail "watcher outlived the process that started it"
  "$HIVE" _watched && fail "the orphaned watcher left a live heartbeat"
}

t_watch_heartbeat() {
  "$HIVE" _watched && fail "_watched true before any watcher ran"
  start_watch "$T/out"
  "$HIVE" _watched || fail "_watched false with a live watcher"
  kill "${WATCH_PIDS[0]}"; wait "${WATCH_PIDS[0]}" 2>/dev/null
  touch -d '-40 seconds' "$HIVE_DIR/.watch-coord"
  "$HIVE" _watched && fail "_watched true with a 40 s old heartbeat"
}

t_watch_reminds_coordinator_of_unread_mail() {
  # Mail heard but never taken with hive inbox: the watcher reminds the coordinator itself,
  # and the human hears nothing of it.
  mail_aged '-20 minutes'
  HIVE_MAIL_REMIND=5 start_watch "$T/out"
  sleep 10
  assert_contains "$T/out" "HIVE-MAIL backlog: 1 unread — run hive inbox"
  assert_contains "$T/out" "HIVE-MAIL reminder: 1 unread, oldest 20 min — run hive inbox"
  [ "$(alerts)" = 0 ] || fail "the human was alerted"
}

t_watch_no_reminder_for_fresh_mail() {
  # The reminder is for mail left unread, not for a letter that has just arrived.
  HIVE_MAIL_REMIND=8 start_watch "$T/out"
  sleep 5
  send_coord kafka done "finished"
  sleep 6.5                                             # past the first heartbeat (~10 s)
  assert_contains "$T/out" "HIVE-MAIL kafka [finished] finished"
  assert_not_contains "$T/out" "HIVE-MAIL reminder"
}

t_watch_reminds_once_per_period() {
  # Unread mail comes up once per HIVE_MAIL_REMIND, not at every heartbeat (~10, ~20, ~30 s).
  mail_aged '-20 minutes'
  HIVE_MAIL_REMIND=15 start_watch "$T/out"
  sleep 12
  assert_count "$T/out" "HIVE-MAIL reminder" 0          # first heartbeat: the period has not passed
  sleep 11.5
  assert_count "$T/out" "HIVE-MAIL reminder" 1          # second heartbeat
  sleep 10
  assert_count "$T/out" "HIVE-MAIL reminder" 1          # third: 10 s into the next period
}

t_watch_bad_remind_falls_back_to_default() {
  HIVE_MAIL_REMIND=10m start_watch "$T/out"
  assert_contains "$T/out" "HIVE_MAIL_REMIND='10m' is not a whole number of seconds — using 600"
}

t_watch_arming_ends_the_unwatched_incident() {
  # A watcher armed after an alert ends that incident: the next time nobody listens, the alert
  # does not wait out the old rate limit.
  coord_gone
  send_coord kafka done "first"                         # alerts and leaves the rate-limit marker
  start_watch "$T/out"
  kill "${WATCH_PIDS[0]}"; wait "${WATCH_PIDS[0]}" 2>/dev/null
  touch -d '-10 minutes' "$HIVE_DIR/.watch-coord.last"
  send_coord sql done "second"
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail: no coordinator is listening" 2
}

t_watch_refused_for_drone() {
  HIVE_DRONE=kafka timeout 5 "$HIVE" watch > "$T/out" 2>&1 && fail "drone was allowed to run hive watch"
  assert_contains "$T/out" "coordinator's mail watcher"
  [ -f "$HIVE_DIR/.watch-coord.pid" ] && fail "drone attempt wrote the owner file"
}

# --- delivery to coord -------------------------------------------------------

t_send_watched_touches_nothing() {
  start_watch "$T/out"
  send_coord kafka done "finished"
  assert_not_contains "$FAKE_HERDR_LOG" "agent prompt"
  [ "$(alerts)" = 0 ] || fail "the human was alerted while a watcher listens"
  [ "$(letters)" = 1 ] || fail "expected 1 letter, found $(letters)"
}

t_send_unwatched_notifies_once_never_prompts() {
  coord_gone
  send_coord kafka done "first"
  send_coord sql decision "second"
  assert_not_contains "$FAKE_HERDR_LOG" "agent prompt"
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail: no coordinator is listening" 1
  assert_contains "$FAKE_HERDR_LOG" "In the coordinator session run: hive coord"
  [ "$(alerts)" = 1 ] || fail "$(alerts) pings for one alert"
  [ "$(letters)" = 2 ] || fail "expected 2 letters, found $(letters)"
}

t_send_in_rearm_gap_is_silent() {
  # The watcher ended a moment ago and the next hook is re-arming it — a letter landing in
  # that gap is no reason to ping the human.
  touch -d '-1 hour' "$HIVE_DIR/coord.pane"
  start_watch "$T/out"
  kill "${WATCH_PIDS[0]}"; wait "${WATCH_PIDS[0]}" 2>/dev/null
  send_coord kafka done "finished"
  [ "$(alerts)" = 0 ] || fail "the human was alerted during a re-arm gap"
  [ "$(letters)" = 1 ] || fail "letter not delivered"
}

t_send_new_coordinator_gets_grace() {
  # hive coord ran a moment ago (setup) and no watcher is armed yet: time to arm one first.
  send_coord kafka done "finished"
  [ "$(alerts)" = 0 ] || fail "the human was alerted before the coordinator could arm its watcher"
}

t_send_grace_is_configurable() {
  touch -d '-1 hour' "$HIVE_DIR/coord.pane"
  touch -d '-2 minutes' "$HIVE_DIR/.watch-coord.last"
  send_coord kafka done "first"
  [ "$(alerts)" = 0 ] || fail "alerted 2 min into the default 5 min grace"
  HIVE_UNWATCHED_GRACE=60 send_coord sql done "second"
  assert_count "$FAKE_HERDR_LOG" "notify-send" 1
}

t_alert_goes_to_the_desktop_whatever_herdr_says() {
  # herdr answers "shown" once a client has the notification, whether or not that client displays
  # it — so while a desktop notifier exists, herdr is not asked at all.
  coord_gone
  send_coord kafka done "finished"                        # the fake herdr would answer "shown"
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail: no coordinator is listening" 1
  assert_not_contains "$FAKE_HERDR_LOG" "notification show"
}

t_alert_desktop_failure_is_not_covered_by_herdr() {
  # notify-send is there and fails (no session bus), and there is no osascript: the alert did not
  # go out, and herdr's "shown" does not pass for it.
  coord_gone
  PATH="$(path_without osascript)" FAKE_NOTIFY_FAIL=1 send_coord kafka done "first"
  [ ! -e "$HIVE_DIR/.stranded-notice" ] || fail "a failed alert left its rate-limit marker"
  assert_not_contains "$FAKE_HERDR_LOG" "notification show"
  send_coord sql done "second"                            # the notifier works again: no rate limit in the way
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail: no coordinator is listening" 2
  [ -e "$HIVE_DIR/.stranded-notice" ] || fail "a delivered alert left no rate-limit marker"
}

t_alert_falls_through_to_osascript_when_notify_send_fails() {
  # A notify-send with no notification service behind it (libnotify from a package manager on
  # macOS) must not keep the alert from the notifier that works.
  coord_gone
  FAKE_NOTIFY_FAIL=1 send_coord kafka done "finished"
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail: no coordinator is listening" 1
  assert_count "$FAKE_HERDR_LOG" "osascript -e on run argv" 1
  assert_not_contains "$FAKE_HERDR_LOG" "notification show"
  [ -e "$HIVE_DIR/.stranded-notice" ] || fail "osascript took the alert, yet no rate-limit marker"
}

t_alert_uses_osascript_without_notify_send() {
  coord_gone
  PATH="$(path_without notify-send)" send_coord kafka done "finished"
  assert_count "$FAKE_HERDR_LOG" "osascript -e on run argv -e display notification (item 2 of argv) with title (item 1 of argv) -e end run Swarm mail: no coordinator is listening 1 letter(s) waiting." 1
  [ "$(alerts)" = 1 ] || fail "$(alerts) pings for one alert"
}

t_alert_uses_herdr_without_a_desktop_notifier() {
  # No notify-send and no osascript: a herdr toast is all there is, and its "shown" has to do.
  coord_gone
  PATH="$(path_without notify-send osascript)" send_coord kafka done "finished"
  assert_count "$FAKE_HERDR_LOG" "notification show Swarm mail: no coordinator is listening" 1
  [ -e "$HIVE_DIR/.stranded-notice" ] || fail "herdr took the alert, yet no rate-limit marker"
}

t_alert_nobody_saw_leaves_no_marker() {
  # No desktop notifier and herdr shows nothing (no client attached): nothing reached the human,
  # so nothing may hold the next attempt back.
  coord_gone
  PATH="$(path_without notify-send osascript)" FAKE_TOAST_SHOWN=0 send_coord kafka done "first"
  [ ! -e "$HIVE_DIR/.stranded-notice" ] || fail "an alert nobody saw left its rate-limit marker"
  send_coord sql done "second"
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail: no coordinator is listening" 1
  [ -e "$HIVE_DIR/.stranded-notice" ] || fail "a delivered alert left no rate-limit marker"
}

t_send_bad_grace_falls_back_to_default() {
  # "5m" is not a number of seconds: left as typed it fails the comparison and the alert never fires.
  coord_gone
  HIVE_UNWATCHED_GRACE=5m send_coord kafka done "finished" 2> "$T/err"
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail: no coordinator is listening" 1
  assert_contains "$T/err" "HIVE_UNWATCHED_GRACE='5m' is not a whole number of seconds — using 300"
}

t_send_unwatched_herdr_down() {
  export FAKE_HERDR_DOWN=1
  send_coord kafka done "finished" || fail "send exited non-zero"
  [ "$(letters)" = 1 ] || fail "letter not delivered"
}

t_drone_wakeup_unchanged() {
  mkdir -p "$HIVE_DIR/drones/kafka"
  echo '{"name":"kafka","workspace_id":"w2","pane_id":"w2:p1"}' > "$HIVE_DIR/drones/kafka/meta.json"
  "$HIVE" send kafka "hello" --body "x" >/dev/null
  assert_contains "$FAKE_HERDR_LOG" "agent prompt w2:p1 HIVE-MAIL: new mail. Run: hive inbox"
}

t_adopted_drone_not_woken() {
  mkdir -p "$HIVE_DIR/drones/kafka"
  echo '{"name":"kafka","workspace_id":"w2","pane_id":"w2:p1","adopted":true}' > "$HIVE_DIR/drones/kafka/meta.json"
  "$HIVE" send kafka "hello" --body "x" >/dev/null
  assert_not_contains "$FAKE_HERDR_LOG" "agent prompt"
}

t_sweep_notifies_when_unwatched() {
  send_coord kafka done "finished"
  rm -f "$HIVE_DIR/.stranded-notice"; : > "$FAKE_HERDR_LOG"
  touch -d '-1 hour' "$HIVE_DIR/coord.pane"
  touch -d '-10 minutes' "$HIVE_DIR/.watch-coord"         # a watcher killed before its trap ran
  "$HIVE" sweep > "$T/out"
  assert_count "$FAKE_HERDR_LOG" "notify-send" 1
  assert_not_contains "$FAKE_HERDR_LOG" "agent prompt"
  assert_contains "$T/out" "sweep: unwatched-mail alert (1 letters) via notify-send"
}

# Without a reachable herdr server every drone would read as dead and every letter as unheard: the
# sweep stays silent instead of mailing about all of them (the disk check still runs first).
t_sweep_silent_when_herdr_unreachable() {
  send_coord kafka msg "a question"
  coord_gone
  mkdir -p "$HIVE_DIR/drones/kafka"
  echo '{"name":"kafka","pane_id":"w9:p9","session_id":"s"}' > "$HIVE_DIR/drones/kafka/meta.json"
  echo "# brief" > "$HIVE_DIR/drones/kafka/brief.md"
  : > "$FAKE_HERDR_LOG"
  FAKE_HERDR_DOWN=1 "$HIVE" sweep > "$T/out" 2>&1 || fail "sweep failed: $(cat "$T/out")"
  [ ! -s "$T/out" ] || fail "sweep said: $(cat "$T/out")"
  [ "$(alerts)" = 0 ] || fail "an alert went out without herdr"
  [ "$(letters)" = 1 ] || fail "the sweep mailed the coordinator without herdr"
  ls -A "$HIVE_DIR/drones/kafka" | grep -q '^\.sweep-' && fail "a sweep verdict was recorded without herdr"
}

t_sweep_names_a_herdr_toast_for_what_it_is() {
  # No desktop notifier: the alert is a herdr toast, and "shown" is all herdr says — also for a
  # toast its client drops. The journal must not read as if somebody had seen it.
  coord_gone
  mail_aged '-10 minutes'
  rm -f "$HIVE_DIR/.stranded-notice"
  PATH="$(path_without notify-send osascript)" "$HIVE" sweep > "$T/out"
  assert_contains "$T/out" 'sweep: unwatched-mail alert (1 letters) via herdr toast (herdr says shown; nothing is displayed when [ui.toast] delivery is "off")'
}

t_sweep_rate_limited_unwatched_alert_prints_nothing() {
  # An alert went out a moment ago: this sweep sends nothing, and says nothing either — a line
  # here would read as a second alert.
  coord_gone
  mail_aged '-10 minutes'                                 # alerts through the send path, marker left
  : > "$FAKE_HERDR_LOG"
  "$HIVE" sweep > "$T/out"
  [ "$(alerts)" = 0 ] || fail "alerted again inside the rate limit"
  [ ! -s "$T/out" ] || fail "the sweep reported an alert it did not send: $(cat "$T/out")"
}

t_sweep_reports_alert_nobody_saw() {
  # The notifier fails, as in a unit with no session bus: the journal says so, and no marker
  # holds the next sweep back.
  coord_gone
  mail_aged '-10 minutes'
  rm -f "$HIVE_DIR/.stranded-notice"
  PATH="$(path_without osascript)" FAKE_NOTIFY_FAIL=1 "$HIVE" sweep > "$T/out"
  assert_contains "$T/out" "sweep: unwatched-mail alert NOT delivered (1 letters)"
  [ ! -e "$HIVE_DIR/.stranded-notice" ] || fail "an alert nobody saw left its rate-limit marker"
}

t_sweep_quiet_within_grace() {
  send_coord kafka done "finished"
  touch -d '-1 hour' "$HIVE_DIR/coord.pane"
  touch -d '-2 minutes' "$HIVE_DIR/.watch-coord"
  rm -f "$HIVE_DIR/.stranded-notice"; : > "$FAKE_HERDR_LOG"
  "$HIVE" sweep >/dev/null
  assert_contains "$FAKE_HERDR_LOG" "workspace list"
  [ "$(alerts)" = 0 ] || fail "the human was alerted 2 min after the watcher stopped"
}

t_sweep_overdue_quiet_while_coordinator_works() {
  mail_aged '-40 minutes'
  touch "$HIVE_DIR/.watch-coord"
  : > "$FAKE_HERDR_LOG"
  FAKE_AGENT_STATUS=working "$HIVE" sweep >/dev/null
  assert_contains "$FAKE_HERDR_LOG" "pane get w1:p1"
  [ "$(alerts)" = 0 ] || fail "the human was alerted about a coordinator mid-turn"
}

t_sweep_overdue_alerts_when_coordinator_works_too_long() {
  # 'working' for hours over waiting mail is a stuck pane, not a turn in progress.
  mail_aged '-3 hours'
  touch "$HIVE_DIR/.watch-coord"
  : > "$FAKE_HERDR_LOG"
  FAKE_AGENT_STATUS=working "$HIVE" sweep >/dev/null
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail unread for 180 min" 1
}

t_sweep_overdue_busy_limit_is_configurable() {
  mail_aged '-40 minutes'
  touch "$HIVE_DIR/.watch-coord"
  : > "$FAKE_HERDR_LOG"
  HIVE_MAIL_OVERDUE_BUSY=3600 FAKE_AGENT_STATUS=working "$HIVE" sweep >/dev/null
  [ "$(alerts)" = 0 ] || fail "alerted 40 min into a 60 min limit"
  HIVE_MAIL_OVERDUE_BUSY=1800 FAKE_AGENT_STATUS=working "$HIVE" sweep >/dev/null
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail unread for 40 min" 1
}

t_sweep_overdue_alerts_when_coordinator_stuck() {
  # A watcher printed the letters, yet the coordinator sits on a dialog: only the human can help.
  mail_aged '-40 minutes'
  touch "$HIVE_DIR/.watch-coord"
  : > "$FAKE_HERDR_LOG"
  FAKE_AGENT_STATUS=blocked "$HIVE" sweep > "$T/out"
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail unread for 40 min" 1
  assert_contains "$T/out" "sweep: overdue mail reminder (1 letters, 40 min old) via notify-send"
}

t_sweep_overdue_waits_for_threshold() {
  mail_aged '-20 minutes'
  touch "$HIVE_DIR/.watch-coord"
  : > "$FAKE_HERDR_LOG"
  FAKE_AGENT_STATUS=idle "$HIVE" sweep >/dev/null
  [ "$(alerts)" = 0 ] || fail "alerted about 20 min old mail (threshold 30 min)"
}

t_sweep_overdue_reminder_nobody_saw() {
  mail_aged '-40 minutes'
  touch "$HIVE_DIR/.watch-coord"
  PATH="$(path_without osascript)" FAKE_NOTIFY_FAIL=1 FAKE_AGENT_STATUS=blocked "$HIVE" sweep > "$T/out"
  assert_contains "$T/out" "sweep: overdue mail reminder NOT delivered (1 letters, 40 min old)"
  [ ! -e "$HIVE_DIR/.overdue-notice" ] || fail "a reminder nobody saw started the re-nag interval"
}

t_sweep_overdue_renags_once_per_interval() {
  mail_aged '-40 minutes'
  touch "$HIVE_DIR/.watch-coord"
  : > "$FAKE_HERDR_LOG"
  FAKE_AGENT_STATUS=blocked "$HIVE" sweep >/dev/null
  FAKE_AGENT_STATUS=blocked "$HIVE" sweep > "$T/second"
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail unread" 1
  [ ! -s "$T/second" ] || fail "the sweep reported a reminder it held back: $(cat "$T/second")"
  touch -d '-61 minutes' "$HIVE_DIR/.overdue-notice"      # HIVE_SWEEP_RENOTIFY (60 min) has passed
  FAKE_AGENT_STATUS=blocked "$HIVE" sweep >/dev/null
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail unread" 2
  "$HIVE" inbox >/dev/null                                # the mail is read: the next overdue letter is a new matter
  mail_aged '-40 minutes'
  FAKE_AGENT_STATUS=blocked "$HIVE" sweep >/dev/null
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail unread" 3
}

t_sweep_overdue_remote_coordinator() {
  # The coordinator lives on another machine and the ssh forward keeps failing: the letters wait
  # here, and no watcher or pane on this machine can vouch for them — the overdue alert goes out
  # whatever their state.
  echo "coordhost" > "$HIVE_DIR/coord.remote"
  mail_aged '-40 minutes'
  : > "$FAKE_HERDR_LOG"
  FAKE_AGENT_STATUS=working "$HIVE" sweep > "$T/out"
  assert_contains "$FAKE_HERDR_LOG" "ssh -o BatchMode=yes -o ConnectTimeout=5 coordhost"
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail unread for 40 min" 1
  [ "$(letters)" = 1 ] || fail "a letter whose forward failed left the mailbox"
}

t_sweep_bad_overdue_falls_back_to_default() {
  mail_aged '-40 minutes'
  touch "$HIVE_DIR/.watch-coord"
  : > "$FAKE_HERDR_LOG"
  HIVE_MAIL_OVERDUE=30m FAKE_AGENT_STATUS=blocked "$HIVE" sweep >/dev/null 2>&1
  assert_count "$FAKE_HERDR_LOG" "notify-send -a hive Swarm mail unread for 40 min" 1
}

t_sweep_overdue_left_to_the_unwatched_alert() {
  # The watcher stopped two minutes ago and the mail is overdue. Once its grace has passed the
  # unwatched-mail alert takes these letters; an overdue ping now would make it two for one event.
  mail_aged '-40 minutes'
  touch -d '-1 hour' "$HIVE_DIR/coord.pane"
  touch -d '-2 minutes' "$HIVE_DIR/.watch-coord.last"
  : > "$FAKE_HERDR_LOG"
  FAKE_AGENT_STATUS=idle "$HIVE" sweep >/dev/null
  [ "$(alerts)" = 0 ] || fail "overdue reminder sent ahead of the unwatched-mail alert"
}

t_sweep_unheard_mail_alerts_once() {
  # Nobody listens and the mail is overdue too: one alert, the one that names the cure.
  coord_gone
  mail_aged '-40 minutes'
  rm -f "$HIVE_DIR/.stranded-notice"; : > "$FAKE_HERDR_LOG"
  "$HIVE" sweep >/dev/null
  [ "$(alerts)" = 1 ] || fail "$(alerts) alerts for one event"
  assert_contains "$FAKE_HERDR_LOG" "no coordinator is listening"
}

t_sweep_quiet_when_watched() {
  send_coord kafka done "finished"
  rm -f "$HIVE_DIR/.stranded-notice"; : > "$FAKE_HERDR_LOG"
  touch "$HIVE_DIR/.watch-coord"
  "$HIVE" sweep >/dev/null
  assert_contains "$FAKE_HERDR_LOG" "workspace list"      # the sweep ran, it did not bail out early
  [ "$(alerts)" = 0 ] || fail "the human was alerted while a watcher listens"
  assert_not_contains "$FAKE_HERDR_LOG" "agent prompt"
}

# --- drones never reach the human ---------------------------------------------

t_drone_ping_reports_only_to_coordinator() {
  mkdir -p "$T/home/.claude/skills/hivemind"
  ln -s "$HIVE" "$T/home/.claude/skills/hivemind/hive"
  start_watch "$T/out"
  : > "$FAKE_HERDR_LOG"
  echo '{"message":"Claude needs your permission"}' \
    | HOME="$T/home" HIVE_DRONE=kafka run_hook drone-ping decision
  echo '{}' | HOME="$T/home" HIVE_DRONE=kafka run_hook drone-ping done
  sleep 2
  [ "$(letters)" = 2 ] || fail "expected 2 letters, found $(letters)"
  assert_contains "$T/out" "HIVE-MAIL kafka [DECISION] needs a decision"
  # A turn ended without a report is a quiet letter: in the mailbox, never a notification.
  assert_not_contains "$T/out" "finished a turn (report: no report)"
  [ "$(alerts)" = 0 ] || fail "a drone hook alerted the human while the coordinator listens"
}

t_spawn_drone_cannot_push() {
  mkdir -p "$T/home/work"
  hive_home spawn kafka --cwd "$T/home/work" > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "--disallowedTools PushNotification"
}

t_status_shows_watcher() {
  "$HIVE" status > "$T/off"
  assert_contains "$T/off" "watch: NOT LISTENING — $ARM"
  start_watch "$T/out"
  "$HIVE" status > "$T/on"
  assert_contains "$T/on" "watch: listening"
}

t_status_quiet_for_remote_coord() {
  echo "coordhost" > "$HIVE_DIR/coord.remote"
  "$HIVE" status > "$T/out"
  assert_contains "$T/out" "no drones"
  assert_not_contains "$T/out" "watch:"
}

t_coord_asks_for_no_monitor() {
  "$HIVE" coord > "$T/out"
  assert_contains "$T/out" "coord: the mail listener — $ARM"
  assert_not_contains "$T/out" "Monitor"
  [ "$(cat "$HIVE_DIR/coord.pane")" = "w1:p1" ] || fail "coord.pane not registered"
}

# --- Claude Code accounts ----------------------------------------------------
# hive runs against a throwaway HOME: account dirs (~/.claude-<name>) and ~/.claude.json live there.

hive_home() { HOME="$T/home" "$HIVE" "$@"; }

make_account() {  # make_account <name> [--no-onboarding] — a logged-in account under the test HOME
  local d="$T/home/.claude-$1"
  mkdir -p "$d"
  touch "$d/.credentials.json"
  if [ "${2:-}" = --no-onboarding ]; then echo '{}' > "$d/.claude.json"
  else echo '{"hasCompletedOnboarding": true}' > "$d/.claude.json"; fi
}

drone_meta_field() {  # drone_meta_field <drone> <key> — empty when the key is absent
  python3 -c "import json,sys; print(json.load(open(sys.argv[1])).get(sys.argv[2]) or '')" \
    "$HIVE_DIR/drones/$1/meta.json" "$2" 2>/dev/null
}

trusted() {  # trusted <config.json> <dir> — True when the dir is pre-trusted in that config
  python3 -c "import json,sys; print(json.load(open(sys.argv[1])).get('projects',{}).get(sys.argv[2],{}).get('hasTrustDialogAccepted'))" \
    "$1" "$2" 2>/dev/null
}

t_spawn_default_account_sets_no_config_dir() {
  mkdir -p "$T/home/work"; echo '{}' > "$T/home/.claude.json"
  # The caller's CLAUDE_CONFIG_DIR (a coordinator on another account) must not leak into the drone.
  CLAUDE_CONFIG_DIR="$T/elsewhere" hive_home spawn kafka --cwd "$T/home/work" > "$T/out" 2>&1 \
    || fail "spawn failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "tab create --workspace w1 --label kafka"
  assert_not_contains "$FAKE_HERDR_LOG" "CLAUDE_CONFIG_DIR"
  assert_contains "$T/out" "account=default"
  [ -z "$(drone_meta_field kafka account)" ] || fail "meta account: $(drone_meta_field kafka account)"
  [ "$(trusted "$T/home/.claude.json" "$T/home/work")" = True ] || fail "cwd not trusted in ~/.claude.json"
  [ ! -e "$T/elsewhere" ] || fail "the caller's CLAUDE_CONFIG_DIR was written to"
}

t_spawn_trust_never_creates_a_config() {
  # No ~/.claude.json: the account never ran, and a config holding nothing but a trust entry is
  # not hive's to put there. The spawn goes on; its bootstrap answers the dialog if one shows.
  mkdir -p "$T/home/work"
  hive_home spawn kafka --cwd "$T/home/work" > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  [ ! -e "$T/home/.claude.json" ] || fail "a config was created: $(cat "$T/home/.claude.json")"
}

t_spawn_trust_keeps_a_symlinked_config_a_link() {
  mkdir -p "$T/home/work" "$T/dotfiles"; echo '{"theme":"dark"}' > "$T/dotfiles/claude.json"
  ln -s "$T/dotfiles/claude.json" "$T/home/.claude.json"
  hive_home spawn kafka --cwd "$T/home/work" > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  [ -L "$T/home/.claude.json" ] || fail "the symlinked config was replaced by a regular file"
  [ "$(trusted "$T/dotfiles/claude.json" "$T/home/work")" = True ] || fail "cwd not trusted at the link's target"
  assert_contains "$T/dotfiles/claude.json" '"theme": "dark"'
}

t_spawn_named_account() {
  mkdir -p "$T/home/work"; make_account alt
  hive_home spawn kafka --cwd "$T/home/work" --account alt > "$T/out" 2>&1 \
    || fail "spawn failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "--env CLAUDE_CONFIG_DIR=$T/home/.claude-alt"
  assert_contains "$T/out" "account=alt"
  [ "$(drone_meta_field kafka account)" = alt ] || fail "meta account: $(drone_meta_field kafka account)"
  [ "$(trusted "$T/home/.claude-alt/.claude.json" "$T/home/work")" = True ] || fail "cwd not trusted in the account's config"
  [ ! -e "$T/home/.claude.json" ] || fail "the default account's config was written to"
}

t_spawn_hive_account_is_the_default() {
  mkdir -p "$T/home/work"; make_account alt
  HIVE_ACCOUNT=alt hive_home spawn kafka --cwd "$T/home/work" >/dev/null 2>&1 || fail "spawn kafka failed"
  HIVE_ACCOUNT=alt hive_home spawn sql --cwd "$T/home/work" --account "" >/dev/null 2>&1 || fail "spawn sql failed"
  [ "$(drone_meta_field kafka account)" = alt ] || fail "HIVE_ACCOUNT ignored"
  [ -z "$(drone_meta_field sql account)" ] || fail "--account \"\" did not override HIVE_ACCOUNT"
}

t_spawn_refuses_unready_account() {
  mkdir -p "$T/home/work" "$T/home/.claude-nologin"; make_account fresh --no-onboarding
  hive_home spawn kafka --cwd "$T/home/work" --account nologin > "$T/a" 2>&1 && fail "spawned on a logged-out account"
  hive_home spawn kafka --cwd "$T/home/work" --account fresh > "$T/b" 2>&1 && fail "spawned on an account without onboarding"
  hive_home spawn kafka --cwd "$T/home/work" --account missing > "$T/c" 2>&1 && fail "spawned on a missing account"
  assert_contains "$T/a" "is not logged in"
  assert_contains "$T/b" "never finished onboarding"
  assert_contains "$T/c" "no config dir"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace create"
  [ ! -e "$HIVE_DIR/drones/kafka" ] || fail "a drone directory was created"
}

t_revive_keeps_account() {
  mkdir -p "$T/home/work" "$HIVE_DIR/drones/kafka"; make_account alt; make_account other
  printf '{"name":"kafka","workspace_id":"w2","pane_id":"w2:p1","session_id":"s-1","cwd":"%s","account":"alt"}\n' \
    "$T/home/work" > "$HIVE_DIR/drones/kafka/meta.json"
  # HIVE_ACCOUNT picks the account of NEW drones; a revived one stays where its session lives.
  HIVE_ACCOUNT=other hive_home revive kafka > "$T/out" 2>&1 || fail "revive failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "workspace close w2"
  assert_contains "$FAKE_HERDR_LOG" "--env CLAUDE_CONFIG_DIR=$T/home/.claude-alt"
  assert_contains "$FAKE_HERDR_LOG" "--resume s-1"
  [ "$(drone_meta_field kafka account)" = alt ] || fail "meta account: $(drone_meta_field kafka account)"
}

t_spawn_and_revive_put_temp_files_on_disk() {
  spawn_home kafka > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  local tmp; tmp=$(drone_meta_field kafka tmp)
  case "$tmp" in "$HIVE_DIR/tmp/kafka."??????) ;; *) fail "spawn recorded no temp dir of its own: '$tmp'" ;; esac
  assert_contains "$FAKE_HERDR_LOG" "--env CLAUDE_CODE_TMPDIR=$tmp --env TMPDIR=$tmp"
  [ "$(stat -c %a "$tmp" 2>/dev/null)" = 700 ] || fail "spawn: $tmp is not a 0700 directory"
  [ -n "$tmp" ] && rm -rf "${tmp:?}"; : > "$FAKE_HERDR_LOG"
  HOME="$T/home" "$HIVE" revive kafka > "$T/out2" 2>&1 || fail "revive failed: $(cat "$T/out2")"
  [ "$(drone_meta_field kafka tmp)" = "$tmp" ] || fail "revive changed the temp dir: $(drone_meta_field kafka tmp)"
  assert_contains "$FAKE_HERDR_LOG" "--env CLAUDE_CODE_TMPDIR=$tmp --env TMPDIR=$tmp"
  [ "$(stat -c %a "$tmp" 2>/dev/null)" = 700 ] || fail "revive: $tmp is not a 0700 directory"
  # A drone spawned before meta.json carried the field gets its directory at the next revive.
  jq 'del(.tmp)' "$HIVE_DIR/drones/kafka/meta.json" > "$T/m" && mv "$T/m" "$HIVE_DIR/drones/kafka/meta.json"
  HOME="$T/home" "$HIVE" revive kafka > "$T/out3" 2>&1 || fail "legacy revive failed: $(cat "$T/out3")"
  tmp=$(drone_meta_field kafka tmp)
  [ -d "$tmp" ] && [ "${tmp#"$HIVE_DIR/tmp/kafka."}" != "$tmp" ] || fail "legacy revive recorded no temp dir: '$tmp'"
}

t_kill_and_prune_remove_the_temp_dir() {
  local n
  declare -A tmp
  for n in live gone corpse dead; do
    spawn_home "$n" > /dev/null 2>&1 || fail "spawn $n failed"
    tmp[$n]=$(drone_meta_field "$n" tmp)
    touch "${tmp[$n]}/scratch" || fail "spawn $n recorded no temp dir"
  done
  "$HIVE" kill live > /dev/null 2>&1 || fail "kill failed"
  [ ! -e "${tmp[live]}" ] || fail "kill left the temp dir"
  [ -d "$HIVE_DIR/drones/live" ] || fail "kill of a living drone removed its directory"
  "$HIVE" kill gone --purge > /dev/null 2>&1 || fail "kill --purge failed"
  [ ! -e "${tmp[gone]}" ] || fail "kill --purge left the temp dir"
  FAKE_DEAD_PANES="$(drone_meta_field corpse pane_id)" "$HIVE" kill corpse > "$T/out" 2>&1 \
    || fail "kill of a dead drone failed: $(cat "$T/out")"
  assert_contains "$T/out" "kill: corpse was already dead — archived to"
  [ ! -e "${tmp[corpse]}" ] || fail "kill of a dead drone left the temp dir"
  FAKE_DEAD_PANES="$(drone_meta_field dead pane_id)" "$HIVE" prune dead > "$T/out" 2>&1 \
    || fail "prune failed: $(cat "$T/out")"
  assert_contains "$T/out" "prune: removed 1 dead drone(s): dead"
  [ ! -e "${tmp[dead]}" ] || fail "prune left the temp dir"
}

t_kill_traversal_name_removes_nothing_of_another_drone() {
  spawn_home victim > /dev/null 2>&1 || fail "spawn victim"
  local tmp; tmp=$(drone_meta_field victim tmp)
  "$HIVE" kill ../drones/victim > /dev/null 2>&1
  [ -f "$HIVE_DIR/drones/victim/meta.json" ] || fail "kill ../drones/victim deleted drone victim's directory"
  [ -d "$tmp" ] || fail "kill ../drones/victim deleted drone victim's temp dir"
}

t_kill_traversal_name_keeps_the_tmp_root() {
  spawn_home aa > /dev/null 2>&1 || fail "spawn aa"
  local tmp; tmp=$(drone_meta_field aa tmp)
  "$HIVE" kill ../tmp > "$T/out" 2>&1 && fail "kill ../tmp succeeded"
  [ -d "$tmp" ] || fail "kill ../tmp wiped the temp dir of living drone aa"
  # A meta.json pointing outside one directory under tmp/ removes nothing either.
  local bad
  for bad in "$HIVE_DIR/tmp/" "$HIVE_DIR/tmp/../drones/aa" "$HIVE_DIR/drones/aa"; do
    spawn_home bb > /dev/null 2>&1 || fail "spawn bb"
    jq --arg t "$bad" '.tmp = $t' "$HIVE_DIR/drones/bb/meta.json" > "$T/m" && mv "$T/m" "$HIVE_DIR/drones/bb/meta.json"
    "$HIVE" kill bb --purge > /dev/null 2>&1
    [ -d "$tmp" ] && [ -f "$HIVE_DIR/drones/aa/meta.json" ] || fail "kill of a drone whose tmp is '$bad' removed drone aa's files"
  done
}

t_rename_then_reused_name_gets_its_own_temp_dir() {
  spawn_home old > /dev/null 2>&1 || fail "spawn old"
  local tmp; tmp=$(drone_meta_field old tmp)
  touch "$tmp/in-use" || fail "spawn old recorded no temp dir"
  # Its pane is gone (a crash, not a kill: the temp dir stays), so it may be renamed.
  FAKE_DEAD_PANES="$(drone_meta_field old pane_id)" "$HIVE" rename old newer > "$T/o1" 2>&1 || fail "rename: $(cat "$T/o1")"
  [ "$(drone_meta_field newer tmp)" = "$tmp" ] || fail "rename lost the temp dir: $(drone_meta_field newer tmp)"
  spawn_home old > "$T/o2" 2>&1 || fail "spawn second old: $(cat "$T/o2")"
  [ "$(drone_meta_field old tmp)" != "$tmp" ] || fail "the new 'old' shares the renamed drone's temp dir"
  "$HIVE" kill old --purge > /dev/null 2>&1
  [ -e "$tmp/in-use" ] || fail "killing the new 'old' wiped the temp dir the renamed drone 'newer' still records"
}

t_revive_move_needs_visible_session() {
  mkdir -p "$T/home/work" "$HIVE_DIR/drones/kafka"; make_account alt
  printf '{"name":"kafka","workspace_id":"w2","pane_id":"w2:p1","session_id":"s-1","cwd":"%s"}\n' \
    "$T/home/work" > "$HIVE_DIR/drones/kafka/meta.json"
  hive_home revive kafka --account alt > "$T/out" 2>&1 && fail "moved a drone whose session the account cannot see"
  assert_contains "$T/out" "does not see session s-1"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace close"
  mkdir -p "$T/home/.claude-alt/projects/-work"; touch "$T/home/.claude-alt/projects/-work/s-1.jsonl"
  hive_home revive kafka --account alt > "$T/out2" 2>&1 || fail "move refused with the session visible: $(cat "$T/out2")"
  assert_contains "$FAKE_HERDR_LOG" "--env CLAUDE_CONFIG_DIR=$T/home/.claude-alt"
  [ "$(drone_meta_field kafka account)" = alt ] || fail "meta account: $(drone_meta_field kafka account)"
}

t_adopt_records_account() {
  make_account alt
  FAKE_SESSION_ID=s-9 hive_home adopt kafka w5:p1 --account alt > "$T/out" 2>&1 || fail "adopt failed: $(cat "$T/out")"
  [ "$(drone_meta_field kafka account)" = alt ] || fail "meta account: $(drone_meta_field kafka account)"
  hive_home adopt sql w6:p1 --account missing > "$T/out2" 2>&1 && fail "adopted onto a missing account"
  assert_not_contains "$FAKE_HERDR_LOG" "agent rename w6:p1"
  [ ! -e "$HIVE_DIR/drones/sql" ] || fail "a drone directory was created"
}

t_status_shows_account() {
  mkdir -p "$HIVE_DIR/drones/kafka" "$HIVE_DIR/drones/sql"
  echo '{"name":"kafka","workspace_id":"w2","pane_id":"w2:p1","account":"alt"}' > "$HIVE_DIR/drones/kafka/meta.json"
  echo '{"name":"sql","workspace_id":"w3","pane_id":"w3:p1"}' > "$HIVE_DIR/drones/sql/meta.json"   # pre-accounts meta
  "$HIVE" status > "$T/out"
  grep -qE '^kafka +w2:p1 +alt +' "$T/out" || fail "no account column for kafka: $(cat "$T/out")"
  grep -qE '^sql +w3:p1 +default +' "$T/out" || fail "old meta not shown as default: $(cat "$T/out")"
}

# --- coordinator hooks -------------------------------------------------------

t_stop_hook_still_blocks_with_unread_mail() {
  send_coord kafka done "finished"
  echo '{"session_id":"S1"}' | FAKE_SESSION_ID=S1 run_hook coord-mail-check > "$T/mine"
  assert_contains "$T/mine" '"decision": "block"'
  echo '{"session_id":"S1"}' | FAKE_SESSION_ID=OTHER run_hook coord-mail-check > "$T/other"
  [ -s "$T/other" ] && fail "hook spoke in a session that is not the coordinator"
}

t_hooks_follow_the_coordinator_through_clear() {
  FAKE_SESSION_ID=S1 "$HIVE" coord > "$T/out" || fail "coord failed: $(cat "$T/out")"
  # The registration names the pane, never a session id: a /clear gives the session a new one.
  [ -e "$HIVE_DIR/coord.session" ] && fail "coord recorded a session id"
  send_coord kafka msg "a question"
  # /clear: the same pane, a new session id, which herdr's own hook reports for the pane.
  echo '{"session_id":"S2","source":"clear"}' \
    | HERDR_PANE_ID=w1:p1 FAKE_SESSION_ID=S2 run_hook coord-creed-inject > "$T/creed"
  assert_contains "$T/creed" "coordinator discipline restored (SessionStart: clear)"
  echo '{"session_id":"S2"}' | HERDR_PANE_ID=w1:p1 FAKE_SESSION_ID=S2 run_hook coord-mail-check > "$T/check"
  assert_contains "$T/check" '"decision": "block"'
}

t_board_reports_watcher_state() {
  echo '{"session_id":"S1","source":"compact"}' \
    | FAKE_SESSION_ID=S1 run_hook coord-creed-inject > "$T/off"
  assert_contains "$T/off" "Mail watcher: not listening yet — $ARM"
  assert_contains "$T/off" "Mail wakes you by itself; arm no Monitor for it"
  touch "$HIVE_DIR/.watch-coord"
  echo '{"session_id":"S1","source":"compact"}' \
    | FAKE_SESSION_ID=S1 run_hook coord-creed-inject > "$T/on"
  assert_contains "$T/on" "Mail watcher: listening."
}

t_board_ends_by_pointing_at_the_owners_instructions() {
  mkdir -p "$T/claude"
  printf '## Voice\nOWNER-RULE-MARKER\n' > "$T/claude/CLAUDE.md"
  echo '{"session_id":"S1","source":"compact"}' \
    | CLAUDE_CONFIG_DIR="$T/claude" FAKE_SESSION_ID=S1 run_hook coord-creed-inject > "$T/with"
  tail -1 "$T/with" | grep -qF "Read \`$T/claude/CLAUDE.md\` in full now" \
    || fail "the injection does not end by pointing at the owner's CLAUDE.md: $(tail -1 "$T/with")"
  assert_not_contains "$T/with" "OWNER-RULE-MARKER"
  # Without CLAUDE_CONFIG_DIR the file is Claude Code's default, ~/.claude/CLAUDE.md.
  mkdir -p "$T/home/.claude"
  printf 'OWNER-RULE-MARKER\n' > "$T/home/.claude/CLAUDE.md"
  echo '{"session_id":"S1","source":"compact"}' \
    | HOME="$T/home" FAKE_SESSION_ID=S1 run_hook coord-creed-inject > "$T/home-default"
  tail -1 "$T/home-default" | grep -qF "Read \`$T/home/.claude/CLAUDE.md\` in full now" \
    || fail "without CLAUDE_CONFIG_DIR the injection does not point at ~/.claude/CLAUDE.md: $(tail -1 "$T/home-default")"
  mkdir -p "$T/empty"
  echo '{"session_id":"S1","source":"compact"}' \
    | CLAUDE_CONFIG_DIR="$T/empty" FAKE_SESSION_ID=S1 run_hook coord-creed-inject > "$T/without"
  assert_not_contains "$T/without" "The owner's instructions"
}

t_board_stays_under_the_hook_output_cap() {
  # Claude Code replaces hook output over 10,000 characters with a 2,000-character preview. The
  # longest board hive allows: a named front with the longest name, 32-character drone names, every
  # drone dead (the longest note), briefs a year old, a deep mailbox and an owner's CLAUDE.md of 50 KB.
  local front=f234567890123456 i name panes=""
  front_add "$front"
  echo "w3:p1" > "$HIVE_DIR/fronts/$front/coord.pane"
  for i in $(seq 10 49); do
    name="d$i-a-drone-name-thirty-two-char"
    fake_drone "$front" "$name" "w9:p$i"
    touch -d '-365 days' "$HIVE_DIR/fronts/$front/drones/$name/brief.md"
    panes="$panes w9:p$i"
  done
  for i in $(seq 1 30); do HIVE_FRONT="$front" send_coord "kafka$i" done "finished"; done
  mkdir -p "$T/claude"
  printf '%*s\n' 50000 '' > "$T/claude/CLAUDE.md"
  echo '{"session_id":"S1","source":"compact"}' \
    | CLAUDE_CONFIG_DIR="$T/claude" FAKE_DEAD_PANES="$panes" HERDR_PANE_ID=w3:p1 FAKE_SESSION_ID=S1 \
      run_hook coord-creed-inject > "$T/board"
  assert_contains "$T/board" "You coordinate front '$front'"
  assert_contains "$T/board" "d10-a-drone-name-thirty-two-char dead"
  assert_contains "$T/board" "Unread coordinator mail: 30 letter(s)"
  assert_contains "$T/board" "28 more — see: hive status"
  local n; n=$(wc -m < "$T/board")
  [ "$n" -lt 9000 ] || fail "the injection is $n characters, too close to the 10,000 cap"
}

# --- the mail listener (coord-mail-wake.sh, hive watch --once) -----------------

# wake <outfile> <event> [extra json] — the hook in the background, as Claude Code runs it; its exit
# code lands in <outfile>.rc. The test's own shell stands in for Claude Code.
wake() {
  local out="$1" event="$2" extra="${3:-}"
  # The hook runs as a direct child of the subshell, not inside a function: the kill test finds it
  # with pkill -P.
  hook_argv coord-mail-wake
  ( echo "{\"session_id\":\"S1\",\"hook_event_name\":\"$event\"$extra}" \
      | HERDR_PANE_ID="${HERDR_PANE_ID:-w1:p1}" HIVE_WAKE_FOR="${WAKE_FOR:-$$}" FAKE_SESSION_ID="${WAKE_SESSION:-S1}" "${HOOK[@]}" > "$out.stdout" 2> "$out"
    echo $? > "$out.rc" ) &
  WATCH_PIDS+=($!)
}
wake_done() {  # wake_done <outfile> — waits for the hook, at most 12 s
  local i; for i in $(seq 48); do [ -s "$1.rc" ] && return 0; sleep 0.25; done
  fail "$(basename "$1"): the hook is still waiting"; return 1
}

t_wake_letter_exits_2_with_pointer() {
  wake "$T/w" Stop; sleep 2
  "$HIVE" _watched || fail "no heartbeat while the hook waits"
  send_coord kafka msg "need a decision" "secret body"
  wake_done "$T/w"
  [ "$(cat "$T/w.rc")" = 2 ] || fail "exit $(cat "$T/w.rc"), expected 2"
  assert_contains "$T/w" "HIVE-MAIL kafka [message] need a decision"
  assert_not_contains "$T/w" "secret body"
  [ "$(letters)" = 1 ] || fail "the listener consumed the letter"
}

t_wake_line_carries_the_mail_reminder() {
  mkdir -p "$HIVE_DIR/coord"
  printf '  Answer in the owner'"'"'s voice.  \nsecond line\n' > "$HIVE_DIR/coord/mail-reminder.txt"
  wake "$T/w" Stop; sleep 2
  send_coord kafka msg "need a decision"
  wake_done "$T/w"
  assert_contains "$T/w" "HIVE-MAIL kafka [message] need a decision — Answer in the owner's voice."
  assert_not_contains "$T/w" "second line"
  # Capped: a paragraph on the first line is cut, not carried whole.
  printf '%*s\n' 500 '' | tr ' ' y > "$HIVE_DIR/coord/mail-reminder.txt"
  "$HIVE" inbox > /dev/null
  wake "$T/c" Stop; sleep 2
  send_coord sql msg "again"
  wake_done "$T/c"
  local n; n=$(head -1 "$T/c" | wc -m)
  [ "$n" -le 260 ] || fail "the reminder was not capped: the line is $n characters"
}

t_wake_announced_letter_is_not_news_again() {
  wake "$T/a" Stop; sleep 2
  send_coord kafka msg "first"; wake_done "$T/a"
  wake "$T/b" PostToolUse; sleep 3
  [ -e "$T/b.rc" ] && fail "an announced, unread letter woke the session again: $(cat "$T/b")"
  send_coord sql msg "second"; wake_done "$T/b"
  assert_contains "$T/b" "HIVE-MAIL sql [message] second"
  assert_not_contains "$T/b" "first"
}

t_wake_letter_between_listeners_is_announced() {
  wake "$T/a" Stop; sleep 2
  send_coord kafka msg "first"; wake_done "$T/a"
  send_coord sql msg "in the gap"
  wake "$T/b" PostToolUse; wake_done "$T/b"
  assert_contains "$T/b" "HIVE-MAIL backlog: 1 unread"
}

t_wake_reminds_of_announced_mail() {
  HIVE_MAIL_REMIND=4 wake "$T/a" Stop; sleep 2
  send_coord kafka msg "first"; wake_done "$T/a"
  touch -d '-20 minutes' "$HIVE_DIR"/mail/coord/*.json
  export HIVE_MAIL_REMIND=4; wake "$T/b" Stop
  local i; for i in 1 2 3 4; do [ -s "$T/b.rc" ] || sleep 3; done
  wake_done "$T/b"
  assert_contains "$T/b" "HIVE-MAIL reminder: 1 unread, oldest 20 min"
}

t_wake_second_hook_leaves_the_listener_alone() {
  wake "$T/a" Stop; sleep 2
  local owner; owner=$(cat "$HIVE_DIR/.watch-coord.pid")
  wake "$T/b" UserPromptSubmit; wake_done "$T/b"
  [ "$(cat "$T/b.rc")" = 0 ] || fail "the second hook exited $(cat "$T/b.rc")"
  [ -s "$T/b" ] && fail "the second hook spoke"
  [ "$(cat "$HIVE_DIR/.watch-coord.pid")" = "$owner" ] || fail "the second hook took over"
  [ -e "$T/a.rc" ] && fail "the first listener ended"
}

t_wake_simultaneous_hooks_leave_one_listener() {
  wake "$T/a" Stop; wake "$T/b" PostToolUse; wake "$T/c" UserPromptSubmit; sleep 4
  local n=0 f; for f in a b c; do [ -e "$T/$f.rc" ] || n=$((n+1)); done
  [ "$n" = 1 ] || fail "$n listeners, expected 1"
}

t_wake_new_session_replaces_and_hears_the_backlog() {
  wake "$T/a" Stop; sleep 2
  send_coord kafka msg "first"; wake_done "$T/a"
  wake "$T/b" Stop; sleep 2
  wake "$T/c" SessionStart; wake_done "$T/c"
  assert_contains "$T/c" "HIVE-MAIL backlog: 1 unread"
  wake_done "$T/b"
  [ "$(cat "$T/b.rc")" = 0 ] || fail "the replaced listener woke the session (exit $(cat "$T/b.rc"))"
}

t_wake_quiet_letter_wakes_nobody() {
  wake "$T/a" Stop; sleep 2
  send_coord kafka done "finished a turn (report: no report)"; sleep 3
  [ -e "$T/a.rc" ] && fail "a quiet letter ended the listener"
}

t_wake_only_the_coordinator() {
  WAKE_SESSION=OTHER wake "$T/other" Stop; wake_done "$T/other"
  HIVE_DRONE=kafka wake "$T/drone" Stop; wake_done "$T/drone"
  HERDR_PANE_ID=w7:p7 wake "$T/pane" PostToolUse; wake_done "$T/pane"
  wake "$T/sub" PostToolUse ',"agent_id":"a1"'; wake_done "$T/sub"
  local f; for f in other drone pane sub; do
    [ "$(cat "$T/$f.rc")" = 0 ] || fail "$f: exit $(cat "$T/$f.rc")"
    [ -s "$T/$f" ] && fail "$f: the hook spoke"
  done
  [ -e "$HIVE_DIR/.watch-coord.pid" ] && fail "a listener was armed for a session that coordinates nothing"
}

t_wake_killed_hook_takes_its_listener_along() {
  local sig; for sig in TERM KILL; do
    rm -f "$T"/a*
    wake "$T/a" Stop; sleep 2
    pkill -"$sig" -P "${WATCH_PIDS[${#WATCH_PIDS[@]}-1]}" -f coord-mail-wake
    sleep 2.5
    "$HIVE" _watched && fail "$sig: a heartbeat with no hook behind it"
    wake "$T/b" Stop; sleep 2
    send_coord kafka msg "after $sig"; wake_done "$T/b"
    [ "$(cat "$T/b.rc")" = 2 ] || fail "$sig: the next hook exited $(cat "$T/b.rc")"
    rm -f "$T"/b*; "$HIVE" inbox >/dev/null
  done
}

t_wake_listener_is_not_retired_by_a_monitor() {
  wake "$T/a" Stop; sleep 2
  timeout 5 "$HIVE" watch > "$T/mon" || fail "plain watch did not end by itself"
  assert_contains "$T/mon" "hooks listen already"
  [ -e "$T/a.rc" ] && fail "the hook's listener ended"
}

t_wake_nested_session_id_does_not_deafen_the_coordinator() {
  wake "$T/a" Stop; sleep 2
  send_coord kafka msg "first"; wake_done "$T/a"
  WAKE_SESSION=NESTED wake "$T/b" PostToolUse; sleep 2      # herdr now holds another id for the pane
  [ -e "$T/b.rc" ] && fail "the coordinator could not re-arm"
  "$HIVE" _watched || fail "nobody listens"
}

t_unheard_is_quiet_while_a_woken_coordinator_works() {
  coord_gone; echo $$ > "$HIVE_DIR/.watch-coord.for"
  FAKE_AGENT_STATUS=working send_coord kafka msg "first"
  [ "$(alerts)" = 0 ] || fail "alerted about a working coordinator"
  FAKE_AGENT_STATUS=idle send_coord kafka msg "second"
  [ "$(alerts)" = 1 ] || fail "an idle deaf coordinator raised $(alerts) alerts"
}

t_wake_nested_claude_gets_no_listener() {
  # python3 stands in for a Claude Code: a process that is no shell, below this one.
  cat > "$T/fakeclaude.py" <<'PY'
import os, subprocess, sys
p = subprocess.Popen(sys.argv[1:], stdin=subprocess.PIPE)
p.stdin.write(b'{"session_id":"S1","hook_event_name":"SessionStart"}'); p.stdin.close()
try: sys.exit(p.wait(4))
except subprocess.TimeoutExpired: p.kill(); sys.exit(99)
PY
  export HERDR_PANE_ID=w1:p1 FAKE_SESSION_ID=S1
  echo $$ > "$HIVE_DIR/.watch-coord.for"                 # this shell's listener: the outer coordinator
  hook_argv coord-mail-wake; python3 -I "$T/fakeclaude.py" "${HOOK[@]}"
  [ $? = 0 ] || fail "a nested session armed a listener"
  [ -e "$HIVE_DIR/.watch-coord.pid" ] && fail "a nested session took the watch over"
  rm -f "$HIVE_DIR/.watch-coord.for"
  hook_argv coord-mail-wake; python3 -I "$T/fakeclaude.py" "${HOOK[@]}"
  [ $? = 99 ] || fail "the same session on its own armed no listener"
}

t_watch_once_ends_with_the_session() {
  sleep 60 & local session=$!
  "$HIVE" watch --once --for "$session" > "$T/out" 2>&1 & local w=$!
  WATCH_PIDS+=("$w"); sleep 2
  kill "$session"; wait "$session" 2>/dev/null
  local i; for i in 1 2 3 4 5 6 7 8; do kill -0 "$w" 2>/dev/null || break; sleep 0.5; done
  kill -0 "$w" 2>/dev/null && fail "the listener outlived its session"
  [ -s "$T/out" ] && fail "it spoke: $(cat "$T/out")"
}

# --- fronts --------------------------------------------------------------------
# Several independent swarms, one coordinator each. The default front is $HIVE_DIR itself.

front_add() { "$HIVE" front add "$@" > /dev/null || fail "front add $1 failed"; }

front_letters() {  # front_letters <front> [mailbox] — unread letters in that front's mailbox (default: coord)
  find "$HIVE_DIR/fronts/$1/mail/${2:-coord}" -maxdepth 1 -name '*.json' 2>/dev/null | wc -l | tr -d ' '
}

fake_drone() {  # fake_drone <front|default> <name> [pane] — a drone with a task in flight: a brief, no report
  local d="$HIVE_DIR/fronts/$1/drones/$2"
  [ "$1" = default ] && d="$HIVE_DIR/drones/$2"
  mkdir -p "$d"
  local pane="${3:-w7:p1}"                        # a drone from before tabs: the pane's workspace is its own
  printf '{"name":"%s","workspace_id":"%s","pane_id":"%s","session_id":"5e55e55e-0000-4000-8000-%012d","cwd":"%s","account":""}\n' \
    "$2" "${pane%%:*}" "$pane" "$RANDOM" "$T" > "$d/meta.json"
  printf '# Brief: %s\nWrite the report to %s/report.md\n' "$2" "$d" > "$d/brief.md"
}

start_watch_front() {  # start_watch_front <front> <outfile>
  HIVE_FRONT="$1" "$HIVE" watch > "$2" 2>&1 &
  WATCH_PIDS+=($!)
  sleep 1.5
}

t_front_add_creates_front_and_home() {
  "$HIVE" front add wms "Warehouse: scanners, receiving, put-away" > "$T/out" || fail "front add failed: $(cat "$T/out")"
  [ -d "$HIVE_DIR/fronts/wms/drones" ] && [ -d "$HIVE_DIR/fronts/wms/mail" ] || fail "front directories missing"
  assert_contains "$HIVE_DIR/fronts/wms/description" "Warehouse: scanners, receiving, put-away"
  assert_contains "$HIVE_DIR/coord/wms/CLAUDE.md" "# Front: wms"
  assert_not_contains "$HIVE_DIR/coord/wms/CLAUDE.md" 'Monitor('
  assert_contains "$T/out" "hive --front wms coord-start"
  "$HIVE" front add wms > /dev/null 2>&1 && fail "a second 'front add wms' was accepted"
  "$HIVE" front add default > /dev/null 2>&1 && fail "'default' was accepted as a front name"
  "$HIVE" front add Bad > /dev/null 2>&1 && fail "'Bad' was accepted as a front name"
  "$HIVE" front describe wms "WMS only" > /dev/null || fail "front describe failed"
  assert_contains "$HIVE_DIR/fronts/wms/description" "WMS only"
}

t_front_unknown_is_refused_and_not_created() {
  front_add wms
  "$HIVE" --front nope status > "$T/out" 2>&1 && fail "an unknown front was accepted"
  assert_contains "$T/out" "unknown front 'nope' — create it: hive front add nope"
  HIVE_FRONT=nope "$HIVE" send coord hi --body '' > /dev/null 2>&1 && fail "HIVE_FRONT=nope was accepted"
  [ -e "$HIVE_DIR/fronts/nope" ] && fail "a typo made a front"
  "$HIVE" --front default status > /dev/null || fail "'--front default' refused"
}

t_front_mail_stays_in_its_front() {
  front_add wms
  start_watch "$T/default"
  start_watch_front wms "$T/wms"
  HIVE_FRONT=wms HIVE_DRONE=kafka KIND=decision "$HIVE" send coord "which bin?" --body '' > /dev/null
  sleep 2
  [ "$(front_letters wms)" = 1 ] || fail "wms coord mailbox holds $(front_letters wms) letter(s)"
  [ "$(letters)" = 0 ] || fail "the default coordinator got the wms letter"
  assert_contains "$T/wms" "HIVE-MAIL kafka [DECISION] which bin?"
  assert_not_contains "$T/default" "which bin?"
  # Two watchers of two fronts are two listeners, not a takeover.
  assert_not_contains "$T/default" "taken over"
  assert_not_contains "$T/wms" "taken over"
  "$HIVE" _watched || fail "the default front's watcher is not live"
  HIVE_FRONT=wms "$HIVE" _watched || fail "the wms front's watcher is not live"
  HIVE_FRONT=wms "$HIVE" inbox > "$T/inbox"
  assert_contains "$T/inbox" "which bin?"
  [ "$(front_letters wms)" = 0 ] || fail "inbox of wms left its letter"
}

t_front_found_from_the_coordinator_pane() {
  front_add wms
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"
  HERDR_PANE_ID=w3:p1 "$HIVE" status > "$T/mine"
  assert_contains "$T/mine" "front: wms"
  HERDR_PANE_ID=w9:p9 "$HIVE" status > "$T/other"
  assert_contains "$T/other" "front: default"
  # A named front wins over the pane.
  HERDR_PANE_ID=w3:p1 HIVE_FRONT=default "$HIVE" status > "$T/named"
  assert_contains "$T/named" "front: default"
}

t_coord_register_takes_the_pane_from_another_front() {
  front_add wms                                   # setup registered w1:p1 for the default front
  HIVE_FRONT=wms "$HIVE" coord > "$T/out" 2> "$T/err"
  [ "$(cat "$HIVE_DIR/fronts/wms/coord.pane" 2>/dev/null)" = "w1:p1" ] || fail "wms did not get the pane"
  [ -e "$HIVE_DIR/coord.pane" ] && fail "the pane still coordinates the default front too"
  assert_contains "$T/err" "coord: pane w1:p1 leaves front default — front default has no coordinator now"
  assert_contains "$T/out" "coord: the mail listener — $ARM"
}

t_spawn_into_another_front_keeps_both_coordinators() {
  front_add wms
  mkdir -p "$T/home/work"; echo '{}' > "$T/home/.claude.json"
  HOME="$T/home" "$HIVE" --front wms spawn kafka --cwd "$T/home/work" > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  [ -f "$HIVE_DIR/fronts/wms/drones/kafka/meta.json" ] || fail "the drone is not in front wms"
  [ -e "$HIVE_DIR/drones/kafka" ] && fail "the drone landed in the default front"
  assert_contains "$FAKE_HERDR_LOG" "--env HIVE_FRONT=wms"
  [ "$(cat "$HIVE_DIR/coord.pane")" = "w1:p1" ] || fail "the default front lost its coordinator"
  [ -e "$HIVE_DIR/fronts/wms/coord.pane" ] && fail "the default coordinator's pane was registered for wms"
  # Its own front's drones carry the default front by name.
  HOME="$T/home" "$HIVE" spawn sql --cwd "$T/home/work" > /dev/null 2>&1 || fail "default spawn failed"
  assert_contains "$FAKE_HERDR_LOG" "--env HIVE_FRONT=default"
}

t_spawn_name_is_unique_across_fronts() {
  front_add wms
  fake_drone default kafka
  mkdir -p "$T/home/work"; echo '{}' > "$T/home/.claude.json"
  HOME="$T/home" "$HIVE" --front wms spawn kafka --cwd "$T/home/work" > "$T/out" 2>&1 && fail "a second kafka was spawned"
  assert_contains "$T/out" "drone kafka belongs to front default"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace create"
}

t_send_to_another_fronts_coordinator() {
  front_add wms; front_add shp
  printf 'the body' | HIVE_FRONT=wms HIVE_DRONE=kafka "$HIVE" send shp:coord "need the SHP schema" > "$T/out" \
    || fail "cross-front send failed"
  assert_contains "$T/out" "send: kafka -> shp:coord: need the SHP schema"
  [ "$(front_letters shp)" = 1 ] || fail "shp coord mailbox holds $(front_letters shp) letter(s)"
  [ "$(front_letters wms)" = 0 ] || fail "the letter stayed in wms"
  local f; f=$(find "$HIVE_DIR/fronts/shp/mail/coord" -name '*.json' | head -1)
  local from; from=$(python3 -c "import json,sys;print(json.load(open(sys.argv[1]))['from'])" "$f")
  [ "$from" = "wms:kafka" ] || fail "sender is '$from', not wms:kafka"
  python3 -c "import json,sys;sys.exit(0 if json.load(open(sys.argv[1]))['body']=='the body' else 1)" "$f" || fail "body lost"
  # The reply goes back the same way; the default front is addressed by name too.
  HIVE_FRONT=shp "$HIVE" send default:coord "ack" --body '' > /dev/null || fail "send to default:coord failed"
  [ "$(letters)" = 1 ] || fail "default coord got $(letters) letter(s)"
  HIVE_FRONT=wms "$HIVE" send shp:all "everyone" --body '' > "$T/all" 2>&1 && fail "a cross-front broadcast was sent"
}

t_send_bare_name_reaches_a_drone_of_another_front() {
  front_add wms; front_add shp
  fake_drone shp sql w5:p1
  HIVE_FRONT=wms HIVE_DRONE=kafka "$HIVE" send sql "column names?" --body '' > /dev/null || fail "send failed"
  [ "$(front_letters shp sql)" = 1 ] || fail "sql's mailbox in shp holds $(front_letters shp sql) letter(s)"
  [ -e "$HIVE_DIR/fronts/wms/mail/sql" ] && fail "a ghost mailbox for sql appeared in wms"
  assert_contains "$FAKE_HERDR_LOG" "agent prompt w5:p1 HIVE-MAIL: new mail. Run: hive inbox"
}

t_sweep_covers_every_front() {
  front_add wms
  fake_drone wms stuck w5:p1
  export FAKE_AGENT_STATUS=idle
  HIVE_FRONT=default "$HIVE" sweep > "$T/one"
  [ "$(front_letters wms)" = 0 ] || fail "a sweep of the default front reported a wms drone"
  "$HIVE" sweep > "$T/all"
  assert_contains "$T/all" "sweep [wms]: SWEEP: drone stuck sits idle without a report"
  [ "$(front_letters wms)" = 1 ] || fail "wms coord mailbox holds $(front_letters wms) letter(s)"
  [ "$(letters)" = 0 ] || fail "the default coordinator got the wms sweep alert"
}

t_stop_hook_is_scoped_to_the_sessions_front() {
  front_add wms
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"   # the default front's coordinator is w1:p1
  HIVE_FRONT=wms HIVE_DRONE=kafka "$HIVE" send coord "finished" --body '' > /dev/null
  # The wms coordinator (its hooks run in its pane, w3:p1) is held...
  echo '{"session_id":"S1"}' | HERDR_PANE_ID=w3:p1 FAKE_SESSION_ID=S1 run_hook coord-mail-check > "$T/wms"
  assert_contains "$T/wms" '"decision": "block"'
  assert_contains "$T/wms" "the coordinator mailbox of front wms"
  # ...and so is a session started by coord-start, which carries its front...
  echo '{"session_id":"S1"}' | HIVE_FRONT=wms FAKE_SESSION_ID=S1 run_hook coord-mail-check > "$T/env"
  assert_contains "$T/env" '"decision": "block"'
  # ...while the default coordinator, whose own mailbox is empty, is not.
  echo '{"session_id":"S2"}' | HERDR_PANE_ID=w1:p1 FAKE_SESSION_ID=S2 run_hook coord-mail-check > "$T/default"
  [ -s "$T/default" ] && fail "the default coordinator was held for wms mail"
  # Default-front mail does not hold the wms coordinator either.
  "$HIVE" inbox > /dev/null; HIVE_FRONT=wms "$HIVE" inbox > /dev/null
  HIVE_DRONE=sql "$HIVE" send coord "finished" --body '' > /dev/null
  echo '{"session_id":"S1"}' | HERDR_PANE_ID=w3:p1 FAKE_SESSION_ID=S1 run_hook coord-mail-check > "$T/cross"
  [ -s "$T/cross" ] && fail "the wms coordinator was held for default-front mail"
}

t_board_is_the_fronts_own() {
  front_add wms
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"
  fake_drone default homebody
  fake_drone wms picker
  echo '{"session_id":"S1","source":"compact"}' \
    | HERDR_PANE_ID=w3:p1 FAKE_SESSION_ID=S1 run_hook coord-creed-inject > "$T/board"
  assert_contains "$T/board" "You coordinate front 'wms'"
  assert_contains "$T/board" "Mail watcher: not listening yet — $ARM"
  assert_contains "$T/board" "picker"
  assert_not_contains "$T/board" "homebody"
  echo '{"session_id":"S1"}' | HERDR_PANE_ID=w3:p1 FAKE_SESSION_ID=S1 run_hook coord-compact-brief > "$T/brief"
  assert_contains "$T/brief" "This session coordinates front 'wms'"
}

t_drone_ping_reports_to_its_front() {
  front_add wms
  mkdir -p "$T/home/.claude/skills/hivemind" "$HIVE_DIR/fronts/wms/drones/kafka"
  ln -s "$HIVE" "$T/home/.claude/skills/hivemind/hive"
  printf 'STATUS: DONE\n' > "$HIVE_DIR/fronts/wms/drones/kafka/report.md"
  echo '{}' | HOME="$T/home" HIVE_FRONT=wms HIVE_DRONE=kafka run_hook drone-ping done
  [ "$(front_letters wms)" = 1 ] || fail "wms coord mailbox holds $(front_letters wms) letter(s)"
  [ "$(letters)" = 0 ] || fail "the default coordinator got the wms drone's letter"
  HIVE_FRONT=wms "$HIVE" inbox > "$T/inbox"
  assert_contains "$T/inbox" "finished a turn (report: DONE)"
}

t_move_a_dead_drone() {
  front_add wms
  fake_drone default old w5:p1
  HIVE_DRONE=coord "$HIVE" send old "a letter waiting" --body '' > /dev/null
  FAKE_AGENT_STATUS=dead "$HIVE" move old wms > "$T/out" 2>&1 || fail "move failed: $(cat "$T/out")"
  [ -f "$HIVE_DIR/fronts/wms/drones/old/meta.json" ] || fail "the drone is not in wms"
  [ -e "$HIVE_DIR/drones/old" ] && fail "the drone is still in the default front"
  [ "$(front_letters wms old)" = 1 ] || fail "its mailbox did not move along"
  assert_contains "$HIVE_DIR/fronts/wms/drones/old/brief.md" "$HIVE_DIR/fronts/wms/drones/old/report.md"
  assert_contains "$T/out" "hive --front wms revive old"
  assert_not_contains "$FAKE_HERDR_LOG" "agent start"
}

t_move_a_living_drone_resumes_it_in_the_new_front() {
  front_add wms
  fake_drone default live w5:p1
  local sid; sid=$(drone_meta_field live session_id)
  mkdir -p "$T/home"; echo '{}' > "$T/home/.claude.json"
  HOME="$T/home" "$HIVE" move live wms > "$T/out" 2>&1 || fail "move failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "workspace close w5"
  assert_contains "$FAKE_HERDR_LOG" "--env HIVE_FRONT=wms"
  assert_contains "$FAKE_HERDR_LOG" "--resume $sid"
  assert_contains "$FAKE_HERDR_LOG" "agent prompt live hive: you were moved to front 'wms'"
  [ -f "$HIVE_DIR/fronts/wms/drones/live/meta.json" ] || fail "the drone is not in wms"
  [ "$(cat "$HIVE_DIR/coord.pane")" = "w1:p1" ] || fail "the default front lost its coordinator"
  [ -e "$HIVE_DIR/fronts/wms/coord.pane" ] && fail "the move registered a coordinator for wms"
}

t_move_refuses_a_working_drone() {
  front_add wms
  fake_drone default busy w5:p1
  FAKE_AGENT_STATUS=working "$HIVE" move busy wms > "$T/out" 2>&1 && fail "a working drone was moved"
  assert_contains "$T/out" "busy is working"
  [ -d "$HIVE_DIR/drones/busy" ] || fail "the refused move moved it anyway"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace close"
}

t_fronts_overview_and_status_all() {
  front_add wms "Warehouse"
  fake_drone default homebody
  fake_drone wms picker
  "$HIVE" fronts > "$T/fronts"
  assert_contains "$T/fronts" "FRONT"
  grep -qE '^default +w1:p1 ' "$T/fronts" || fail "default row: $(grep '^default' "$T/fronts")"
  grep -qE '^wms +- +- +off +0 +1 +1 +Warehouse$' "$T/fronts" || fail "wms row: $(grep '^wms' "$T/fronts")"
  "$HIVE" status --all > "$T/all"
  assert_contains "$T/all" "front: default"
  assert_contains "$T/all" "front: wms"
  assert_contains "$T/all" "homebody"
  assert_contains "$T/all" "picker"
}

t_front_rm() {
  front_add wms
  fake_drone wms picker
  "$HIVE" front rm wms > "$T/out" 2>&1 && fail "a front with drones was removed"
  rm -rf "$HIVE_DIR/fronts/wms/drones/picker"
  "$HIVE" front rm wms > "$T/out" 2>&1 || fail "front rm failed: $(cat "$T/out")"
  [ -e "$HIVE_DIR/fronts/wms" ] && fail "the front is still there"
  ls "$HIVE_DIR"/archive/front-wms-*.tar.gz > /dev/null 2>&1 || fail "no archive of the front"
}

t_coord_start_runs_in_the_fronts_home() {
  front_add wms
  HIVE_FRONT=wms "$HIVE" coord-start --dry-run > "$T/out" 2>&1 || fail "dry run failed: $(cat "$T/out")"
  assert_contains "$T/out" "for front wms and run in $HIVE_DIR/coord/wms"
  assert_contains "$T/out" "HIVE_FRONT=wms"
}

t_coord_start_keeps_a_remote_control_name_given() {
  local flag
  for flag in "--remote-control mine" "--remote-control=mine" "--rc mine"; do
    # shellcheck disable=SC2086
    "$HIVE" coord-start --dry-run -- --continue $flag > "$T/out" 2>&1 || fail "dry run failed: $(cat "$T/out")"
    assert_contains "$T/out" "--continue $flag"
    assert_not_contains "$T/out" "hive-coord"
  done
  # Without a name, the flag gets the coordinator's instead of the argument after it.
  "$HIVE" coord-start --dry-run -- --remote-control --continue > "$T/out" 2>&1
  assert_contains "$T/out" "coord-settings.json --remote-control hive-coord --continue"
}

t_coord_start_appends_the_style_card() {
  "$HIVE" coord-start --dry-run > "$T/none" 2>&1 || fail "dry run failed: $(cat "$T/none")"
  assert_not_contains "$T/none" "--append-system-prompt"
  mkdir -p "$HIVE_DIR/coord"
  printf 'Shared card.\nSecond line.\n' > "$HIVE_DIR/coord/style.md"
  "$HIVE" coord-start --dry-run -- --continue > "$T/shared" 2>&1 || fail "dry run failed: $(cat "$T/shared")"
  # The whole card, its newline included, in one argument, and a restart's own flags after it.
  assert_contains "$T/shared" "--append-system-prompt \$'Shared card.\\nSecond line.' --remote-control hive-coord --continue"
  # A named front without a card of its own takes the shared one, and so does one whose own card is
  # blank; with a card, its own.
  front_add wms
  HIVE_FRONT=wms "$HIVE" coord-start --dry-run > "$T/inherit" 2>&1
  assert_contains "$T/inherit" "Shared card."
  mkdir -p "$HIVE_DIR/coord/wms"
  printf '\n \n' > "$HIVE_DIR/coord/wms/style.md"
  HIVE_FRONT=wms "$HIVE" coord-start --dry-run > "$T/blankfront" 2>&1
  assert_contains "$T/blankfront" "Shared card."
  printf 'Front card.\n' > "$HIVE_DIR/coord/wms/style.md"
  HIVE_FRONT=wms "$HIVE" coord-start --dry-run -- --resume abc > "$T/front" 2>&1
  assert_contains "$T/front" "--append-system-prompt Front\\ card. --remote-control hive-coord-wms --resume abc"
  assert_not_contains "$T/front" "Shared card."
  # HIVE_COORD_STYLE names another file; a missing one is an error, not a silent start without it.
  printf 'Env card.\n' > "$T/env.md"
  HIVE_COORD_STYLE="$T/env.md" "$HIVE" coord-start --dry-run > "$T/env" 2>&1
  assert_contains "$T/env" "Env\\ card."
  HIVE_COORD_STYLE="$T/gone.md" "$HIVE" coord-start --dry-run > "$T/gone" 2>&1 && fail "a missing HIVE_COORD_STYLE started anyway"
  assert_contains "$T/gone" "HIVE_COORD_STYLE names $T/gone.md, which is not a file"
  # Over the limit: refused, with the size and the limit named.
  head -c 9000 /dev/zero | tr '\0' x > "$HIVE_DIR/coord/style.md"
  "$HIVE" coord-start --dry-run > "$T/big" 2>&1 && fail "an oversized card started anyway"
  assert_contains "$T/big" "is 9000 bytes, over the limit of 8192"
  # Blank is no card.
  printf ' \n\n' > "$HIVE_DIR/coord/style.md"
  "$HIVE" coord-start --dry-run > "$T/blank" 2>&1 || fail "a blank card failed: $(cat "$T/blank")"
  assert_not_contains "$T/blank" "--append-system-prompt"
}

t_prompt_reminder_only_in_the_coordinator() {
  echo '{"session_id":"S1"}' | FAKE_SESSION_ID=S1 run_hook coord-prompt-reminder > "$T/nofile"
  [ -s "$T/nofile" ] && fail "a reminder without a file: $(cat "$T/nofile")"
  mkdir -p "$HIVE_DIR/coord"
  printf 'Write like the owner.\nnot this line\n' > "$HIVE_DIR/coord/prompt-reminder.txt"
  echo '{"session_id":"S1"}' | FAKE_SESSION_ID=S1 run_hook coord-prompt-reminder > "$T/mine"
  assert_contains "$T/mine" '"hookEventName": "UserPromptSubmit", "additionalContext": "Write like the owner."'
  assert_not_contains "$T/mine" "not this line"
  echo '{"session_id":"S1"}' | FAKE_SESSION_ID=OTHER run_hook coord-prompt-reminder > "$T/other"
  [ -s "$T/other" ] && fail "the reminder reached a session that is not the coordinator"
  echo '{"session_id":"S1"}' | HIVE_DRONE=kafka FAKE_SESSION_ID=S1 run_hook coord-prompt-reminder > "$T/drone"
  [ -s "$T/drone" ] && fail "the reminder reached a drone"
  echo '{"session_id":"S1","agent_id":"a1"}' | FAKE_SESSION_ID=S1 run_hook coord-prompt-reminder > "$T/sub"
  [ -s "$T/sub" ] && fail "the reminder reached a subagent"
  # A named front's coordinator: the shared file while its own is blank, then its own.
  front_add wms
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"
  mkdir -p "$HIVE_DIR/coord/wms"
  printf '   \n' > "$HIVE_DIR/coord/wms/prompt-reminder.txt"
  echo '{"session_id":"S1"}' | HIVE_FRONT=wms HERDR_PANE_ID=w3:p1 FAKE_SESSION_ID=S1 run_hook coord-prompt-reminder > "$T/blankfront"
  assert_contains "$T/blankfront" '"additionalContext": "Write like the owner."'
  printf 'Front voice.\n' > "$HIVE_DIR/coord/wms/prompt-reminder.txt"
  echo '{"session_id":"S1"}' | HIVE_FRONT=wms HERDR_PANE_ID=w3:p1 FAKE_SESSION_ID=S1 run_hook coord-prompt-reminder > "$T/front"
  assert_contains "$T/front" '"additionalContext": "Front voice."'
}

t_prompt_reminder_survives_a_nested_session() {
  # The coordinator ran 'claude -p' in its pane: herdr now holds that NESTED session's id for the
  # pane. The hook's own session is still the coordinator — the process its mail listener serves.
  mkdir -p "$HIVE_DIR/coord"
  printf 'Write like the owner.\n' > "$HIVE_DIR/coord/prompt-reminder.txt"
  echo $$ > "$HIVE_DIR/.watch-coord.for"
  echo '{"session_id":"S1"}' | HERDR_PANE_ID=w1:p1 HIVE_WAKE_FOR=$$ FAKE_SESSION_ID=NESTED run_hook coord-prompt-reminder > "$T/mine"
  assert_contains "$T/mine" '"additionalContext": "Write like the owner."'
  # The nested session itself, a process the listener does not serve, gets nothing.
  echo '{"session_id":"NESTED"}' | HERDR_PANE_ID=w1:p1 HIVE_WAKE_FOR=1 FAKE_SESSION_ID=S1 run_hook coord-prompt-reminder > "$T/nested"
  [ -s "$T/nested" ] && fail "the reminder reached a session the listener does not serve"
}

t_gate_is_shared_and_names_the_fronts_coordinator() {
  front_add wms
  HIVE_FRONT=wms "$HIVE" gate enter "full gate, ~5 min" > /dev/null || fail "gate enter failed"
  assert_contains "$HIVE_DIR/gate.log" "wms:coord ENTER full gate, ~5 min"
  [ -e "$HIVE_DIR/fronts/wms/gate.log" ] && fail "the front got a gate of its own"
  "$HIVE" gate status > "$T/status"
  assert_contains "$T/status" "wms:coord ENTER"
}

t_remote_forward_keeps_the_front() {
  front_add wms
  echo "coordhost" > "$HIVE_DIR/fronts/wms/coord.remote"
  HIVE_FRONT=wms HIVE_DRONE=kafka "$HIVE" send coord "hello" --body '' > /dev/null
  assert_contains "$FAKE_HERDR_LOG" "HIVE_FRONT=wms HIVE_DRONE=kafka@"
  [ "$(front_letters wms)" = 1 ] || fail "the failed forward did not leave the letter in wms"
}

t_move_refuses_while_herdr_is_unreachable() {
  front_add wms
  fake_drone default live w5:p1
  FAKE_HERDR_DOWN=1 "$HIVE" move live wms > "$T/out" 2>&1 && fail "a move went ahead without herdr"
  assert_contains "$T/out" "herdr server unreachable"
  [ -d "$HIVE_DIR/drones/live" ] || fail "the drone was moved anyway"
}

t_move_merges_into_an_existing_mailbox() {
  front_add wms
  fake_drone default old w5:p1
  HIVE_DRONE=coord "$HIVE" send old "waiting in default" --body '' > /dev/null
  mkdir -p "$HIVE_DIR/fronts/wms/mail/old"
  cp "$HIVE_DIR"/mail/old/*.json "$HIVE_DIR/fronts/wms/mail/old/1-already-there.json"
  FAKE_AGENT_STATUS=dead "$HIVE" move old wms > "$T/out" 2>&1 || fail "move failed: $(cat "$T/out")"
  [ "$(front_letters wms old)" = 2 ] || fail "wms mailbox of old holds $(front_letters wms old) letter(s), expected 2"
  [ -e "$HIVE_DIR/fronts/wms/mail/old/old" ] && fail "the mailbox was nested inside the existing one"
  [ -e "$HIVE_DIR/mail/old" ] && fail "the old mailbox is still there"
  assert_not_contains "$T/out" "warning"
}

t_move_takes_force_anywhere_and_names_the_way_back() {
  front_add wms
  fake_drone default busy w5:p1
  mkdir -p "$T/home"; echo '{}' > "$T/home/.claude.json"
  FAKE_AGENT_STATUS=working FAKE_WORKSPACE_CREATE_FAIL=1 HOME="$T/home" "$HIVE" move --force busy wms > "$T/out" 2>&1 \
    && fail "a failed restart reported success"
  assert_contains "$FAKE_HERDR_LOG" "workspace close w5"
  assert_contains "$T/out" "hive --front wms revive busy"
  [ -f "$HIVE_DIR/fronts/wms/drones/busy/meta.json" ] || fail "the drone is not in wms"
  "$HIVE" move busy wms extra > /dev/null 2>&1 && fail "a third argument was accepted"
}

t_coord_takeover_retires_the_old_fronts_watcher() {
  front_add wms
  start_watch "$T/default"                        # the default front's watcher, in pane w1:p1
  local w="${WATCH_PIDS[0]}"
  HIVE_FRONT=wms "$HIVE" coord > /dev/null 2>&1
  sleep 2
  assert_contains "$T/default" "HIVE-WATCH: the pane of front default now coordinates another front — stopping"
  kill -0 "$w" 2>/dev/null && fail "the default front's watcher still runs"
}

t_coord_refuses_a_front_other_than_the_sessions_own() {
  front_add wms
  HIVE_FRONT=default "$HIVE" --front wms coord > "$T/out" 2>&1 && fail "a pinned session was registered for another front"
  assert_contains "$T/out" "coord-start pinned it to that front"
  assert_contains "$T/out" "hive --front wms coord-start"
  [ "$(cat "$HIVE_DIR/coord.pane")" = "w1:p1" ] || fail "the default front lost its coordinator"
  [ -e "$HIVE_DIR/fronts/wms/coord.pane" ] && fail "wms was registered anyway"
}

t_coord_without_a_pane_is_refused() {
  front_add wms
  FAKE_NO_CURRENT_PANE=1 "$HIVE" coord > "$T/out" 2>&1 && fail "coord without a pane succeeded"
  assert_contains "$T/out" "no herdr pane to register"
  assert_not_contains "$T/out" "leaves front"
  [ "$(cat "$HIVE_DIR/coord.pane")" = "w1:p1" ] || fail "the registration was overwritten"
}

t_spawn_with_front_flag_keeps_a_living_coordinator() {
  front_add wms
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"
  rm -f "$HIVE_DIR/coord.pane"                    # the calling pane, w1:p1, coordinates nothing
  mkdir -p "$T/home/work"; echo '{}' > "$T/home/.claude.json"
  HOME="$T/home" "$HIVE" --front wms spawn kafka --cwd "$T/home/work" > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  [ "$(cat "$HIVE_DIR/fronts/wms/coord.pane")" = "w3:p1" ] || fail "wms's living coordinator was replaced"
}

t_spawn_never_registers_a_drone_or_a_session_pinned_elsewhere() {
  front_add wms
  rm -f "$HIVE_DIR/coord.pane"                    # the calling pane, w1:p1, coordinates nothing
  mkdir -p "$T/home/work"; echo '{}' > "$T/home/.claude.json"
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"
  HIVE_FRONT=wms HOME="$T/home" "$HIVE" spawn one --cwd "$T/home/work" > /dev/null 2>&1 || fail "spawn one failed"
  [ "$(cat "$HIVE_DIR/fronts/wms/coord.pane")" = "w3:p1" ] || fail "HIVE_FRONT=wms spawn replaced wms's living coordinator"
  HIVE_DRONE=kafka HOME="$T/home" "$HIVE" spawn two --cwd "$T/home/work" > /dev/null 2>&1 || fail "spawn two failed"
  [ -e "$HIVE_DIR/coord.pane" ] && fail "a drone's spawn registered its pane as the coordinator"
  rm -f "$HIVE_DIR/fronts/wms/coord.pane"
  HIVE_FRONT=default HOME="$T/home" "$HIVE" --front wms spawn three --cwd "$T/home/work" > /dev/null 2>&1 || fail "spawn three failed"
  [ -e "$HIVE_DIR/fronts/wms/coord.pane" ] && fail "a session pinned to default registered its pane for wms"
}

t_front_rm_refuses_while_herdr_is_unreachable() {
  front_add wms
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"
  FAKE_HERDR_DOWN=1 "$HIVE" front rm wms > "$T/out" 2>&1 && fail "a front was removed without herdr"
  assert_contains "$T/out" "herdr is unreachable — nothing removed"
  [ -d "$HIVE_DIR/fronts/wms" ] || fail "the front is gone"
}

t_send_explicit_front_must_hold_the_drone() {
  front_add wms; front_add shp
  fake_drone shp sql w5:p1
  HIVE_FRONT=wms HIVE_DRONE=kafka "$HIVE" send wms:sql "x" --body '' > "$T/out" 2>&1 && fail "a wrong address was delivered"
  assert_contains "$T/out" "front wms has no drone sql (it belongs to front shp)"
  [ "$(front_letters shp sql)" = 0 ] || fail "the letter was rerouted to shp"
  HIVE_FRONT=wms "$HIVE" send nope:coord "x" --body '' > "$T/out" 2>&1 && fail "an unknown front was accepted"
  assert_contains "$T/out" "unknown front 'nope'"
}

t_unknown_drone_names_its_front() {
  front_add shp
  fake_drone shp sql w5:p1
  "$HIVE" peek sql > "$T/out" 2>&1 && fail "peek of another front's drone succeeded"
  assert_contains "$T/out" "it belongs to front shp (hive --front shp <command> sql)"
  "$HIVE" peek nobody > "$T/none" 2>&1
  assert_contains "$T/none" "unknown drone: nobody"
}

t_rename_keeps_names_unique_across_fronts() {
  front_add wms
  fake_drone default alpha
  fake_drone wms beta
  HIVE_FRONT=wms "$HIVE" rename beta alpha > "$T/out" 2>&1 && fail "a rename took a name another front holds"
  assert_contains "$T/out" "drone alpha belongs to front default"
  [ -d "$HIVE_DIR/fronts/wms/drones/beta" ] || fail "the refused rename moved the drone"
}

t_front_rm_refuses_mail_and_a_living_coordinator() {
  front_add wms
  HIVE_FRONT=wms HIVE_DRONE=kafka "$HIVE" send coord "unread" --body '' > /dev/null
  "$HIVE" front rm wms > "$T/out" 2>&1 && fail "a front with unread mail was removed"
  assert_contains "$T/out" "has unread mail"
  HIVE_FRONT=wms "$HIVE" inbox > /dev/null
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"
  "$HIVE" front rm wms > "$T/out" 2>&1 && fail "a front with a living coordinator was removed"
  assert_contains "$T/out" "still has its coordinator in pane w3:p1"
  FAKE_AGENT_STATUS=dead "$HIVE" front rm wms > "$T/out" 2>&1 || fail "rm with a dead coordinator failed: $(cat "$T/out")"
}

t_front_names_skip_stray_directories() {
  front_add wms
  mkdir -p "$HIVE_DIR/fronts/My Front" "$HIVE_DIR/fronts/default"
  "$HIVE" fronts > "$T/out"
  assert_not_contains "$T/out" "My "
  assert_not_contains "$T/out" "Front "
  [ "$(grep -c '^default ' "$T/out")" = 1 ] || fail "a directory named default became a second default front"
}

t_gate_queue_is_one_for_the_machine() {
  front_add wms
  HIVE_FRONT=wms "$HIVE" gate queue set kafka sql > /dev/null || fail "queue set failed"
  "$HIVE" gate queue > "$T/q"
  assert_contains "$T/q" "1. kafka"
  [ -e "$HIVE_DIR/fronts/wms/gate.queue" ] && fail "the front got a queue of its own"
}

# --- drones as tabs of their coordinator's workspace ---------------------------
# setup registers w1:p1 as the default front's coordinator: the fake places it in workspace w1.

spawn_home() {  # spawn_home <name> [args...] — spawn under the test HOME, into $T/home/work
  mkdir -p "$T/home/work"; [ -f "$T/home/.claude.json" ] || echo '{}' > "$T/home/.claude.json"
  local n="$1"; shift
  HOME="$T/home" "$HIVE" spawn "$n" --cwd "$T/home/work" "$@"
}

t_spawn_opens_a_tab_in_the_coordinators_workspace() {
  spawn_home kafka > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "tab create --workspace w1 --label kafka --cwd $T/home/work --no-focus --env HIVE_DRONE=kafka"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace create"
  assert_contains "$T/out" "ws=w1 tab=w1:t9 pane=w1:p9"
  [ "$(drone_meta_field kafka tab_id)" = "w1:t9" ] || fail "meta tab_id: $(drone_meta_field kafka tab_id)"
  [ "$(drone_meta_field kafka home_workspace_id)" = "w1" ] || fail "meta home_workspace_id: $(drone_meta_field kafka home_workspace_id)"
  # Older hive closes workspace_id outright: a drone in a tab must never carry the coordinator's.
  [ -z "$(drone_meta_field kafka workspace_id)" ] || fail "a drone in a tab carries workspace_id $(drone_meta_field kafka workspace_id)"
}

t_spawn_without_a_living_coordinator_opens_a_workspace() {
  rm -f "$HIVE_DIR/coord.pane"
  FAKE_NO_CURRENT_PANE=1 spawn_home lone > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "workspace create --label lone"
  assert_not_contains "$FAKE_HERDR_LOG" "tab create"
  [ -z "$(drone_meta_field lone tab_id)" ] || fail "a drone with its own workspace recorded a tab"
  # The layout can be forced back to a workspace per drone, and nothing else is accepted.
  : > "$FAKE_HERDR_LOG"
  HIVE_DRONE_LAYOUT=workspace spawn_home solo > /dev/null 2>&1 || fail "spawn with HIVE_DRONE_LAYOUT=workspace failed"
  assert_contains "$FAKE_HERDR_LOG" "workspace create --label solo"
  HIVE_DRONE_LAYOUT=grid spawn_home odd > "$T/bad" 2>&1 && fail "HIVE_DRONE_LAYOUT=grid was accepted"
  assert_contains "$T/bad" "HIVE_DRONE_LAYOUT='grid' — tab or workspace"
}

t_kill_closes_the_tab_never_the_coordinators_workspace() {
  spawn_home kafka > /dev/null 2>&1 || fail "spawn failed"
  : > "$FAKE_HERDR_LOG"
  "$HIVE" kill kafka > "$T/out" 2>&1 || fail "kill failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "tab close w1:t9"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace close"
  assert_contains "$T/out" "kill: kafka (tab w1:t9 closed, report kept)"
}

t_drone_from_before_tabs_closes_its_own_workspace() {
  fake_drone default old w7:p1                    # meta: workspace w7, no tab_id
  "$HIVE" kill old > "$T/out" 2>&1 || fail "kill failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "workspace close w7"
  assert_not_contains "$FAKE_HERDR_LOG" "tab close"
}

t_revive_reopens_the_drone_in_a_tab() {
  spawn_home kafka > /dev/null 2>&1 || fail "spawn failed"
  : > "$FAKE_HERDR_LOG"
  HOME="$T/home" "$HIVE" revive kafka > "$T/out" 2>&1 || fail "revive failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "tab close w1:t9"
  assert_contains "$FAKE_HERDR_LOG" "tab create --workspace w1 --label kafka"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace close"
}

t_failed_start_closes_only_its_tab() {
  FAKE_AGENT_START_FAIL=1 spawn_home kafka > "$T/out" 2>&1 && fail "a failed launch reported success"
  assert_contains "$T/out" "failed to start the agent"
  assert_count "$FAKE_HERDR_LOG" "agent start kafka" 1   # only agent_pane_busy is retried
  assert_contains "$FAKE_HERDR_LOG" "tab close w1:t9"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace close"
}

t_spawn_retries_while_the_pane_initialises() {
  # agent_pane_busy means the fresh pane's shell is still starting (a slow prompt in a big git
  # worktree): spawn waits and retries instead of dying, and only a busy that outlasts the
  # retries closes the tab.
  HIVE_SPAWN_RETRY_SLEEP=0 FAKE_AGENT_START_BUSY=3 spawn_home kafka > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  assert_count "$FAKE_HERDR_LOG" "agent start kafka" 4
  assert_not_contains "$FAKE_HERDR_LOG" "tab close"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace close"
  [ -f "$HIVE_DIR/drones/kafka/meta.json" ] || fail "no drone after the retries"
  HIVE_SPAWN_RETRY_SLEEP=0 FAKE_AGENT_START_BUSY=99 spawn_home sql > "$T/out" 2>&1 && fail "an endless busy reported success"
  assert_contains "$T/out" "failed to start the agent"
  assert_count "$FAKE_HERDR_LOG" "agent start sql" 10
  assert_contains "$FAKE_HERDR_LOG" "tab close"
}

t_rename_renames_the_tab() {
  # An adopted agent has no swarm env yet: a live one is renamed in place, its tab with it.
  FAKE_WORKSPACE_PANES=3 "$HIVE" adopt guest w5:p2 > "$T/out" 2>&1 || fail "adopt failed: $(cat "$T/out")"
  : > "$FAKE_HERDR_LOG"
  "$HIVE" rename guest guest2 > "$T/out" 2>&1 || fail "rename failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "agent rename w5:p2 guest2"
  assert_contains "$FAKE_HERDR_LOG" "tab rename w5:t2 guest2"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace rename"
  [ "$(drone_meta_field guest2 name)" = guest2 ] || fail "meta name: $(drone_meta_field guest2 name)"
}

t_rename_refuses_a_running_swarm_drone() {
  # Its process keeps the old name (HIVE_DRONE, mailbox, brief and report paths): kill, rename, revive.
  spawn_home kafka > /dev/null 2>&1 || fail "spawn failed"
  : > "$FAKE_HERDR_LOG"
  "$HIVE" rename kafka kafka2 > "$T/out" 2>&1 && fail "renamed a running swarm drone"
  assert_contains "$T/out" "kafka is running"
  assert_not_contains "$FAKE_HERDR_LOG" "rename"
  [ -f "$HIVE_DIR/drones/kafka/meta.json" ] && [ ! -e "$HIVE_DIR/drones/kafka2" ] || fail "the refused rename moved the drone"
}

t_adopt_in_a_shared_workspace_owns_only_its_tab() {
  FAKE_WORKSPACE_PANES=3 "$HIVE" adopt guest w5:p2 > "$T/out" 2>&1 || fail "adopt failed: $(cat "$T/out")"
  [ "$(drone_meta_field guest tab_id)" = "w5:t2" ] || fail "meta tab_id: $(drone_meta_field guest tab_id)"
  [ -z "$(drone_meta_field guest workspace_id)" ] || fail "an agent in a shared workspace recorded workspace_id"
  assert_contains "$FAKE_HERDR_LOG" "tab rename w5:t2 guest"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace rename"
  : > "$FAKE_HERDR_LOG"
  "$HIVE" kill guest > /dev/null 2>&1
  assert_contains "$FAKE_HERDR_LOG" "tab close w5:t2"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace close"
  # Alone in its workspace, an adopted agent owns the workspace, as before.
  : > "$FAKE_HERDR_LOG"
  FAKE_WORKSPACE_PANES=1 "$HIVE" adopt hermit w6:p1 > /dev/null 2>&1 || fail "adopt of a lone agent failed"
  [ -z "$(drone_meta_field hermit tab_id)" ] || fail "a lone agent recorded a tab"
  assert_contains "$FAKE_HERDR_LOG" "workspace rename w6 hermit"
}

t_move_lands_in_the_new_coordinators_workspace() {
  front_add wms
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"
  fake_drone default live w5:p1
  mkdir -p "$T/home"; echo '{}' > "$T/home/.claude.json"
  HOME="$T/home" "$HIVE" move live wms > "$T/out" 2>&1 || fail "move failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "workspace close w5"           # its own workspace, from before tabs
  assert_contains "$FAKE_HERDR_LOG" "tab create --workspace w3 --label live"
  [ "$(python3 -c "import json;print(json.load(open('$HIVE_DIR/fronts/wms/drones/live/meta.json')).get('tab_id',''))")" = "w3:t9" ] \
    || fail "the moved drone did not record its new tab"
}

t_a_coordinator_inside_an_old_drones_workspace_survives_its_kill() {
  fake_drone default old w7:p1                    # its own workspace w7, from before tabs
  echo "w7:p2" > "$HIVE_DIR/coord.pane"           # the coordinator was started in that workspace
  "$HIVE" kill old > "$T/out" 2>&1 || fail "kill failed: $(cat "$T/out")"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace close"
  assert_contains "$FAKE_HERDR_LOG" "tab close w7:t1"
  assert_not_contains "$FAKE_HERDR_LOG" "tab close w7:t2"
}

t_a_split_tab_loses_only_the_drones_pane() {
  spawn_home kafka > /dev/null 2>&1 || fail "spawn failed"
  : > "$FAKE_HERDR_LOG"
  FAKE_TAB_PANES=2 "$HIVE" kill kafka > "$T/out" 2>&1 || fail "kill failed"
  assert_contains "$FAKE_HERDR_LOG" "pane close w1:p9"
  assert_not_contains "$FAKE_HERDR_LOG" "tab close"
  assert_contains "$T/out" "kill: kafka (pane w1:p9 closed, report kept)"
}

t_adopt_a_split_of_the_coordinators_tab_owns_only_its_pane() {
  FAKE_WORKSPACE_PANES=2 FAKE_PANE_TABS="w1:p2=w1:t1" "$HIVE" adopt split w1:p2 > "$T/out" 2>&1 \
    || fail "adopt failed: $(cat "$T/out")"
  assert_contains "$T/out" "the drone owns only its pane"
  [ -z "$(drone_meta_field split tab_id)$(drone_meta_field split workspace_id)" ] || fail "the split claimed a tab or a workspace"
  assert_not_contains "$FAKE_HERDR_LOG" "tab rename"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace rename"
  : > "$FAKE_HERDR_LOG"
  FAKE_PANE_TABS="w1:p2=w1:t1" "$HIVE" kill split > /dev/null 2>&1
  assert_contains "$FAKE_HERDR_LOG" "pane close w1:p2"
  assert_not_contains "$FAKE_HERDR_LOG" "tab close"
}

t_adopt_refuses_when_herdr_cannot_describe_the_workspace() {
  FAKE_WORKSPACE_GET_FAIL=1 "$HIVE" adopt guest w5:p2 > "$T/out" 2>&1 && fail "adopt went ahead blind"
  assert_contains "$T/out" "nothing adopted"
  assert_not_contains "$FAKE_HERDR_LOG" "agent rename"
  [ -e "$HIVE_DIR/drones/guest" ] && fail "the refused adopt left a drone"
}

t_a_bad_layout_closes_nothing() {
  spawn_home kafka > /dev/null 2>&1 || fail "spawn failed"
  front_add wms
  : > "$FAKE_HERDR_LOG"
  HIVE_DRONE_LAYOUT=grid HOME="$T/home" "$HIVE" revive kafka > "$T/out" 2>&1 && fail "revive accepted a bad layout"
  HIVE_DRONE_LAYOUT=grid HOME="$T/home" "$HIVE" move kafka wms > "$T/out2" 2>&1 && fail "move accepted a bad layout"
  assert_not_contains "$FAKE_HERDR_LOG" "close"
  [ -d "$HIVE_DIR/drones/kafka" ] || fail "the refused move moved the drone"
}

t_spawn_falls_back_to_a_workspace_of_its_own() {
  FAKE_TAB_CREATE_FAIL=1 spawn_home kafka > "$T/out" 2>&1 || fail "spawn failed: $(cat "$T/out")"
  assert_contains "$T/out" "kafka gets a workspace of its own"
  assert_contains "$FAKE_HERDR_LOG" "workspace create --label kafka"
  [ "$(drone_meta_field kafka workspace_id)" = "w9" ] || fail "meta workspace_id: $(drone_meta_field kafka workspace_id)"
  # A coordinator whose pane is gone, or one on another machine, has no workspace to share.
  rm -f "$HIVE_DIR/coord.pane"; echo "w4:p1" > "$HIVE_DIR/coord.pane"
  : > "$FAKE_HERDR_LOG"
  FAKE_NO_CURRENT_PANE=1 FAKE_DEAD_PANES="w4:p1" spawn_home ghostly > /dev/null 2>&1 || fail "spawn with a dead coordinator failed"
  assert_contains "$FAKE_HERDR_LOG" "workspace create --label ghostly"
  echo "coordhost" > "$HIVE_DIR/coord.remote"
  : > "$FAKE_HERDR_LOG"
  FAKE_NO_CURRENT_PANE=1 spawn_home faraway > /dev/null 2>&1 || fail "spawn with a remote coordinator failed"
  assert_contains "$FAKE_HERDR_LOG" "workspace create --label faraway"
}

t_move_a_tab_drone_closes_its_source_tab() {
  spawn_home kafka > /dev/null 2>&1 || fail "spawn failed"
  front_add wms
  echo "w3:p1" > "$HIVE_DIR/fronts/wms/coord.pane"
  : > "$FAKE_HERDR_LOG"
  HOME="$T/home" "$HIVE" move kafka wms > "$T/out" 2>&1 || fail "move failed: $(cat "$T/out")"
  assert_contains "$FAKE_HERDR_LOG" "tab close w1:t9"
  assert_contains "$FAKE_HERDR_LOG" "tab create --workspace w3 --label kafka"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace close"
}

t_a_drone_whose_pane_is_gone_closes_nothing() {
  spawn_home kafka > /dev/null 2>&1 || fail "spawn failed"
  fake_drone default old w7:p1
  : > "$FAKE_HERDR_LOG"
  # Its tab, or its old workspace, may hold somebody else's pane by now.
  FAKE_DEAD_PANES="w1:p9 w7:p1" "$HIVE" kill kafka > "$T/out" 2>&1 || fail "kill failed"
  FAKE_DEAD_PANES="w1:p9 w7:p1" "$HIVE" kill old > /dev/null 2>&1
  assert_not_contains "$FAKE_HERDR_LOG" "close"
}

t_rename_leaves_a_workspace_the_drone_does_not_own() {
  fake_drone default old w7:p1                    # live, adopted: renamed in place
  jq '.adopted = true' "$HIVE_DIR/drones/old/meta.json" > "$T/m" && mv "$T/m" "$HIVE_DIR/drones/old/meta.json"
  echo "w7:p2" > "$HIVE_DIR/coord.pane"           # the coordinator moved into the old drone's workspace
  "$HIVE" rename old older > /dev/null 2>&1 || fail "rename failed"
  assert_not_contains "$FAKE_HERDR_LOG" "workspace rename"
  assert_contains "$FAKE_HERDR_LOG" "agent rename w7:p1 older"
  HIVE_DRONE_LAYOUT="tab workspace" spawn_home odd > "$T/bad" 2>&1 && fail "a layout with a space was accepted"
  assert_contains "$T/bad" "tab or workspace"
}

# --- hive clean (retention) -------------------------------------------------

# clean_swarm — drone 'live' (alive) and 'corpse' (dead pane w7:p2), each with a work directory.
clean_swarm() {
  fake_drone default live w7:p1
  fake_drone default corpse w7:p2
  echo "STATUS: DONE" > "$HIVE_DIR/drones/corpse/report.md"
  : > "$HIVE_DIR/drones/corpse/.killed"
  mkdir -p "$HIVE_DIR/drones/corpse/work/bin" "$HIVE_DIR/drones/live/work"
  echo big > "$HIVE_DIR/drones/corpse/work/bin/x.dll"
  echo evidence > "$HIVE_DIR/drones/corpse/shot.png"
  echo mine > "$HIVE_DIR/drones/live/work/file"
}

clean() { FAKE_DEAD_PANES="w7:p2" "$HIVE" clean "$@"; }

t_clean_dead_drone_keeps_only_its_report() {
  clean_swarm
  clean > "$T/out" 2>&1 || fail "clean failed: $(cat "$T/out")"
  local d="$HIVE_DIR/drones/corpse"
  [ ! -e "$d/work" ] && [ ! -e "$d/shot.png" ] || fail "the dead drone kept its work: $(ls -A "$d")"
  [ -f "$d/report.md" ] && [ -f "$d/brief.md" ] && [ -f "$d/meta.json" ] && [ -f "$d/.killed" ] \
    || fail "the dead drone lost its report, brief, meta or marker: $(ls -A "$d")"
  [ -f "$HIVE_DIR/drones/live/work/file" ] || fail "clean touched a living drone"
  assert_contains "$T/out" "dead drone corpse: not a report"
}

t_clean_old_report_removes_the_dead_drone() {
  clean_swarm
  touch -d '-40 days' "$HIVE_DIR/drones/corpse"/{report,brief}.md "$HIVE_DIR/drones/corpse/meta.json"
  touch -d '-40 days' "$HIVE_DIR/drones/live/brief.md"
  clean > "$T/out" 2>&1 || fail "clean failed: $(cat "$T/out")"
  [ ! -e "$HIVE_DIR/drones/corpse" ] || fail "a dead drone with a 40-day-old report stayed"
  [ -f "$HIVE_DIR/drones/live/brief.md" ] || fail "an old living drone was removed"
  # A younger report keeps the directory.
  fake_drone default young w7:p3
  echo ok > "$HIVE_DIR/drones/young/report.md"; touch -d '-20 days' "$HIVE_DIR/drones/young/report.md"
  FAKE_DEAD_PANES="w7:p3" "$HIVE" clean > /dev/null 2>&1
  [ -f "$HIVE_DIR/drones/young/report.md" ] || fail "a 20-day-old report was removed"
  HIVE_CLEAN_REPORT_DAYS=10 FAKE_DEAD_PANES="w7:p3" "$HIVE" clean > /dev/null 2>&1
  [ ! -e "$HIVE_DIR/drones/young" ] || fail "HIVE_CLEAN_REPORT_DAYS=10 kept a 20-day-old report"
}

t_clean_dry_run_removes_nothing() {
  clean_swarm
  touch -d '-40 days' "$HIVE_DIR/drones/corpse/report.md"
  mkdir -p "$HIVE_DIR/tmp/corpse.abc" "$HIVE_DIR/mail"   # every hive call creates mail/
  find "$HIVE_DIR" > "$T/before"
  clean --dry-run > "$T/out" 2>&1 || fail "clean --dry-run failed: $(cat "$T/out")"
  find "$HIVE_DIR" > "$T/after"
  cmp -s "$T/before" "$T/after" || fail "--dry-run changed files: $(diff "$T/before" "$T/after")"
  assert_contains "$T/out" "would remove"
  assert_contains "$T/out" "$HIVE_DIR/tmp/corpse.abc"
  assert_contains "$T/out" "clean: would free"
}

t_clean_temp_files() {
  clean_swarm
  local tmp="$HIVE_DIR/tmp"
  mkdir -p "$tmp/corpse.abc" "$tmp/live.xyz" "$tmp/old-dir" "$tmp/old-but-used" "$tmp/live-ish.q"
  echo x > "$tmp/corpse-test1.log"; echo x > "$tmp/old.txt"; echo x > "$tmp/fresh.txt"
  echo x > "$tmp/script.sh.txt"; echo x > "$tmp/calc.py"; echo x > "$tmp/corpse.py"
  echo x > "$tmp/old-but-used/new"
  touch -d '-10 days' "$tmp/live.xyz" "$tmp/old-dir" "$tmp/old.txt" "$tmp/script.sh.txt" "$tmp/calc.py" \
                      "$tmp/old-but-used" "$tmp/live-ish.q"
  # The temp dir spawn recorded for the dead drone goes whatever its name.
  mkdir -p "$tmp/renamed.123"
  jq --arg t "$tmp/renamed.123" '.tmp = $t' "$HIVE_DIR/drones/corpse/meta.json" > "$T/m" \
    && mv "$T/m" "$HIVE_DIR/drones/corpse/meta.json"
  clean > "$T/out" 2>&1 || fail "clean failed: $(cat "$T/out")"
  local e
  for e in corpse.abc corpse-test1.log old-dir old.txt renamed.123; do
    [ ! -e "$tmp/$e" ] || fail "tmp/$e stayed"
  done
  for e in live.xyz live-ish.q fresh.txt script.sh.txt calc.py corpse.py old-but-used/new; do
    [ -e "$tmp/$e" ] || fail "tmp/$e was removed"
  done
}

t_clean_without_herdr_touches_no_drone() {
  clean_swarm
  mkdir -p "$HIVE_DIR/tmp/corpse.abc"; echo x > "$HIVE_DIR/tmp/old.txt"; touch -d '-10 days' "$HIVE_DIR/tmp/old.txt"
  FAKE_HERDR_DOWN=1 "$HIVE" clean > "$T/out" 2>&1 || fail "clean failed: $(cat "$T/out")"
  assert_contains "$T/out" "herdr server unreachable"
  [ -d "$HIVE_DIR/drones/corpse/work" ] || fail "without herdr a drone was taken for dead"
  [ -d "$HIVE_DIR/tmp/corpse.abc" ] || fail "without herdr a drone's temp dir went"
  [ ! -e "$HIVE_DIR/tmp/old.txt" ] || fail "old temp file stayed"
}

t_clean_archive_keeps_only_young_reports() {
  local src="$T/src" a="$HIVE_DIR/archive"
  mkdir -p "$src/drones/old" "$src/drones/new/work" "$src/mail/new" "$a"
  echo r > "$src/drones/old/report.md"; touch -d '-40 days' "$src/drones/old/report.md"
  echo r > "$src/drones/new/report.md"; echo b > "$src/drones/new/brief.md"
  echo w > "$src/drones/new/work/big"; echo m > "$src/mail/new/1.json"; : > "$src/drones/new/.killed"
  tar -czf "$a/prune-1.tar.gz" -C "$src" drones mail
  # An archive unpacked by hand gets the same rule.
  mkdir -p "$a/kill-x/drones/x/repo"; echo r > "$a/kill-x/drones/x/report.md"; echo c > "$a/kill-x/drones/x/repo/c"
  clean > "$T/out" 2>&1 || fail "clean failed: $(cat "$T/out")"
  [ ! -e "$a/prune-1.tar.gz" ] || fail "the tarball stayed"
  [ -f "$a/prune-1/drones/new/report.md" ] && [ -f "$a/prune-1/drones/new/brief.md" ] || fail "the young report was lost: $(find "$a")"
  [ ! -e "$a/prune-1/drones/new/work" ] && [ ! -e "$a/prune-1/mail" ] && [ ! -e "$a/prune-1/drones/new/.killed" ] \
    || fail "more than reports left: $(find "$a")"
  [ ! -e "$a/prune-1/drones/old" ] || fail "a 40-day-old archived report stayed"
  [ -f "$a/kill-x/drones/x/report.md" ] && [ ! -e "$a/kill-x/drones/x/repo" ] || fail "unpacked archive: $(find "$a/kill-x")"
  # A tarball that cannot be read stays.
  echo garbage > "$a/broken.tar.gz"
  clean > "$T/out" 2>&1
  [ -f "$a/broken.tar.gz" ] || fail "an unreadable tarball was removed"
  assert_contains "$T/out" "FAILED to read"
}

t_clean_worktrees_of_dead_drones() {
  local repo="$T/repo" wt="$T/worktrees"
  clean_swarm
  git init -q "$repo" && git -C "$repo" -c user.name=t -c user.email=t@t commit -q --allow-empty -m init \
    || { fail "git init"; return; }
  mkdir -p "$wt"
  git -C "$repo" worktree add -q "$wt/corpse" -b corpse 2>/dev/null
  git -C "$repo" worktree add -q "$wt/corpse-dirty" -b corpse-dirty 2>/dev/null
  git -C "$repo" worktree add -q "$wt/live-x" -b live-x 2>/dev/null
  git -C "$repo" worktree add -q "$wt/other" -b other 2>/dev/null
  echo wip > "$wt/corpse-dirty/wip.txt"
  mkdir -p "$wt/corpse-plain"
  clean > "$T/out" 2>&1 || fail "clean failed: $(cat "$T/out")"
  [ ! -e "$wt/corpse" ] || fail "the clean worktree of a dead drone stayed"
  git -C "$repo" worktree list | grep -q "$wt/corpse " && fail "git still lists the removed worktree"
  [ -f "$wt/corpse-dirty/wip.txt" ] || fail "a worktree with uncommitted changes was removed"
  [ -d "$wt/live-x" ] && [ -d "$wt/other" ] && [ -d "$wt/corpse-plain" ] || fail "a worktree not of a dead drone went"
  [ "$(letters)" -ge 1 ] || fail "no letter about the kept worktree"
  grep -l "corpse-dirty" "$HIVE_DIR/mail/coord/"*.json > /dev/null 2>&1 || fail "the letter does not name the kept worktree"
  local n; n=$(letters)
  clean > /dev/null 2>&1
  [ "$(letters)" = "$n" ] || fail "the same kept worktrees were reported twice"
  mkdir -p "$wt/corpse-plain2"
  clean > /dev/null 2>&1
  [ "$(letters)" -gt "$n" ] || fail "a new kept worktree was not reported"
}

t_clean_timer_follows_hive_conf() {
  clean_swarm
  printf 'HIVE_CLEAN_TIMER=dry-run\n' > "$HIVE_DIR/hive.conf"
  clean --timer > "$T/out" 2>&1 || fail "clean --timer failed: $(cat "$T/out")"
  [ -d "$HIVE_DIR/drones/corpse/work" ] || fail "HIVE_CLEAN_TIMER=dry-run removed files"
  assert_contains "$T/out" "would remove"
  printf 'HIVE_CLEAN_TIMER=off\n' > "$HIVE_DIR/hive.conf"
  clean --timer > "$T/out" 2>&1
  assert_contains "$T/out" "nothing done"
  printf 'HIVE_CLEAN_TIMER="on"\nHIVE_CLEAN_REPORT_DAYS=1\n' > "$HIVE_DIR/hive.conf"
  touch -d '-2 days' "$HIVE_DIR/drones/corpse"/{report,brief}.md "$HIVE_DIR/drones/corpse/meta.json"
  clean --timer > "$T/out" 2>&1
  [ ! -e "$HIVE_DIR/drones/corpse" ] || fail "hive.conf HIVE_CLEAN_REPORT_DAYS=1 was not applied"
}

t_disk_warning_at_most_once_per_period() {
  HIVE_DISK_WARN_PCT=0 "$HIVE" sweep > /dev/null 2>&1
  [ "$(letters)" = 1 ] || fail "no disk letter: $(letters)"
  grep -l '"disk ' "$HIVE_DIR/mail/coord/"*.json > /dev/null 2>&1 || fail "the letter is not about the disk"
  HIVE_DISK_WARN_PCT=0 "$HIVE" sweep > /dev/null 2>&1
  [ "$(letters)" = 1 ] || fail "a second disk letter within the period"
  touch -d '-7 hours' "$HIVE_DIR/.disk-alert"
  HIVE_DISK_WARN_PCT=0 "$HIVE" clean > /dev/null 2>&1
  [ "$(letters)" = 2 ] || fail "no disk letter after the period: $(letters)"
}

# --- commands without a test before the parity harness -------------------------
# Characterisation: what each command prints, types into a pane and exits with.
# Exact argv assertions read the lossless call log ($FAKE_HERDR_LOG.jsonl, one JSON array per call).

# called <program> <arg>... — that exact call (every argument whole) is in the lossless log.
called() {
  local want
  want=$(python3 -c 'import json,sys; print(json.dumps(sys.argv[1:], ensure_ascii=False, separators=(",", ":")))' "$@")
  grep -qxF -- "$want" "$FAKE_HERDR_LOG.jsonl" 2>/dev/null
}
# typed — how many calls put input into a pane: prompts, keys, text.
typed() { grep -cE '^(agent prompt|agent send-keys|pane send-keys|pane send-text) ' "$FAKE_HERDR_LOG"; }

# screen <pane> <text> — what 'pane read' shows for that pane; screen_next: what it shows after the
# next input call.
screen()      { mkdir -p "$T/screens"; export FAKE_SCREENS="$T/screens"; printf '%b' "$2" > "$T/screens/$1"; }
screen_next() { mkdir -p "$T/screens"; export FAKE_SCREENS="$T/screens"; printf '%b' "$2" > "$T/screens/$1.next"; }
PROMPT_EMPTY='● Done.\n\n────────\n❯ \n────────\n'
PROMPT_TYPED='● Done.\n\n────────\n❯ half a sentence the human typed\n────────\n'
# Claude Code's suggested prompt: ghost text drawn dim (SGR 2). Enter does not send it.
PROMPT_GHOST='● Done.\n\n────────\n❯ \033[2mTry "fix the tests"\033[0m\n────────\n'

t_lossless_log_keeps_arguments_whole() {
  fake_drone default kafka w2:p1
  "$HIVE" say kafka $'two words, a "quote",\na newline and --flags' > /dev/null 2>&1 || fail "say failed"
  called herdr agent prompt kafka $'two words, a "quote",\na newline and --flags' \
    || fail "the call is not in the lossless log whole: $(cat "$FAKE_HERDR_LOG.jsonl")"
}

t_say_types_the_text_into_the_drone() {
  fake_drone default kafka w2:p1
  screen w2:p1 "$PROMPT_EMPTY"
  "$HIVE" say kafka -- fix --force now > "$T/out" 2>&1 || fail "say failed: $(cat "$T/out")"
  called herdr agent prompt kafka "-- fix --force now" || fail "text not sent as one argument: $(cat "$FAKE_HERDR_LOG.jsonl")"
  assert_contains "$T/out" "say: kafka <- -- fix --force now"
  printf 'from stdin\nsecond line\n' | "$HIVE" say kafka - > "$T/stdin" 2>&1 || fail "say - failed: $(cat "$T/stdin")"
  called herdr agent prompt kafka $'from stdin\nsecond line' || fail "stdin text not sent whole"
  : | "$HIVE" say kafka - > "$T/empty" 2>&1 && fail "say with empty stdin succeeded"
  assert_contains "$T/empty" "hive: say: stdin was empty — nothing sent"
  "$HIVE" say nobody hello > "$T/unknown" 2>&1 && fail "say to an unknown drone succeeded"
  assert_contains "$T/unknown" "hive: unknown drone: nobody"
}

t_say_never_types_over_a_human() {
  fake_drone default kafka w2:p1
  screen w2:p1 "$PROMPT_TYPED"
  "$HIVE" say kafka "hello" > "$T/out" 2>&1 && fail "say typed over the human's text"
  assert_contains "$T/out" 'hive: drone kafka has unsent text in its prompt: "half a sentence the human typed"'
  [ "$(typed)" = 0 ] || fail "something was typed: $(cat "$FAKE_HERDR_LOG")"
  # A suggestion drawn dim is not the human's text.
  screen w2:p1 "$PROMPT_GHOST"
  "$HIVE" say kafka "hello" > "$T/ghost" 2>&1 || fail "the dim suggestion blocked say: $(cat "$T/ghost")"
  called herdr agent prompt kafka hello || fail "say did not send past the suggestion"
}

t_say_reports_a_dialog() {
  fake_drone default kafka w2:p1
  mkdir -p "$T/blocked"; cp "$ROOT/tests/fake-herdr/herdr" "$ROOT/tests/fake-herdr/calllog.sh" "$T/blocked/"
  # The stand-in answers agent_blocked for 'agent prompt' only.
  sed -i 's|^case "\$1 \${2:-}" in$|[ "$1 ${2:-}" = "agent prompt" ] \&\& { echo "{\\"error\\":{\\"code\\":\\"agent_blocked\\"}}" >\&2; exit 1; }\ncase "$1 ${2:-}" in|' "$T/blocked/herdr"
  PATH="$T/blocked:$PATH" "$HIVE" say kafka "hello" > "$T/out" 2>&1 && fail "say to a blocked drone succeeded"
  assert_contains "$T/out" "hive: drone kafka is stuck at a dialog — check: hive peek kafka"
}

t_clear_empties_the_prompt() {
  fake_drone default kafka w2:p1
  screen w2:p1 "$PROMPT_EMPTY"
  "$HIVE" clear kafka > "$T/clean" 2>&1 || fail "clear of a clean prompt failed"
  assert_contains "$T/clean" "clear: kafka — prompt already clean"
  [ "$(typed)" = 0 ] || fail "clear typed into a clean prompt"
  screen w2:p1 "$PROMPT_TYPED"
  screen_next w2:p1 "$PROMPT_EMPTY"
  "$HIVE" clear kafka > "$T/out" 2>&1 || fail "clear failed: $(cat "$T/out")"
  assert_contains "$T/out" 'clear: kafka — removing from the prompt: "half a sentence the human typed"'
  assert_contains "$T/out" "clear: kafka — clean"
  called herdr pane send-keys w2:p1 ctrl+u || fail "no ctrl+u: $(cat "$FAKE_HERDR_LOG")"
  # Text that survives ctrl+u is reported, not ignored.
  screen w2:p1 "$PROMPT_TYPED"
  "$HIVE" clear kafka > "$T/stuck" 2>&1 && fail "clear claimed success with the text still there"
  assert_contains "$T/stuck" 'hive: failed to clear the prompt (left over: "half a sentence the human typed")'
}

t_task_types_one_line_pointing_at_the_brief() {
  fake_drone default kafka w2:p1
  screen w2:p1 "$PROMPT_EMPTY"
  printf '# Brief: index the logs\n\n## Boundaries\n- tests only\n' > "$T/brief"
  FAKE_STATUS_AFTER_PROMPT=working "$HIVE" task kafka "$T/brief" > "$T/out" 2>&1 || fail "task failed: $(cat "$T/out")"
  local d="$HIVE_DIR/drones/kafka"
  called herdr agent prompt kafka "Read $d/brief.md and carry out the task it describes." \
    || fail "not the one-line pointer: $(cat "$FAKE_HERDR_LOG.jsonl")"
  [ "$(typed)" = 1 ] || fail "typed $(typed) times, expected one prompt"
  assert_contains "$T/out" "task: kafka <- $d/brief.md (attempt 1)"
  head -1 "$d/brief.md" | grep -qxF '# Brief: index the logs' || fail "the brief does not start with the original"
  assert_contains "$d/brief.md" "## Reporting protocol (mandatory)"
  assert_contains "$d/brief.md" "When the task is finished, WRITE a report to \`$d/report.md\`:"
  assert_contains "$d/brief.md" "    STATUS: DONE | BLOCKED | FAILED"
  assert_contains "$d/brief.md" "The report is the only channel to the coordinator — nobody reads your terminal."
}

t_task_to_a_working_drone_is_queued_once() {
  fake_drone default kafka w2:p1
  printf '# Brief\n\n## Boundaries\n- none\n' > "$T/brief"
  FAKE_AGENT_STATUS=working "$HIVE" task kafka "$T/brief" > "$T/out" 2>&1 || fail "task failed: $(cat "$T/out")"
  assert_contains "$T/out" "task: kafka is working — task queued, will run after the current turn"
  [ "$(typed)" = 1 ] || fail "typed $(typed) times into a working drone"
}

t_task_never_types_over_a_human() {
  fake_drone default kafka w2:p1
  screen w2:p1 "$PROMPT_TYPED"
  printf '# Brief\n\n## Boundaries\n- none\n' > "$T/brief"
  "$HIVE" task kafka "$T/brief" > "$T/out" 2>&1 && fail "task typed over the human's text"
  assert_contains "$T/out" 'hive: drone kafka has unsent text in its prompt: "half a sentence the human typed"'
  assert_contains "$T/out" "Sort the prompt out (hive clear kafka) and retry."
  [ "$(typed)" = 0 ] || fail "something was typed: $(cat "$FAKE_HERDR_LOG")"
}

t_wait_ends_on_reports_and_has_a_limit() {
  fake_drone default kafka w2:p1
  echo "STATUS: DONE" > "$HIVE_DIR/drones/kafka/report.md"
  timeout 20 "$HIVE" wait kafka > "$T/out" 2>&1 || fail "wait failed: $(cat "$T/out")"
  grep -qE '^kafka +w2:p1 +default +idle +DONE ' "$T/out" || fail "no status row after wait: $(cat "$T/out")"
  fake_drone default sql w3:p1
  FAKE_AGENT_STATUS=working timeout 20 "$HIVE" wait sql --timeout 0 > "$T/limit" 2>&1 || fail "wait with a limit failed"
  assert_contains "$T/limit" "wait: 0s limit reached"
  grep -qE '^sql +w3:p1 +default +working +- ' "$T/limit" || fail "no status row at the limit: $(cat "$T/limit")"
  # A blocked drone is finished too, just badly: wait returns at once with its row, long before its
  # 300 s default limit (the outer 10 s turns a wait that keeps waiting into rc 124).
  local rc
  FAKE_AGENT_STATUS=blocked timeout 10 "$HIVE" wait sql > "$T/blocked" 2>&1; rc=$?
  [ "$rc" = 0 ] || fail "wait on a blocked drone: rc $rc (124: it kept waiting)"
  grep -qE '^sql +w3:p1 +default +blocked +- ' "$T/blocked" || fail "no blocked row: $(cat "$T/blocked")"
  assert_not_contains "$T/blocked" "limit reached"
}

t_report_shows_the_report_or_says_why_not() {
  fake_drone default kafka w2:p1
  "$HIVE" report kafka > "$T/none" 2>&1 && fail "report without a report succeeded"
  assert_contains "$T/none" "no report from kafka (status: idle)"
  printf 'STATUS: DONE\n## Result\nall of it\n' > "$HIVE_DIR/drones/kafka/report.md"
  "$HIVE" report kafka > "$T/out" 2>&1 || fail "report failed"
  cmp -s "$T/out" "$HIVE_DIR/drones/kafka/report.md" || fail "report is not the file verbatim: $(cat "$T/out")"
}

t_mute_and_unmute() {
  fake_drone default kafka w2:p1
  "$HIVE" mute kafka > "$T/on" 2>&1 || fail "mute failed"
  [ -e "$HIVE_DIR/drones/kafka/.mute" ] || fail "no .mute marker"
  assert_contains "$T/on" "mute: kafka — Stop/Notification hooks silenced"
  "$HIVE" mute kafka --off > "$T/off" 2>&1 || fail "mute --off failed"
  [ ! -e "$HIVE_DIR/drones/kafka/.mute" ] || fail ".mute left after --off"
  assert_contains "$T/off" "mute: kafka — wake-ups enabled again"
  "$HIVE" mute nobody > "$T/unknown" 2>&1 && fail "mute of an unknown drone succeeded"
  assert_contains "$T/unknown" "hive: unknown drone: nobody"
}

t_peek_prints_the_screen() {
  fake_drone default kafka w2:p1
  screen w2:p1 'line one\n❯ \n'
  "$HIVE" peek kafka 5 > "$T/out" 2>&1 || fail "peek failed"
  [ "$(cat "$T/out")" = "$(printf 'line one\n❯ ')" ] || fail "peek printed: $(cat "$T/out")"
  called herdr pane read w2:p1 --source visible --lines 5 || fail "peek did not ask for 5 lines"
  "$HIVE" peek kafka > /dev/null 2>&1
  called herdr pane read w2:p1 --source visible --lines 40 || fail "peek's default is not 40 lines"
}

t_unblock_answers_each_dialog() {
  fake_drone default kafka w2:p1
  # resume: Enter takes the preselected "Resume from summary".
  screen w2:p1 '❯ 1. Resume from summary (recommended)\n  2. Resume full session as-is\n'
  screen_next w2:p1 "$PROMPT_EMPTY"
  "$HIVE" unblock kafka > "$T/resume" 2>&1 || fail "unblock resume failed: $(cat "$T/resume")"
  assert_contains "$T/resume" "unblock: kafka answered (resume dialog cleared, status: idle)"
  called herdr agent send-keys kafka enter || fail "resume: no enter"
  # trust: the default is "No, exit" — down first.
  : > "$FAKE_HERDR_LOG"; : > "$FAKE_HERDR_LOG.jsonl"
  screen w2:p1 'Do you trust this folder?\n❯ 1. No, exit\n  2. Yes, I trust this folder\n'
  screen_next w2:p1 "$PROMPT_EMPTY"
  "$HIVE" unblock kafka > "$T/trust" 2>&1 || fail "unblock trust failed: $(cat "$T/trust")"
  [ "$(grep -E '^agent send-keys' "$FAKE_HERDR_LOG" | tr '\n' '|')" = "agent send-keys kafka down|agent send-keys kafka enter|" ] \
    || fail "trust: not down then enter: $(cat "$FAKE_HERDR_LOG")"
  # consent: option 2, then Enter.
  : > "$FAKE_HERDR_LOG"
  screen w2:p1 'Bypass Permissions mode\n  1. No, exit\n  2. Yes, I accept\n'
  screen_next w2:p1 "$PROMPT_EMPTY"
  "$HIVE" unblock kafka > "$T/consent" 2>&1 || fail "unblock consent failed: $(cat "$T/consent")"
  [ "$(grep -E '^(agent send-keys|pane send-text)' "$FAKE_HERDR_LOG" | tr '\n' '|')" = "pane send-text w2:p1 2|agent send-keys kafka enter|" ] \
    || fail "consent: not '2' then enter: $(cat "$FAKE_HERDR_LOG")"
  # permission: a decision for somebody to look at, never a blind Enter.
  : > "$FAKE_HERDR_LOG"
  screen w2:p1 'Bash command\n  rm -rf build\nDo you want to proceed?\n❯ 1. Yes\n'
  "$HIVE" unblock kafka > "$T/perm" 2>&1 && fail "unblock answered a permission dialog"
  assert_contains "$T/perm" "hive: unblock: kafka waits on a PERMISSION dialog"
  [ "$(typed)" = 0 ] || fail "keys sent to a permission dialog"
  # nothing to answer
  screen w2:p1 "$PROMPT_EMPTY"
  "$HIVE" unblock kafka > "$T/none" 2>&1 && fail "unblock without a dialog succeeded"
  assert_contains "$T/none" "unblock: kafka is not stuck on a dialog hive can answer (status: idle) — nothing sent"
  [ "$(typed)" = 0 ] || fail "keys sent without a dialog"
}

t_status_of_one_drone() {
  fake_drone default kafka w2:p1
  fake_drone default sql w3:p1
  echo "STATUS: BLOCKED" > "$HIVE_DIR/drones/sql/report.md"
  "$HIVE" status sql > "$T/out" 2>&1 || fail "status sql failed"
  grep -qE '^DRONE +PANE +ACCOUNT +STATUS +REPORT +TASK$' "$T/out" || fail "no header: $(cat "$T/out")"
  grep -qE '^sql +w3:p1 +default +idle +BLOCKED +# Brief: sql$' "$T/out" || fail "no sql row: $(cat "$T/out")"
  assert_not_contains "$T/out" "kafka"
}

t_gate_verdicts_and_exit_codes() {
  local rc
  "$HIVE" gate status > "$T/s0" 2>&1; rc=$?
  [ "$rc" = 0 ] || fail "status without entries: rc $rc"
  assert_contains "$T/s0" "gate: FREE — you can enter (0 of 2 windows open)"
  assert_contains "$T/s0" "queue: empty"
  "$HIVE" gate enter "   " > "$T/e0" 2>&1; rc=$?
  [ "$rc" = 2 ] || fail "enter without a description: rc $rc"
  assert_contains "$T/e0" "gate: ENTER WITHOUT A DESCRIPTION — not recording."
  [ ! -s "$HIVE_DIR/gate.log" ] || fail "an empty enter was recorded"
  HIVE_DRONE=a "$HIVE" gate enter "--full suite, ~5 min" > "$T/e1" 2>&1 || fail "enter a failed: $(cat "$T/e1")"
  assert_contains "$T/e1" "gate: a ENTER --full suite, ~5 min"
  "$HIVE" gate status > "$T/s1" 2>&1; rc=$?
  [ "$rc" = 0 ] || fail "one of two open: rc $rc"
  assert_contains "$T/s1" "gate: FREE — you can enter (1 of 2 windows open)"
  assert_contains "$T/s1" "a ENTER --full suite, ~5 min"
  HIVE_DRONE=b "$HIVE" gate enter "second" > "$T/e2" 2>&1 || fail "enter b failed"
  assert_contains "$T/e2" "gate: entering as window 2 of 2 — already open:"
  "$HIVE" gate status > "$T/s2" 2>&1; rc=$?
  [ "$rc" = 3 ] || fail "FULL: rc $rc"
  assert_contains "$T/s2" "gate: FULL (2 of 2 windows):"
  HIVE_DRONE=c "$HIVE" gate enter "third" > "$T/e3" 2>&1; rc=$?
  [ "$rc" = 3 ] || fail "enter over capacity: rc $rc"
  assert_contains "$T/e3" "gate: REFUSED — 2 open window(s) at capacity 2:"
  HIVE_GATE_CAPACITY=1 "$HIVE" gate status > "$T/s3" 2>&1; rc=$?
  [ "$rc" = 3 ] || fail "COLLISION: rc $rc"
  assert_contains "$T/s3" "gate: COLLISION — 2 open windows over capacity 1:"
  HIVE_DRONE=a "$HIVE" gate release "done" > "$T/r1" 2>&1 || fail "release failed"
  assert_contains "$T/r1" "gate: a RELEASE done"
  "$HIVE" gate force-release b > "$T/f0" 2>&1; rc=$?
  [ "$rc" = 2 ] || fail "force-release without a reason: rc $rc"
  assert_contains "$T/f0" "gate: force-release WITHOUT A REASON — not recording."
  "$HIVE" gate force-release b "its drone is gone" > "$T/f1" 2>&1 || fail "force-release failed"
  assert_contains "$T/f1" "gate: coord CLOSED the window of drone b — its drone is gone"
  "$HIVE" gate status > "$T/s4" 2>&1; rc=$?
  [ "$rc" = 0 ] || fail "FREE: rc $rc"
  assert_contains "$T/s4" "gate: FREE — you can enter (0 of 2 windows open)"
  "$HIVE" gate bogus > "$T/u" 2>&1; rc=$?
  [ "$rc" = 2 ] || fail "unknown gate subcommand: rc $rc"
  assert_contains "$T/u" "usage: hive gate enter|release|status|queue|force-release [description]"
}

t_coord_remote_registers_the_host() {
  "$HIVE" coord --remote > "$T/none" 2>&1 && fail "coord --remote without a host succeeded"
  assert_contains "$T/none" "hive: usage: hive coord --remote <ssh-host>"
  send_coord kafka msg "waiting for you"
  "$HIVE" coord --remote coordhost > "$T/out" 2>&1 || fail "coord --remote failed"
  [ "$(cat "$HIVE_DIR/coord.remote")" = coordhost ] || fail "coord.remote: $(cat "$HIVE_DIR/coord.remote")"
  [ ! -e "$HIVE_DIR/coord.pane" ] || fail "coord.pane kept"
  assert_contains "$T/out" "coord: remote at coordhost — coord mail is forwarded over ssh"
  assert_contains "$T/out" "coord: 1 unread letter(s) waiting — run: hive inbox"
}

t_coord_reports_its_backlog() {
  send_coord kafka msg "one"
  send_coord kafka msg "two"
  "$HIVE" coord > "$T/out" 2>&1 || fail "coord failed"
  assert_contains "$T/out" "coord: 2 unread letter(s) waiting — run: hive inbox"
}

t_send_all_reaches_every_drone() {
  fake_drone default kafka w2:p1
  fake_drone default sql w3:p1
  "$HIVE" send all "stop pushing" --body "until noon" > "$T/out" 2>&1 || fail "send all failed: $(cat "$T/out")"
  assert_contains "$T/out" "send: coord -> kafka: stop pushing"
  assert_contains "$T/out" "send: coord -> sql: stop pushing"
  [ "$(letters)" = 0 ] || fail "the coordinator wrote to itself"
  [ "$(ls "$HIVE_DIR/mail/kafka" | wc -l)" = 1 ] && [ "$(ls "$HIVE_DIR/mail/sql" | wc -l)" = 1 ] || fail "not one letter each"
  # From a drone: every other drone and the coordinator, not itself.
  HIVE_DRONE=kafka "$HIVE" send all "heads up" --body "" > "$T/drone" 2>&1 || fail "send all from a drone failed"
  assert_contains "$T/drone" "send: kafka -> sql: heads up"
  assert_contains "$T/drone" "send: kafka -> coord: heads up"
  assert_not_contains "$T/drone" "-> kafka:"
  rm -rf "$HIVE_DIR/drones"
  "$HIVE" send all "anyone?" --body "" > "$T/nobody" 2>&1 || fail "send all to nobody failed"
  assert_contains "$T/nobody" "send: no recipients"
}

t_inbox_of_another_mailbox() {
  fake_drone default kafka w2:p1
  "$HIVE" send kafka "your turn" --body $'line one\nline two' > /dev/null 2>&1
  "$HIVE" inbox kafka --keep > "$T/keep" 2>&1 || fail "inbox kafka --keep failed"
  assert_contains "$T/keep" "from: coord  [message]"
  assert_contains "$T/keep" "   your turn"
  assert_contains "$T/keep" "   | line one"
  assert_contains "$T/keep" "   | line two"
  [ "$(ls "$HIVE_DIR/mail/kafka"/*.json | wc -l)" = 1 ] || fail "--keep consumed the letter"
  "$HIVE" inbox kafka > "$T/read" 2>&1 || fail "inbox kafka failed"
  assert_contains "$T/read" "   your turn"
  [ -z "$(ls "$HIVE_DIR/mail/kafka"/*.json 2>/dev/null)" ] || fail "the letter stayed in the mailbox"
  [ "$(ls "$HIVE_DIR/mail/.archive"/*.json | wc -l)" = 1 ] || fail "the letter was not archived"
  "$HIVE" inbox kafka > "$T/empty" 2>&1
  assert_contains "$T/empty" "inbox (kafka): empty"
  # A drone reads its own mailbox without naming it.
  "$HIVE" send kafka "again" --body "" > /dev/null 2>&1
  HIVE_DRONE=kafka "$HIVE" inbox > "$T/own" 2>&1
  assert_contains "$T/own" "   again"
}

t_prune_dry_run_and_without_names() {
  fake_drone default alive w2:p1
  fake_drone default gone1 w3:p1
  fake_drone default gone2 w4:p1
  FAKE_DEAD_PANES="w3:p1 w4:p1" "$HIVE" prune --dry-run > "$T/dry" 2>&1 || fail "prune --dry-run failed"
  assert_contains "$T/dry" "prune: keeping alive (idle)"
  assert_contains "$T/dry" "prune: would remove 2 dead drone(s) after archiving:"
  assert_contains "$T/dry" "  gone1"
  assert_contains "$T/dry" "  gone2"
  [ -d "$HIVE_DIR/drones/gone1" ] && [ -d "$HIVE_DIR/drones/gone2" ] || fail "the dry run removed a drone"
  [ ! -d "$HIVE_DIR/archive" ] || [ -z "$(ls -A "$HIVE_DIR/archive")" ] || fail "the dry run archived"
  FAKE_DEAD_PANES="w3:p1 w4:p1" "$HIVE" prune --purge --dry-run > "$T/drypurge" 2>&1
  assert_contains "$T/drypurge" "prune: would remove 2 dead drone(s) without archiving:"
  FAKE_DEAD_PANES="w3:p1 w4:p1" "$HIVE" prune > "$T/out" 2>&1 || fail "prune failed: $(cat "$T/out")"
  assert_contains "$T/out" "prune: removed 2 dead drone(s): gone1 gone2"
  assert_contains "$T/out" "prune: archive $HIVE_DIR/archive/prune-"
  [ -d "$HIVE_DIR/drones/alive" ] || fail "prune removed a living drone"
  [ ! -d "$HIVE_DIR/drones/gone1" ] && [ ! -d "$HIVE_DIR/drones/gone2" ] || fail "dead drones left"
  "$HIVE" prune > "$T/none" 2>&1
  assert_contains "$T/none" "prune: nothing to prune (0 dead drones)"
  rm -rf "$HIVE_DIR/drones"
  "$HIVE" prune > "$T/empty" 2>&1
  assert_contains "$T/empty" "prune: no drones"
}

t_help_without_arguments() {
  # The help's wording and layout are not contract (cobra regenerates them, plan §1.2): no arguments
  # exit 0 with a help that names the commands; an unknown command exits 1 and says so.
  "$HIVE" > "$T/out" 2>&1 || fail "hive without arguments exits non-zero"
  grep -qw spawn "$T/out" || fail "the help does not name spawn: $(head -3 "$T/out")"
  "$HIVE" no-such-command > "$T/unknown" 2>&1
  local rc=$?
  [ "$rc" = 1 ] || fail "an unknown command exits $rc, not 1"
  [ -s "$T/unknown" ] || fail "an unknown command printed nothing"
}

t_herdr_missing_from_path() {
  local rc
  PATH="$(path_without herdr)" "$HIVE" status > "$T/out" 2>&1; rc=$?
  [ "$rc" = 1 ] || fail "rc $rc"
  [ "$(cat "$T/out")" = "hive: herdr not found in PATH" ] || fail "said: $(cat "$T/out")"
}

t_watch_cadence_is_configurable() {
  HIVE_WATCH_TICK=0.2 HIVE_WATCH_BEAT=1 start_watch "$T/out"
  touch -d '-1 minute' "$HIVE_DIR/.watch-coord"
  sleep 2.5
  [ $(( $(date +%s) - $(stat -c %Y "$HIVE_DIR/.watch-coord") )) -lt 3 ] || fail "HIVE_WATCH_BEAT=1 did not refresh the heartbeat"
  send_coord kafka msg "quick"
  sleep 0.8
  assert_contains "$T/out" "quick"
}

# --- main --------------------------------------------------------------------

ORIG_PATH="$PATH"
if [ $# -gt 0 ]; then tests=("$@"); else
  mapfile -t tests < <(declare -F | awk '{print $3}' | grep '^t_')
fi
# Every test has a HOME and a HIVE_DIR of its own.
parallel 12 run "${tests[@]}"
