# tests/hc-hive/remote.sh — section 19 of test-hc-hive.sh (sourced): drones on another machine. It is
# parts 10 and 11 of the suite.
#
# The machine is the sandbox's second core (sb_machine), with a HOME, a claude and an hc-hive of its
# own; the line to it is cut by a file its --via script asks for and by ending its connect process.
echo "=== 19. drones on another machine (task --on)"
if part 11; then # a plugin with something to say at a turn's end
  ln -s "$ROOT/tests/plugins/hive-echo" "$SB/bin/hive-echo"
  echo 'HIVE_PLUGINS=echo' >"$H/hive.conf"
fi
check "a coordinator comes up" coord_up
COORD=$(json "$H/coord.json" 'd["terminal"]')
check "a second machine connects" sb_machine box
OUT=$SB/box/home/.hc-hive/from/$(sb hc server status --json | json - 'd["core"]["id"]')
FW=$SB/box/work

rbrief() { printf '# Brief %s\nRules: sandbox\n## Task\n%s\n' "$1" "$2" >"$SB/work/$1.md"; }
done_with() { echo "FAKE-RUN: printf 'STATUS: DONE\\n## Result\\n$2\\n' > $OUT/drones/$1/report.md"; }
remote() { local n=$1; shift; sb hc-hive task "$n" "$SB/work/$n.md" --on box --cwd "$FW" "$@"; }
refused() { # refused <text> <command...>
  local want=$1; shift
  [ "$1" = remote ] || set -- sb "$@"
  ! "$@" >"$SB/refusal.txt" 2>&1 && grep -q -- "$want" "$SB/refusal.txt"
}
status_of() { sb hc-hive state --json | json - '[x["status"] for f in d["fronts"] for x in f["drones"] if x["name"] == "'"$1"'"][0]'; }
state_is() { [ "$(status_of "$1")" = "$2" ]; }
known() { local s; s=$(status_of "$1") && [ "$s" != unknown ] && [ "$s" != dead ]; }
# has_letter <mailbox directory> <text>: a letter there, read or not, holds text.
has_letter() { grep -rqs --include='*.json' -- "$2" "$1"; }
# read_times <session> <text>: how many inbox listings of the session's last request show text.
read_times() { python3 -I -c '
import json, sys
last = [e for e in map(json.loads, open(sys.argv[1])) if e.get("session") == sys.argv[2] and e.get("user_texts")][-1]
print(sum(sys.argv[3] in t for t in last["user_texts"] if t.startswith("──")))' "$SB_API_LOG" "$1" "$2"; }
read_once() { [ "$(read_times "$1" "$2")" = 1 ]; }
far_sid() { json "$OUT/drones/$1/meta.json" 'd["session_id"]'; }
coord_sid() { json "$H/coord.json" 'd["session_id"]'; }
line_pids() { ps -eo pid=,args= | awk -v b="$SB/box/bin/herdr-core" '$2 == b && $3 == "connect" {print $1}'; }
cut_line() {
  mv "$SB/box/via" "$SB/box/via.on" && printf '#!/bin/sh\necho cut >&2\nexit 255\n' >"$SB/box/via" && chmod +x "$SB/box/via"
  local p
  for p in $(line_pids); do kill -9 "$p"; done
}
join_line() { mv "$SB/box/via.on" "$SB/box/via"; }
connected() { [ "$(sb hc machine ls --json | json - '[m["state"] for m in d["machines"] if m["name"] == "'"${1:-box}"'"][0]')" = connected ]; }
disconnected() { ! connected; }
# one_live <drone>: one terminal of the drone runs, there or here.
one_live() { [ "$(sb hc ls --json --label hive.drone="$1" | json - 'len(d["terminals"])')" = 1 ]; }
# carried <drone> <text>: the drone's last request holds text, and its brief once.
carried() { python3 -I -c '
import json, sys
last = [e for e in map(json.loads, open(sys.argv[1])) if e.get("session") == sys.argv[2] and e.get("tools")][-1]
sys.exit(not (any(sys.argv[4] in t for t in last["user_texts"]) and sum(t.startswith("Read ") and sys.argv[3] + "/brief.md" in t for t in last["user_texts"]) == 1))' "$SB_API_LOG" "$(far_sid "$1")" "$1" "$2"; }

# lossy <text> <command...>: the command, on a core whose answer to the first request with text is lost;
# with HOLD set, the command waits for it all the same: HOLD=never, and the core never got the request.
HOLD=
lossy() {
  local text=$1 pid rc; shift
  rm -f "$SB_RT/lossy.sock" "$SB/dropped"
  sb setsid python3 -I "$HERE/drop-answer.py" "$SB_RT/lossy.sock" "$SB_RT/herdr-core/hchive-test.sock" "$text" "$SB/dropped" $HOLD </dev/null >/dev/null 2>&1 &
  pid=$!
  wait_for 10 test -S "$SB_RT/lossy.sock"
  sb env HC_SOCKET="$SB_RT/lossy.sock" "$@"; rc=$?
  kill "$pid"
  [ -e "$SB/dropped" ] && return $rc
}
# ended_waiting <command...>: the command starts a terminal and is ended once the core's answer to that is
# held back; false when it did not wait for the answer. With HOLD=never the core has not heard of it.
ended_waiting() {
  HOLD=${HOLD:-hold} lossy terminal.run bash -c 'dropped=$1; shift; "$@" &
    while kill -0 $! && [ ! -e "$dropped" ]; do sleep 0.1; done; kill $!; wait $!' _ "$SB/dropped" "$@"
  [ $? = 143 ] # SIGTERM
}

if part 10; then
echo "--- 19a. brief, report, answer, and a second task by letter"
rbrief far1 "$(done_with far1 'far1 first')"
check "task far1 --on box" remote far1
check "its report comes to the coordinator's side" wait_for 90 grep -qs 'far1 first' "$H/drones/far1/report.md"
check "the coordinator is woken and answers" wait_for 60 acked far1
check "far1 is woken by the answer and reads it" wait_for 60 mailbox_empty_in "$OUT" far1
check "which is known here" wait_for 30 mailbox_empty far1
check "far1 is a child of the coordinator" same "$(term box/far1 'd["parent"]')" "$COORD"
check "the letter names the report here, not there" grep -qs "report: $H/drones/far1/report.md" $(grep -ls 'turn ended (report: DONE)' "$H/mail/.archive/"*-far1.json)
check "far1 runs with its machine's PATH, the outpost's hc-hive first" test "$(envof box/far1 PATH)" = "$OUT/bin:$SB/box/bin:/usr/local/bin:/usr/bin:/bin"
wait_for 60 idle box/far1
rbrief far1 "$(done_with far1 'far1 second')"
check "a second task finds far1 by its name" sb hc-hive task far1 "$SB/work/far1.md"
check "far1 runs it" wait_for 90 grep -qs 'far1 second' "$H/drones/far1/report.md"
check "the first report is kept beside" grep -q 'far1 first' "$H/drones/far1/"report.*.md
# An answer still on its way when the line is cut would be one more letter that waits here.
answers_read() { [ "$(grep -ls 'ack: report read' "$H/mail/.archive/"*-coord.json | xargs -r grep -ls "\"to\": \"$1\"" | wc -l)" = "$2" ]; }
check "the coordinator's answer to that report is read, too" wait_for 60 answers_read far1 2
check "far1 was not restarted" same "$(term box/far1 'd["address"]')" "$(json "$H/drones/far1/meta.json" 'd["terminal"]')"

echo "--- 19b. the line breaks and comes back"
rbrief far2 "FAKE-RUN: while [ ! -e $FW/go ]; do sleep 0.2; done; hc-hive send coord 'far2 while cut' --body x
$(done_with far2 'far2 first')"
check "task far2" remote far2
check "far2 works" wait_for 60 working box/far2
cut_line
check "the core notices" wait_for 30 disconnected
check "a letter to far1 waits here" sb hc-hive send far1 'to far1 while cut' --body y
touch "$FW/go"
check "far1 and far2 are unknown, not dead" test "$(status_of far1) $(status_of far2)" = "unknown unknown"
check "a task meanwhile is refused" refused 'does not answer' hc-hive task far1 "$SB/work/far1.md"
check "a third machine connects" sb_machine box2
wait_for 30 connected box2 # hc machine add may return before the link is up
check "nor does far1 move there: its mail is still on box" refused 'far1 belongs to box and stays there' hc-hive task far1 "$SB/work/far1.md" --on box2 --cwd "$SB/box2/work"
check "it goes again" sb hc machine rm box2
down_file() { ls "$H"/.link-*.down >/dev/null; }
check "the ear notices" wait_for 60 down_file
echo $(($(date +%s) - 200)) >"$(ls "$H"/.link-*.down)" # as if two minutes had passed
check "the coordinator is told" wait_for 60 read_letter hc-hive link 'machine box does not answer: far1, far2; 1 letter(s) to them not known to be read'
check "far2 finishes on its own" wait_for 60 has_file "$OUT/drones/far2/report.md"
join_line
check "the line comes back" wait_for 60 connected
check "the coordinator is told that too" wait_for 60 read_letter hc-hive link 'box answers again'
check "once each" test "$(letter_in hc-hive link 'does not answer:'):$(letter_in hc-hive link 'answers again')" = 1:1
check "far2's letter from the break is read" wait_for 60 read_letter far2 msg 'far2 while cut'
check "far2's report too" wait_for 60 acked far2
check "far1's letter as well" wait_for 60 read_once "$(far_sid far1)" 'to far1 while cut'
wait_for 60 idle hive-coord
check "no letter twice" read_once "$(coord_sid)" 'far2 while cut'
check "far1 is itself again" wait_for 30 known far1

echo "--- 19c. lost answers"
rbrief far3 "$(done_with far3 'far3 first')"
check "task far3 whose start is never confirmed finds the drone" lossy terminal.run hc-hive task far3 "$SB/work/far3.md" --on box --cwd "$FW"
check "far3 reports" wait_for 90 acked far3
check "there is one far3" test "$(sb hc ls --json --label hive.drone=far3 | json - 'len(d["terminals"])')" = 1
wait_for 60 idle box/far3; wait_for 60 mailbox_empty far3
# The record of a start whose answer was lost for good: no terminal.
python3 -I -c 'import json,sys; p=sys.argv[1]; d=json.load(open(p)); d["terminal"]=""; json.dump(d, open(p, "w"))' "$H/drones/far3/meta.json"
rbrief far3 "$(done_with far3 'far3 second')"
check "the next task finds a far3 whose start stayed unknown" sb hc-hive task far3 "$SB/work/far3.md"
check "and gives it to that one" wait_for 90 grep -qs 'far3 second' "$H/drones/far3/report.md"
wait_for 60 idle box/far3; wait_for 60 mailbox_empty far3
rbrief far7 "FAKE-RUN: hc-hive send coord 'far7 asks' --body x
$(done_with far7 'far7 first')"
check "task far7 is ended while it waits for the answer" ended_waiting hc-hive task far7 "$SB/work/far7.md" --on box --cwd "$FW"
check "far7's letter is read" wait_for 30 read_letter far7 msg 'far7 asks'
check "and its report" wait_for 60 acked far7
check "none was refused" test "$(letter_in hc-hive link 'far7')" = 0
wait_for 60 idle box/far7; wait_for 60 mailbox_empty far7
rbrief far7 "$(done_with far7 'far7 second')"
check "the next task finds far7" sb hc-hive task far7 "$SB/work/far7.md"
check "which runs it" wait_for 90 grep -qs 'far7 second' "$H/drones/far7/report.md"
wait_for 60 idle box/far7; wait_for 60 mailbox_empty far7
wait_for 60 mailbox_empty coord; wait_for 60 idle hive-coord
check "the coordinator goes, and its ear with it" sb hc kill hive-coord
check "far3 writes to it" sb_on box env HIVE_DIR="$OUT" HIVE_DRONE=far3 "$OUT/bin/hc-hive" send coord 'far3 after the ear' --body x
check "send in an exchange whose answer is lost" lossy 'outpost link' hc-hive send far3 'to far3, answer lost' --body y
check "coord-start" coord_up
COORD=$(json "$H/coord.json" 'd["terminal"]')
check "far3's letter is read" wait_for 60 read_letter far3 msg 'far3 after the ear'
check "far3 has read its own" wait_for 60 mailbox_empty far3
check "each once" eval 'wait_for 30 read_once "$(coord_sid)" "far3 after the ear" && wait_for 30 read_once "$(far_sid far3)" "to far3, answer lost"'
check "nothing is left in the outbox there" wait_for 30 mailbox_empty_in "$OUT" .out

echo "--- 19d. opencode and codex drones there"
mkdir -p "$SB/box/home/.config/opencode" "$H/text"
cat >"$SB/box/home/.config/opencode/opencode.json" <<EOF
{"providers": {"standin": {"name": "standin", "package": "@ai-sdk/anthropic",
  "settings": {"baseURL": "http://127.0.0.1:$SB_PORT/v1", "apiKey": "$SB_KEY"}, "models": {"fake-1": {"name": "fake"}}}}}
EOF
cx_home "$SB/box/home/.codex"; cx_home "$SB/box/home/.codex-gone" out
echo 'MARK-SITE: what this side adds' >"$H/text/drone.system_prompt.md"
echo 'MARK-THERE: the rules of that machine' >"$SB/box/claude/CLAUDE.md"
rbrief none 'FAKE-RUN: true'
check "opencode without a model" refused 'needs a model' remote none --engine opencode
check "a model opencode does not take" refused 'takes <provider>/<model>' remote none --engine opencode --model fake-1
check "a model codex does not take" refused 'a Claude model' remote none --engine codex --model opus
check "a codex account logged out there" refused "codex account 'gone' is logged out" remote none --engine codex --account gone
mv "$SB/box/bin/codex" "$SB/box/codex.away"
check "no codex there" refused 'codex is not on PATH' remote none --engine codex --model fake-1
mv "$SB/box/codex.away" "$SB/box/bin/codex"
check "nothing of it is here" test ! -e "$H/drones/none"
rbrief lost 'FAKE-RUN: true'
check "task lost, on a model opencode does not know" remote lost --engine opencode --model standin/nope
# The longest name there is: the paths of its sockets are too long where it lives.
CX=cx-whose-name-is-as-long-as-can
for d in ox $CX; do rbrief $d "$(done_with $d "$d first")"; done
check "task ox on opencode" sb env 'HIVE_OPENCODE_DENY=terraform apply*' hc-hive task ox "$SB/work/ox.md" --on box --cwd "$FW" --engine opencode --model standin/fake-1
check "task cx on codex" remote $CX --engine codex --model fake-1
says() { python3 -I -c 'import json,sys; r=[e for e in map(json.loads,open(sys.argv[1])) if e.get("session")==sys.argv[2] and e.get("tools")]; print(eval(sys.argv[3]))' "$SB_API_LOG" "$(far_sid "$1")" "$2"; }
for d in ox $CX; do
  check "$d reports, and the coordinator answers" wait_for 90 acked $d
  check "$d reads the answer" wait_for 60 mailbox_empty $d
  check "$d is a child of the coordinator" same "$(term box/$d 'd["parent"]')" "$(json "$H/coord.json" 'd["terminal"]')"
  check "$d has the protocol, this side's text and that machine's rules" test "$(says $d 'r[0]["protocol_of"], r[0]["marks"], r[0]["model"]')" = "(['$d'], ['MARK-SITE', 'MARK-THERE'], 'fake-1')"
  wait_for 60 idle box/$d
done
ox_denies() { tr '\0' '\n' <"/proc/$(term box/ox 'd["pid"]')/environ" | grep '^OPENCODE_CONFIG_CONTENT' | grep -q 'terraform apply'; }
check "ox denies what its task said" ox_denies
check "a task without that is refused" refused 'another HIVE_OPENCODE_DENY.*hc kill box/ox' hc-hive task ox "$SB/work/ox.md"
sb_on box env HIVE_DIR="$OUT" HC_HIVE_ROLE=drone HIVE_DRONE=$CX HC_TERMINAL_ID="$(json "$OUT/drones/$CX/meta.json" 'd["terminal"]')" \
  "$OUT/bin/hc-hive" hook drone-event decision <<<'{"tool_input": {"description": "may cx do it?"}}'
check "a decision cx needs is asked of the coordinator" wait_for 60 read_letter $CX decision 'needs a decision: may cx do it'
rbrief $CX "$(done_with $CX 'cx second')"
check "a second task for cx, by letter" sb hc-hive task $CX "$SB/work/$CX.md"
check "cx runs it" wait_for 90 grep -qs 'cx second' "$H/drones/$CX/report.md"
wait_for 60 idle box/$CX; wait_for 60 mailbox_empty $CX
check "the unknown model is reported" wait_for 60 read_letter lost done 'opencode knows no model standin/nope'
check "and lost takes no other brief before that one" refused 'has not taken its brief yet' hc-hive task lost "$SB/work/lost.md"
declare -A WAS
for d in ox $CX; do
  WAS[$d]=$(far_sid $d)
  check "$d dies alone" kill -9 "$(term box/$d 'd["pid"]')"
done
for d in ox $CX; do
  check "$d is revived, and the coordinator told" wait_for 90 read_letter $d died 'revived in box/'
  wait_for 60 idle box/$d
  check "a letter for $d" sb hc-hive send $d "to $d after its death" --body x
  check "which it reads in its conversation" wait_for 60 carried $d "to $d after its death"
  wait_for 60 idle box/$d
  check "hc kill $d" sb hc kill box/$d
  check "a revive by hand" sb hc-hive revive $d
  wait_for 60 idle box/$d
  check "a letter for $d" sb hc-hive send $d "to $d after its revive" --body x
  check "which it reads there too" wait_for 60 carried $d "to $d after its revive"
  check "$d has the session it began with" same "$(far_sid $d)" "${WAS[$d]}"
  check "and runs once" one_live $d
done
check "ox still denies what its task said" ox_denies
wait_for 60 idle box/ox; wait_for 60 idle box/$CX
check "the core there stops" sb_on box hc server stop
check "and starts" sb_on box hc server start
wait_for 60 connected
for d in ox $CX; do
  check "$d comes back" wait_for 60 idle box/$d
  check "a letter for $d" sb hc-hive send $d "to $d after the restart" --body x
  check "which it reads in its conversation" wait_for 60 carried $d "to $d after the restart"
done

fi # part 10

if part 11; then
echo "--- 19e. drones that end"
rbrief fast "FAKE-RUN: while [ ! -e $FW/gofast ]; do sleep 0.2; done; hc-hive send coord 'fast asks' --body x
$(done_with fast 'fast first')
FAKE-RUN: sleep 600"
check "task fast is ended while it waits for the answer" ended_waiting hc-hive task fast "$SB/work/fast.md" --on box --cwd "$FW"
check "the coordinator goes too" sb hc kill hive-coord
check "nobody here knows fast's terminal" test -z "$(json "$H/drones/fast/meta.json" 'd["terminal"]')"
touch "$FW/gofast"
check "fast reports" wait_for 60 has_file "$OUT/drones/fast/report.md"
check "and is killed there" sb_on box hc kill fast
# Long after its start, somebody looks before its mail was fetched: a task, refused for its directory. The
# record is as v0.1.11 wrote it, without the start's id.
python3 -I -c 'import json,sys; p=sys.argv[1]; d=json.load(open(p)); d["started"]="2026-01-01T00:00:00Z"; del d["start_id"]; json.dump(d, open(p, "w"))' "$H/drones/fast/meta.json"
check "a look at it" refused 'needs --cwd' hc-hive task fast "$SB/work/fast.md" --cwd work
check "coord-start" coord_up
check "fast's letter is read" wait_for 30 read_letter fast msg 'fast asks'
check "its report came" grep -qs 'fast first' "$H/drones/fast/report.md"
check "nothing is left there" wait_for 30 mailbox_empty_in "$OUT" .out
check "and nobody says it died" test "$(letter_in fast died .)" = 0
rbrief far1 "$(done_with far1 'far1 first')"
check "task far1" remote far1
check "far1 reports, with the plugin's note in the letter" wait_for 90 read_letter far1 done 'turn ended (report: DONE, echo saw drone.turn_ended)'
check "told once" test "$(letter_in far1 done 'report: DONE')" = 1
rbrief far4 'FAKE-RUN: sleep 600'
check "task far4" remote far4
check "far4 works" wait_for 60 working box/far4
check "hc kill box/far4" sb hc kill box/far4
check "the coordinator is told far4 died without a report" wait_for 60 read_letter far4 died 'died without a report'
rbrief near 'FAKE-RUN: sleep 600'
check "a drone here" sb hc-hive task near "$SB/work/near.md"
check "which works" wait_for 60 working near
frozen=$(line_pids)
check "the line freezes, and nobody notices yet" kill -STOP $frozen
# far4 as a start that was never answered, long ago: every look asks box for its mail.
python3 -I -c 'import json,sys; p=sys.argv[1]; d=json.load(open(p)); d.update(terminal="", session_id="0"*8, started="2026-01-01T00:00:00Z"); json.dump(d, open(p, "w"))' "$H/drones/far4/meta.json"
check "the drone here is killed" sb hc kill near
near_died() { [ "$(letter_in near died 'died without a report')" = 1 ]; }
check "the coordinator is told without waiting for box" wait_for 8 near_died
kill -CONT $frozen
check "and of far4 once box answers" wait_for 90 read_letter far4 died 'it never started, or is gone again'
wait_for 60 connected
rbrief far5 "FAKE-RUN: while [ ! -e $FW/go5 ]; do sleep 0.2; done
$(done_with far5 'far5 first')
FAKE-RUN: sleep 600"
check "task far5" remote far5
check "far5 works" wait_for 60 working box/far5
check "the coordinator goes, and its ear with it" sb hc kill hive-coord
touch "$FW/go5"
check "far5 reports while nobody listens" wait_for 60 has_file "$OUT/drones/far5/report.md"
check "and is killed there" sb_on box hc kill far5
check "coord-start, whose first look finds far5 dead" coord_up
ended_here() { [ -s "$H/drones/$1/.ended" ]; }
check "its end is seen here" wait_for 60 ended_here far5
check "its report came" grep -q 'far5 first' "$H/drones/far5/report.md"
check "and no letter of its death" test "$(letter_in far5 died .)" = 0
rbrief far6 'FAKE-RUN: sleep 600'
check "task far6" remote far6
check "far6 works" wait_for 60 working box/far6
far6_sid=$(far_sid far6)
to_far6() { sb hc-hive send far6 "$1" --body x && wait_for 60 carried far6 "$1" && same "$(far_sid far6)" "$far6_sid" && one_live far6; }
check "a revive while it works is refused" refused 'far6 is working' hc-hive revive far6
check "its Claude Code is killed alone" kill -9 "$(term box/far6 'd["pid"]')"
check "the coordinator is told it was revived" wait_for 90 read_letter far6 died 'revived in box/'
wait_for 60 idle box/far6
check "far6 goes on in its conversation" to_far6 'far6 after its death'
wait_for 60 idle box/far6
check "its Claude Code is killed again" kill -9 "$(term box/far6 'd["pid"]')"
check "that is told, and no more" wait_for 90 read_letter far6 died 'died again after a revive, not revived'
check "far6 is dead" state_is far6 dead
check "after one revive" test "$(letter_in far6 died 'revived in')" = 1
check "a revive by hand" sb hc-hive revive far6
wait_for 60 idle box/far6
check "brings it back in its conversation" to_far6 'far6 by hand'
check "hc kill box/far6" sb hc kill box/far6
check "somebody else takes its name there" sb_on box hc run --bg --no-parent --name far6 sleep 600
check "a revive the core refuses" refused 'revive: box: ' hc-hive revive far6
check "far6 is still the one that ended" state_is far6 dead
sb_on box hc kill far6 >/dev/null
check "a revive whose answer is lost finds the drone" lossy terminal.run hc-hive revive far6
wait_for 60 idle box/far6
check "in its conversation" to_far6 'far6 after a lost answer'
wait_for 60 idle box/far6
check "a revive of the idle far6 is ended while it waits for the answer" ended_waiting hc-hive revive far6
check "far6 hears of a letter all the same" to_far6 'far6 after a revive cut short'
wait_for 60 idle box/far6
never() { local HOLD=never; ended_waiting "$@"; }
check "a revive of it is ended before the core heard of the start" never hc-hive revive far6
check "nothing runs" eval '! one_live far6'
check "and another waits for the answer" refused 'has not been answered yet' hc-hive revive far6
python3 -I -c 'import json,sys; p=sys.argv[1]; d=json.load(open(p)); d["started"]="2026-01-01T00:00:00Z"; json.dump(d, open(p, "w"))' "$H/drones/far6/meta.json"
check "two minutes later it brings far6 back" sb hc-hive revive far6
check "the coordinator was told that it had not started" test "$(letter_in far6 died 'it never started, or is gone again')" = 1
wait_for 60 idle box/far6
check "in the conversation it had" to_far6 'far6 after a start that never was'
wait_for 60 idle box/far6
wait_for 60 idle box/far1
check "a revive of far1, which has reported, is ended the same way" never hc-hive revive far1
python3 -I -c 'import json,sys; p=sys.argv[1]; d=json.load(open(p)); d["started"]="2026-01-01T00:00:00Z"; json.dump(d, open(p, "w"))' "$H/drones/far1/meta.json"
check "another brings it back" sb hc-hive revive far1
check "and the coordinator was told of the first, though there is a report" test "$(letter_in far1 died 'not back after its revive')" = 1
wait_for 60 idle box/far1
mkdir "$SB/box/home/.claude-share" "$SB/box/home/.claude-alone"
for a in share alone; do echo '{}' >"$SB/box/home/.claude-$a/.credentials.json"; sb_seed "$SB/box/home/.claude-$a" "$SB/box/home/.claude-$a/.claude.json"; done
ln -s "$SB/box/claude/projects" "$SB/box/home/.claude-share/projects"
far6_at=$(term box/far6 'd["address"]')
check "a revive onto an account there that does not see its session" refused 'does not see session' hc-hive revive far6 --account alone
check "leaves it where it runs, on record by now" same "$(json "$H/drones/far6/meta.json" 'd["terminal"]')" "$far6_at"
check "a revive onto one that does" sb hc-hive revive far6 --account share
wait_for 60 idle box/far6
check "goes on there" to_far6 'far6 on another account'
check "with that account's directory, on record here" test "$(envof box/far6 CLAUDE_CONFIG_DIR) $(json "$H/drones/far6/meta.json" 'd["account"]')" = "$SB/box/home/.claude-share share"

echo "--- 19f. refusals change nothing"
sums() { cat "$H/drones/far4/brief.md" "$OUT/drones/far4/brief.md" "$H/drones/far5/report.md" "$OUT/drones/far5/report.md" | sha256sum; ls "$H/drones" "$H/drones/far5" "$OUT/drones/far5"; }
check "no --cwd" refused 'needs --cwd' hc-hive task new "$SB/work/far1.md" --on box
check "a directory that is not there" refused "no directory $FW/none there" hc-hive task far5 "$SB/work/far1.md" --cwd "$FW/none"
check "a machine hc does not have" refused 'no machine "nobox"; this core has: box' hc-hive task new "$SB/work/far1.md" --on nobox --cwd "$FW"
check "--on for a drone that runs here" eval 'rbrief near "FAKE-RUN: true"; sb hc-hive task near "$SB/work/near.md" && wait_for 60 idle near && refused "near belongs to this machine" hc-hive task near "$SB/work/near.md" --on box --cwd "$FW"'
before=$(sums)
real=$(readlink "$SB/box/bin/claude"); rm "$SB/box/bin/claude"
check "no claude there" refused 'no claude in PATH there' hc-hive task far5 "$SB/work/far1.md"
printf '#!/bin/sh\nexec env -u ANTHROPIC_API_KEY %s "$@"\n' "$real" >"$SB/box/bin/claude"; chmod +x "$SB/box/bin/claude"
check "no login there" refused 'is not logged in there' hc-hive task far5 "$SB/work/far1.md"
ln -sf "$real" "$SB/box/bin/claude"
sb_ask_bypass "$SB/box/home/.claude-alone"
check "nobody accepted the bypass mode there" refused "on account alone: run CLAUDE_CONFIG_DIR=$SB/box/home/.claude-alone claude" hc-hive task far5 "$SB/work/far1.md" --account alone
cut_line; wait_for 30 disconnected
check "a machine that does not answer" refused 'does not answer' hc-hive task far5 "$SB/work/far1.md"
check "nor a revive" refused 'does not answer' hc-hive revive far5
join_line; wait_for 60 connected
check "briefs and reports are as they were" test "$(sums)" = "$before"

echo "--- 19g. the machine's own hc-hive, and letters that are not its drones'"
check "box starts a coordinator of its own" sb_on box hc-hive coord-start
printf -- '- Work only inside the sandbox.\n' >"$SB/box/herdr-hive/rules/sandbox.md"
rbrief own "FAKE-RUN: printf 'STATUS: DONE\\n' > $SB/box/hc-hive/drones/own/report.md"
check "and a drone of its own" sb_on box hc-hive task own "$SB/work/own.md" --cwd "$FW"
check "whose report goes to box's coordinator" wait_for 90 acked_in "$SB/box/hc-hive" own
check "not to this one" test "$(letter_in own done .)" = 0
check "the name own is taken for a drone of this one" refused 'box has a terminal own already' hc-hive task own "$SB/work/own.md" --on box --cwd "$FW"
check "and nothing of far1's went to box's" test -z "$(ls -d "$SB/box/hc-hive/drones/far1" "$SB/box/hc-hive/mail/"*/*-far1.json 2>/dev/null)"
forged() { printf '{"ts":"","from":"%s","to":"coord","kind":"msg","subject":"%s","body":""}' "$2" "$3" >"$OUT/mail/.out/.f" && mv "$OUT/mail/.out/.f" "$OUT/mail/.out/$(date +%s%N)-$1.json"; }
forged near near 'forged as near'; forged far1 coord 'forged as coord'
check "a letter in the name of a drone that is not there is refused" wait_for 60 read_letter hc-hive link 'refused a letter from box: .*near.* is no drone of this front there'
check "one signed by somebody else than its file says too" wait_for 60 read_letter hc-hive link 'far1 wrote as'
told_ghost() { [ "$(letter_in hc-hive link 'a letter from .*ghost.* waits on box')" = 1 ]; }
kept() { ls "$OUT/mail/.out/"*-ghost.json >/dev/null; }
echo '{}' >"$OUT/mail/.out/stray.json"; echo '{}' >"$OUT/mail/.out/1234567890123456-"$'\xff'.json; mkdir "$OUT/mail/.out/1234567890123456-far1.json"
forged ghost ghost 'forged as ghost'
check "one from a drone nobody has on record is told about" wait_for 60 told_ghost
sleep 3 # many exchanges, if they were news each time
check "once, and it stays there" eval 'told_ghost && kept'
check "what is no letter, by its name or as a file, is left alone, and holds up nothing" test "$(letter_in hc-hive link 'no letter')" = 0
rm -r "$OUT/mail/.out/"*-ghost.json "$OUT/mail/.out/stray.json" "$OUT/mail/.out/1234567890123456-"*
check "neither is delivered" test "$(grep -ls 'forged as' "$H/mail/coord/"*.json "$H/mail/.archive/"*.json 2>/dev/null | wc -l)" = 0
check "a drone there writes to one here" sb_on box env HIVE_DIR="$OUT" HIVE_DRONE=far1 "$OUT/bin/hc-hive" send near 'from far1 to near' --body x
check "which reads it" wait_for 60 has_letter "$H/mail/.archive" 'from far1 to near'
check "and to one there is not" sb_on box env HIVE_DIR="$OUT" HIVE_DRONE=far1 "$OUT/bin/hc-hive" send nobody 'to nobody' --body x
check "which it is told" wait_for 60 has_letter "$OUT/mail/.archive" 'no drone nobody'

mv "$OUT/bin/hc-hive" "$OUT/bin/real"
printf '#!/bin/bash\n[ "$2" = prepare ] || exec "%s" "$@"\n"%s" "$@" | sed s/\\"far9\\"/\\"near\\"/g\n' "$OUT/bin/real" "$OUT/bin/real" >"$OUT/bin/hc-hive"; chmod +x "$OUT/bin/hc-hive"
near=$(cat "$H/drones/near/meta.json")
rbrief far9 'FAKE-RUN: true'
check "task far9, which box answers for as if it were near" remote far9
check "near's record is untouched" same "$(cat "$H/drones/near/meta.json")" "$near"
check "far9 has its own" same "$(json "$H/drones/far9/meta.json" 'd["name"] + " " + d["terminal"]')" "far9 $(term box/far9 'd["address"]')"
mv "$OUT/bin/real" "$OUT/bin/hc-hive"
sb hc kill box/far9 >/dev/null

echo "--- 19h. a machine under a new name"
check "hc machine rename" sb hc machine rename box crate
check "far1 is found there" wait_for 60 known far1
check "and reads a letter" eval 'sb hc-hive send far1 "after the rename" --body x && wait_for 60 mailbox_empty far1 && wait_for 30 read_once "$(far_sid far1)" "after the rename"'
check "a machine taken away" sb hc machine rm crate
check "is told at once" wait_for 60 read_letter hc-hive link 'is gone from hc'
fi # part 11
