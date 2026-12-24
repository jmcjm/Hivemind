# tests/hc-hive/rename.sh — section 23 of test-hc-hive.sh (sourced): a drone gets another name (hc-hive
# rename).
echo "=== 23. rename: a live drone gets another name, whole or not at all"
D=$H/drones GATE=$SB/herdr-hive
cx_home "$SB/home/.codex"
rtask() { # rtask <drone> <brief line> [task options]
  local n=$1; printf '# Brief %s\nRules: sandbox\n## Task\n%s\n' "$n" "$2" >"$SB/work/$n.md"; shift 2
  sb hc-hive task "$n" "$SB/work/$n.md" "$@"
}
refused() { # refused <text> <command...>: fails in the sandbox and says text
  local want=$1; shift
  ! sb "$@" >"$SB/refusal.txt" 2>&1 && grep -q -- "$want" "$SB/refusal.txt" || { cat "$SB/refusal.txt"; return 1; }
}
sid() { json "$D/$1/meta.json" 'd["session_id"]'; }
place() { term "$1" 'd["name"]+" "+d["parent"]+" "+d["labels"]["hive.drone"]+" "+d["state"]'; }
got() { grep -lqs "$2" "$H/mail/.archive/"*-"$1".json; } # got <sender> <text>: somebody has read such a letter
check "a coordinator comes up" coord_up
COORD=$(json "$H/coord.json" 'd["terminal"]')
check "task ra, which reports" rtask ra "FAKE-RUN: printf 'STATUS: DONE\\n' > $D/ra/report.md"
check "task rwork, one long turn" rtask rwork 'FAKE-RUN: sleep 500'
check "task rbg, with a background shell" rtask rbg 'FAKE-BG: sleep 500'
check "task rcx, the same on codex, which does not report it" rtask rcx 'FAKE-BG: sleep 500' --engine codex
check "ra has reported, and the coordinator has answered" eval 'wait_for 90 acked ra && wait_for 60 idle ra && wait_for 60 mailbox_empty ra'
check "rwork works" wait_for 60 working rwork
rbg_waits() { term rbg 'd["status"].get("msg", "")' | grep -q 'still running'; }
check "rbg waits" wait_for 60 rbg_waits
in_state() { [ "$(term "$1" '(d.get("status") or {}).get("state")')" = "$2" ]; }
check "rcx is done" wait_for 60 in_state rcx "done"

check "a drone in its turn is not renamed" refused "in the middle of a turn" hc-hive rename rwork rw2
check "nor moved" refused "unknown front" hc-hive move rwork nosuch
check "nor one with a background shell" refused "background work: 1 shell still running" hc-hive rename rbg rb2
check "  also on codex" refused "background work: .*sleep 500" hc-hive rename rcx rcx2
check "nor to a name that another drone has" refused "there is a drone rbg" hc-hive rename ra rbg
check "  or the coordinator" refused "coordinator's terminal name" hc-hive rename ra hive-coord
check "they all run on" test "$(place rwork) $(place rbg)" = "rwork $COORD rwork live rbg $COORD rbg live"

g() { git -c user.name=t -c user.email=t@example.invalid -c init.defaultBranch=main "$@" >/dev/null 2>&1; }
g init --bare "$SB/origin"; g clone "$SB/origin" "$SB/repo"; g -C "$SB/repo" commit --allow-empty -m one; g -C "$SB/repo" push -u origin HEAD
mkdir "$SB/trees"; g -C "$SB/repo" worktree add "$SB/trees/ra-fix"
check "ra enters the gate" sb env HIVE_DRONE=ra hc-hive gate enter 'tests, ~5 min'
session=$(sid ra)
files() { (cd "$D/ra" && md5sum brief.md prompt.md report.md && stat -c '%n %Y' brief.md report.md); }
before=$(files)
mv "$GATE/gate.queue" "$SB/queue" 2>/dev/null; mkdir "$GATE/gate.queue" # a step in the middle cannot be done
check "a rename that fails halfway says so" refused "ra is as it was" hc-hive rename ra rb
rmdir "$GATE/gate.queue"
check "  and leaves every file as it was" test "$(files)" = "$before" -a ! -e "$D/rb"
check "  and the drone in its conversation" wait_for 60 back ra
check "  under its name and coordinator" test "$(place ra)" = "ra $COORD ra live"
check "the queue" sb hc-hive gate queue set rwork ra
wait_for 60 idle ra
check "rename ra rb" sb hc-hive rename ra rb
check "the drone goes on in its conversation, by its new name" test "$(place rb) $(sid rb)" = "rb $COORD rb live $session"
check "  its files name the new place, not the old one" test ! -e "$D/ra" -a -z "$(grep -l "$D/ra/" "$D/rb/"{meta.json,brief.md,prompt.md})"
check "  its environment too" test "$(envof rb HIVE_DRONE)" = rb
check "its gate window is under the new name" grep -q ' rb ENTER tests, ~5 min' <<<"$(sb hc-hive gate status)"
check "  and only there" test "$(sb hc-hive gate status | grep -c ' ra ENTER')" = 0
check "so is its place in the queue" grep -qx rb "$GATE/gate.queue"
check "it is told" wait_for 60 got coord "your name is rb now"
check "a letter to the old name" sb hc-hive send ra 'to the old name' --body x
check "  reaches it" wait_for 60 got coord 'to the old name'
turns() { [ "$(letter_in "$1" done 'turn ended')" -ge 1 ]; }
check "  and its turn letters come from the new one" wait_for 60 turns rb
check "nobody died" test "$(letter_in ra died ''):$(letter_in rb died '')" = 0:0
check "rename --force ends a turn" sb hc-hive rename rwork rw2 --force
check "  and the drone goes on" test "$(place rw2)" = "rw2 $COORD rw2 live"
cxsid=$(sid rcx)
check "codex goes on in its thread too" sb hc-hive rename rcx rcx2 --force
check "  under the new name" eval 'wait_for 60 idle rcx2 && test "$(place rcx2) $(sid rcx2)" = "rcx2 $COORD rcx2 live $cxsid"'
check "  and hears the letter" wait_for 60 mailbox_empty rcx2
wait_for 60 idle rb
check "hc kill rb" sb hc kill rb
check "a drone that does not run gets a name, too" sb hc-hive rename rb rc
printf 'HIVE_CLEAN_TMP_DAYS=0\nHIVE_CLEAN_WORKTREES=%s\n' "$SB/trees" >"$H/hive.conf"
check "clean finds what it left under its names" eval 'test -d "$H/tmp/ra" && sb hc-hive clean --apply >"$SB/clean.txt" && test ! -e "$SB/trees/ra-fix" -a ! -e "$H/tmp/ra" -a ! -e "$H/tmp/rb"'
: >"$H/hive.conf"
