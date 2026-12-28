# tests/hc-hive/rename.sh — section 23 of test-hc-hive.sh (sourced): a drone gets another name (hc-hive
# rename), and a Claude Code that somebody started becomes a drone (hc-hive adopt).
echo "=== 23. rename: a live drone gets another name, whole or not at all"
D=$H/drones GATE=$SB/herdr-hive
cx_home "$SB/home/.codex"
# codex as npm installs it: a script that starts the real one, so the process has the interpreter's name.
real=$(readlink -f "$SB/bin/codex"); rm "$SB/bin/codex"
printf '#!/usr/bin/env python3\nimport subprocess, sys\nsys.exit(subprocess.call(["%s"] + sys.argv[1:]))\n' "$real" >"$SB/bin/codex"; chmod +x "$SB/bin/codex"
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
check "task rci, which reports, on codex" rtask rci "FAKE-RUN: printf 'STATUS: DONE\\n' > $D/rci/report.md" --engine codex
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
titled() { [ "$(term "$1" 'd["title"]')" = "$1" ]; }
check "  and its title" wait_for 30 titled rb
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
check "an idle codex drone needs no --force" eval 'wait_for 60 acked rci && wait_for 60 idle rci && wait_for 60 mailbox_empty rci && wait_for 60 idle rci && sb hc-hive rename rci rcj'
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

echo "=== 23b. adopt: somebody's Claude Code becomes a drone"
mkdir "$SB/work/long"; cp "$SB/work/rwork.md" "$SB/work/long/brief.md"
sb_account alt; sb_trust "$SB/work" "$SB/home/.claude-alt/.claude.json"
check "a person starts Claude Code in a terminal" sb hc run --bg --name mine --cwd "$SB/work" --no-parent -- claude --model opus 'first words of the person'
check "another types it into a shell, on another account" sb hc run --bg --name shell --cwd "$SB/work" --no-parent -- bash --norc
sb hc send shell "CLAUDE_CONFIG_DIR=$SB/home/.claude-alt claude 'words in the shell'" >/dev/null
check "a third gives it a long turn" sb hc run --bg --name long --cwd "$SB/work" --no-parent -- claude --dangerously-skip-permissions "Read $SB/work/long/brief.md and carry out the task it describes."
check "a fourth gives it settings of its own" sb hc run --bg --name own --cwd "$SB/work" --no-parent -- claude --settings '{}' 'words with settings'
spoke() { grep -q "$1" "$SB_API_LOG"; }
check "they have talked" eval 'wait_for 60 spoke "first words" && wait_for 60 spoke "words in the shell" && wait_for 60 spoke "with settings" && for t in mine shell own; do wait_for 60 idle $t; done'
sb hc send mine '/model haiku' >/dev/null
switching() { sb hc read mine | grep -q "$1"; }
check "the first one's person changes the model" eval 'wait_for 20 switching "Switch model" && sb hc keys mine enter >/dev/null && wait_for 20 switching "Set model to Haiku"'
sb hc send mine 'words to the other model' >/dev/null
check "  and goes on with it" eval 'wait_for 60 spoke "words to the other model" && wait_for 60 idle mine'
MINE=$(term mine 'd["address"]') SHELL_T=$(term shell 'd["address"]')
check "a drone cannot be adopted" refused "is a drone of front default already" hc-hive adopt x1 rbg
check "nor a terminal without Claude Code" refused "runs no Claude Code" hc-hive adopt x1 "$(sb hc run --bg --no-parent --json -- sleep 500 | json - 'd["address"]')"
check "nor a session in its turn" eval 'wait_for 60 working long && refused "in the middle of a turn" hc-hive adopt x1 long'
check "nor one started with flags a drone cannot keep" refused "started with --settings" hc-hive adopt x1 own
check "none of that left anything" test ! -e "$D/x1" -a "$(term long 'd["state"]')$(term own 'd["state"]')" = livelive
check "adopt am mine" sb hc-hive adopt am mine
check "it is a drone under the coordinator" test "$(place am)" = "am $COORD am live"
check "  the old terminal is gone" test "$(term "$MINE" 'd["state"]')" = finished
wait_for 60 back am
check "  it has a drone's settings and permissions" grep -q -- "--dangerously-skip-permissions .*--settings $H/drone-settings.json .*--resume $(sid am)" <<<"$(fg_argv am)"
check "it is told, and reads it" wait_for 60 got coord 'you are drone am now'
check "  in the conversation it had" wait_for 60 history 'you are drone am now' 'first words of the person'
model_of() { python3 -I -c '
import json, sys
print([r["model"] for r in map(json.loads, open(sys.argv[1])) if any(sys.argv[2] in t for t in r.get("user_texts") or [])][-1])' "$SB_API_LOG" "$1"; }
check "  on the model it had last" grep -q haiku <<<"$(model_of 'you are drone am now')"
check "its turn letter reaches the coordinator" wait_for 60 turns am
wait_for 60 idle am
check "it takes a task" rtask am "FAKE-RUN: printf 'STATUS: DONE\\n' > $D/am/report.md"
check "  and reports" wait_for 90 acked am
check "  the first brief it gets" eval 'wait_for 60 idle am && wait_for 60 mailbox_empty am'
check "hc kill am" sb hc kill am
check "it can be revived like any drone" sb hc-hive revive am
check "  in its conversation" wait_for 60 back am
check "adopt as, from the shell" sb hc-hive adopt as shell
check "  on the account it had" test "$(json "$D/as/meta.json" 'd["account"]') $(envof as CLAUDE_CONFIG_DIR)" = "alt $SB/home/.claude-alt"
shell_front() { [ "$(term "$SHELL_T" 'd["state"]+" "+(d["foreground"] or {}).get("name", "")')" = "live bash" ]; }
check "  and the shell stays" wait_for 20 shell_front || term "$SHELL_T" 'd["state"], d["foreground"], d["argv"]'
check "  it hears the letter" eval 'wait_for 60 idle as && wait_for 60 mailbox_empty as'
check "adopt --force takes the one with settings, and says what is gone" grep -q 'without --settings' <<<"$(sb hc-hive adopt ao own --force)"
frozen=$(sb hc run --bg --name slow --cwd "$SB/work" --no-parent -- bash --norc >/dev/null; sb hc send slow "claude 'words of the slow one'" >/dev/null
  wait_for 60 spoke "words of the slow one" && wait_for 60 idle slow && term slow 'd["foreground"]["pid"]')
# Its shell is stopped first: it would take the terminal back from a stopped job, and adopt would find no Claude Code.
slow_sh=$(term slow 'd["pid"]')
stopped() { grep -q '^State:.T' "/proc/$1/status"; }
check "one that does not end in time" eval 'kill -STOP "$slow_sh" && wait_for 20 stopped "$slow_sh" && kill -STOP "$frozen" && wait_for 20 stopped "$frozen"'
check "  is on record, and adopt says how it comes back" refused "revive az brings it back" hc-hive adopt az slow
kill -CONT "$slow_sh"
slow_front() { [ "$(term slow '(d["foreground"] or {}).get("pid")')" = "$slow_sh" ]; }
check "  its shell takes it for a job somebody stopped" wait_for 20 slow_front
sb hc send slow fg >/dev/null
gone() { [ ! -e "/proc/$1" ]; }
check "  it ends when it can" wait_for 20 gone "$frozen"
check "  and comes back as the drone" eval 'sb hc-hive revive az && wait_for 60 back az && wait_for 60 history "you are drone az now" "words of the slow one"'
wait_for 60 idle az; wait_for 60 turns az
check "hc kill az" sb hc kill az
check "its death letter names no brief, since it had none" eval 'wait_for 60 read_letter az died "died without a report" && test "$(letter_in az died "Its brief")" = 0'
