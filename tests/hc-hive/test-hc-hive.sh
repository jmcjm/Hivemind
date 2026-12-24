#!/usr/bin/env bash
# tests/hc-hive/test-hc-hive.sh — hc-hive against a real hc core and a real Claude Code, offline.
#
# Both binaries are fetched by version and checked against pinned sha256 sums (fetch.sh); they run
# only inside the sandbox (sandbox.sh): throwaway HOME, own HC_SESSION, a network namespace with
# loopback only, and a stand-in Messages API (fake-anthropic.py) that plays the model.
#
#   1. swarm: a coordinator and two drones nested under it; each drone gets its brief on its
#      command line and writes report.md, its Stop hook mails the coordinator, the coordinator's
#      hook wakes it, it reads its inbox and answers, and the answers wake the drones. A second
#      task reaches a running drone by letter; a task for a busy or just started drone is
#      refused, and so is a revive of one just started. Nothing is typed into any prompt.
#   2. drafts: a person's half-typed text in the coordinator's and in a drone's prompt survives a
#      mail delivery that wakes the session.
#   3. remote control: the coordinator always has it, a drone when asked; --remote-control reaches
#      Claude Code's argv with its name, before the prompt, and the recorded argv a resume starts
#      from keeps it. So does --effort, from
#      HIVE_EFFORT (drones) and HIVE_COORD_EFFORT (the coordinator). The tools of
#      HIVE_DRONE_DISALLOWED_TOOLS are gone from a drone's requests, also after a revive and beside
#      a --disallowedTools given after --.
#   4. fronts: a second front's coordinator runs beside the first, in a second tab of the app's
#      one hive space; its drones nest under it, its mail stays in its front, hc's label filter
#      lists only its own
#      terminals, drone names are unique across fronts, and a letter crosses fronts as
#      <front>:coord.
#   5. plugins: today's ClickUp plugin, unchanged, against hc-hive and a fake ClickUp: its brief
#      gate, the start writes (task.assigned), its note in the turn letter (drone.turn_ended), its
#      sync job reading hc-hive's state, and its ct command. The Slack plugin's watch. move takes a drone
#      to another front and back, in its conversation, with its ClickUp task (drone.moved).
#   6. restarts: after hc server stop/start, a SIGKILL of the core, and a SIGKILL of the core, its
#      holders and every Claude Code, both fronts' coordinators and their drones come back in their
#      own terminals and conversations (OSC 7577 resume), with Remote Control, working ears on their
#      own front's mail (a letter written while the core was down is read once), each front's own
#      prompt file, and no brief sent again, also for a drone cleared just before the restart; a
#      letter told to a process that died before reading it is read once after the restart. A
#      session the core started again counts as running: coord-start leaves it alone, and no drone
#      is taken for a dead one.
#   7. control: a prompt typed with hc send is caught by the check that found none above.
#   8. hc kill of the coordinator leaves its drones (outlive_parent) running.
#      A coordinator's kept terminal that fell back to a bare shell, labels and all, is no
#      coordinator: coord-start typed into that very shell starts a fresh one beside it when it
#      has no conversation. After two quick core restarts (the core's rapid-loss guard leaves the
#      shell) coord-start resumes the coordinator's conversation, with a coordinator's settings and
#      the options it was started with; a program run in that shell is named, not taken for the
#      coordinator. A resume that Claude Code refused does not cost the conversation.
#   9. accounts and gate, shared with today's hive: a new drone lands on the account with room in
#      accounts.conf, or on the one --account names; only a named account puts CLAUDE_CONFIG_DIR
#      into its environment; a full account is refused. A gate window held by a drone of today's
#      hive blocks an hc-hive drone and the reverse; a drone name today's hive uses is refused; a
#      start the core refuses leaves no drone directory; a caller's or a core's CLAUDE_CONFIG_DIR
#      never reaches a default-account drone.
#   8. the coordinator: its settings (auto-compaction, window, idle floor, context guard, PreCompact
#      brief), the creed in its system prompt, the board after a compaction and for a new session beside
#      drones in flight, rules changed since the start, the guide, the owner's style card and reminder lines;
#      today's global coord-start-alarm stays silent in hc-hive sessions, and today's hive run in
#      the coordinator's environment refuses hc-hive's HIVE_DIR.
#  10. guards: a drone killed mid-turn sends the coordinator a 'died' letter and reads as killed in
#      state; revive brings it back in its conversation; a lone SIGKILL of its Claude Code is
#      revived by itself, once: dying again right after, it is reported instead, also with
#      HIVE_REVIVE_AGAIN=0; revive moves a drone to another account that sees its transcript, and
#      refuses one that does not or has no room.
#  11. inbox --from shows one sender's letters and leaves the rest; --wait waits for one.
#  12. a letter for a working drone is taken into its running turn after the next tool call,
#      twice in one turn, and is labelled as swarm mail, not as a hook error.
#  13. the drone's soft context guard holds the turn end that crosses its limit, and the letter
#      after it names the limit; 'Context:' in a brief sets the limit, and each task starts it afresh.
#  14. a letter a drone leaves unread past HIVE_MAIL_OVERDUE reaches the coordinator as a reminder.
#  15. a letter for a coordinator that does not run raises a desktop notice.
#  15b. a coordinator of the same front on a machine connected with hc machine add is not this
#      machine's: coord-start starts one here, and that one runs on.
#  16. opencode drones (opencode.sh): brief, letters, status, restarts, failures, denied commands,
#      one brief whatever is lost on the way, and starts that fail.
#  17. codex drones (codex.sh): the same points, and codex accounts.
#  18. stuck drones (stuck.sh): one silent since its start, blocked on a dialog, idle without a report, waiting on background
#      shells or long in one turn is reported once per state; one that reported or was killed never.
#  19. drones on another machine (remote.sh, two cores): brief, report and letters both ways, a line that
#      breaks or freezes, answers that are lost, opencode and codex there, drones that end and come back,
#      refusals, that machine's own hc-hive, forged letters.
#  20. a coordinator on codex (coord-codex.sh): mail before the first prompt, beside a draft, mid-turn
#      and after /new, compactions, the context guard, restarts, drones under it and their deaths, and
#      which engine a coord-start picks.
#  21. a coordinator on opencode (coord-opencode.sh): the same points, and mail after Esc, /new and /undo,
#      a drone on another machine, and an opencode the coordinator runs itself.
#  22. retention (clean.sh): finished drones shrink to their reports and move to the archive; live ones,
#      those without a report, on another machine or of another core, unread letters and git work that is
#      nowhere else stay.
#  23. rename and adopt (rename.sh): a live drone gets another name with its mail, gate window and worktrees,
#      or stays as it was when a step fails; a Claude Code somebody started, in a terminal or typed into a
#      shell, goes on as a drone; both refuse to end a turn or background work.
#
# usage: test-hc-hive.sh [N/TOTAL]    only part N of the TOTAL the sections are split into; without it,
#                                     every part. A part has a sandbox of its own and needs nothing
#                                     from the others, so they run side by side.
#
# HC_HIVE_CACHE: where the pinned binaries are kept (default ~/.cache/hc-hive-tests).
set -uo pipefail
export LC_ALL=C.UTF-8 TZ=UTC
HERE=$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
CACHE=${HC_HIVE_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/hc-hive-tests}

PARTS=17
if [ $# = 0 ]; then
  source "$ROOT/tests/lib/parallel.sh"
  "$HERE/fetch.sh" "$CACHE" || { echo "cannot fetch the pinned hc and Claude Code" >&2; exit 2; }
  one() { bash "$HERE/test-hc-hive.sh" "$1/$PARTS"; }
  parallel "$PARTS" one $(seq "$PARTS")
  exit
fi
# TOTAL is what the caller believes: a CI matrix with a part missing fails instead of skipping it.
PART=${1%/*}
[ "$1" = "$PART/$PARTS" ] && [[ " $(seq -s ' ' "$PARTS") " == *" $PART "* ]] ||
  { echo "no part $1: the parts are 1/$PARTS to $PARTS/$PARTS" >&2; exit 2; }
part() { [ "$1" -le "$PARTS" ] || { echo "part $1 of $PARTS never runs" >&2; exit 2; }; [ "$PART" = "$1" ]; }

fails=0
pass() { echo "ok    $*"; }
fail() { echo "FAIL  $*"; fails=$((fails + 1)); }
check() { # check <label> <command...>
  local label=$1; shift
  if "$@"; then pass "$label"; else fail "$label"; fi
}
# wait_for <seconds> <command...>: until the command succeeds; false when time runs out, or at
# once when the sandbox is gone.
wait_for() {
  local until=$((SECONDS + $1)); shift
  while ! "$@" 2>/dev/null; do
    [ $SECONDS -ge $until ] && return 1
    sb_alive || return 1
    sleep 0.2
  done
}

"$HERE/fetch.sh" "$CACHE" || { echo "cannot fetch the pinned hc and Claude Code" >&2; exit 2; }
BUILD=$(mktemp -d)
(cd "$ROOT" && CGO_ENABLED=0 go build -o "$BUILD/hc-hive" ./cmd/hc-hive && CGO_ENABLED=0 go build -o "$BUILD/hive-clickup" ./cmd/hive-clickup && CGO_ENABLED=0 go build -o "$BUILD/hive-slack" ./cmd/hive-slack &&
  CGO_ENABLED=0 go build -o "$BUILD/fakecu" ./tests/clickup/fakecu && CGO_ENABLED=0 go build -o "$BUILD/hive" ./cmd/hive) ||
  { echo "cannot build hc-hive, hive-clickup, hive-slack, fakecu or hive" >&2; exit 2; }
unshare -rn true 2>/dev/null || { echo "unprivileged user and network namespaces are unavailable" >&2; exit 2; }

source "$HERE/sandbox.sh"
cleanup() {
  sb_down
  rm -rf "$BUILD"
  [ -n "${KEEP_SANDBOX:-}" ] && { echo "sandbox kept: $SB"; return; }
  rm -rf "$SB" "$SB_RT"
}
trap cleanup EXIT
sb_up "$CACHE/bin" "$BUILD/hc-hive" || { echo "the sandbox does not come up" >&2; exit 2; }
H=$SB/hc-hive
# Today's hive's global SessionStart hook, as an install puts it into ~/.claude/settings.json, with
# its output kept; and the environment the hooks of front par's coordinator get (section 8).
python3 -I - "$SB/claude/settings.json" "$BUILD/hive" "$SB" <<'PYEOF'
import json, shlex, sys
path, hive, sb = sys.argv[1:]
d = json.load(open(path))
cmds = [shlex.quote(hive) + " hook coord-start-alarm >>" + shlex.quote(sb + "/alarm.log"),
        '[ "$HIVE_FRONT" != par ] || env >' + shlex.quote(sb + "/par-env.txt")]
d["hooks"] = {"SessionStart": [{"matcher": "*", "hooks": [{"type": "command", "command": c, "timeout": 10} for c in cmds]}]}
json.dump(d, open(path, "w"))
PYEOF

# json <file|-> <python expression over d>: one value of a JSON document.
json() { python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1]) if sys.argv[1]!="-" else sys.stdin); print(eval(sys.argv[2]))' "$@"; }
term() { sb hc get "$1" | json - "$2"; }
turn() { term "$1" 'd["turn"]'; }
# idle <terminal>: its agent reports a state, and it is not working. No answer is not idle.
idle() { local s; s=$(term "$1" '(d.get("status") or {}).get("state") or ""') && [ -n "$s" ] && [ "$s" != working ]; }
turn_above() { [ "$(turn "$1")" -gt "$2" ] && idle "$1"; }
has_file() { [ -s "$1" ]; }
# acked_in <front dir> <drone>: the front coordinator's answer to the drone's report was written and read.
acked_in() { grep -ls 'ack: report read' "$1/mail/.archive/"*-coord.json | xargs -r grep -qs "\"to\": \"$2\""; }
acked() { acked_in "$H" "$1"; }
# mailbox_empty_in <front dir> <who>: the mailbox exists (its ear made it) and holds no letter.
mailbox_empty_in() { [ -d "$1/mail/$2" ] && [ -z "$(ls "$1/mail/$2/")" ]; }
mailbox_empty() { mailbox_empty_in "$H" "$1"; }
# same <a> <b>: two values that are equal and not empty.
same() { [ -n "$1" ] && [ "$1" = "$2" ]; }

brief() { # brief <drone> <report text> <file>
  cat >"$3" <<EOF
# Brief $1
Rules: sandbox
## Task
FAKE-RUN: printf 'STATUS: DONE\\n## Result\\n$2\\n' > $H/drones/$1/report.md
EOF
}

# Every prompt a session got, from its transcript: a prompt of human origin that is not the
# drone's brief pointer would be something typed into it.
typed() { # typed <session-id>: human-origin prompts that are not a brief pointer; fails without a transcript
  local f
  [ -n "$1" ] && f=$(find -L "$SB/home" -path '*/projects/*' -name "$1.jsonl" | head -1)
  [ -n "$f" ] || { echo "no transcript for '$1'" >&2; return 2; }
  python3 -I - "$f" <<'EOF'
import json, re, sys
for line in open(sys.argv[1]):
    e = json.loads(line)
    if e.get("type") != "user" or (e.get("origin") or {}).get("kind") != "human":
        continue
    c = e["message"]["content"]
    text = c if isinstance(c, str) else " ".join(b.get("text", "") for b in c if b.get("type") == "text")
    if not re.fullmatch(r"Read \S+/brief\.md and carry out the task it describes\.", text):
        print(repr(text[:200]))
EOF
}
untyped() { # untyped <label> <meta.json>
  local out rc
  out=$(typed "$(json "$2" 'd["session_id"]')"); rc=$?
  check "nothing typed into the prompt of $1 (transcript)" test "$rc" = 0 -a -z "$out"
  [ -n "$out" ] && echo "$out"
}
# api_untyped: every prompt the stand-in API saw is a brief pointer or a hook wake-up; fails when
# it saw no request at all.
api_untyped() {
  local out
  out=$(python3 -I - "$SB_API_LOG" <<'EOF'
import json, re, sys
n = 0
for line in open(sys.argv[1]):
    n += 1
    e = json.loads(line)
    for t in e.get("user_texts") or []:
        if t.startswith("<") or t.startswith("(Bash") or t.startswith("──") or t.startswith("inbox (") or t.startswith("send: "):
            continue
        if not re.match(r"Read \S+/brief\.md and carry out the task it describes\.", t):
            print(repr(t[:120]))
sys.exit(0 if n else 1)
EOF
) && [ -z "$out" ] || { echo "$out"; return 1; }
}
# Each session's terminal relaunches the recorded argv with --resume <id> (the OSC 7577 hook):
# same terminal, same conversation, Remote Control kept, the brief never sent again, the ear armed.
# meta_of <terminal>: its session record; w1 and hive-coord-web live in front web.
meta_of() {
  case $1 in
    hive-coord) echo "$H/coord.json" ;; hive-coord-web) echo "$W/coord.json" ;;
    w1) echo "$W/drones/w1/meta.json" ;; *) echo "$H/drones/$1/meta.json" ;;
  esac
}
sid_of() { json "$(meta_of "$1")" 'd["session_id"]'; }
fg_argv() { term "$1" '" ".join((d.get("foreground") or {}).get("argv") or [])'; }
# back <terminal>: Claude Code runs again with --resume <its session>, and has settled.
back() { local sid; sid=$(sid_of "$1") && [ -n "$sid" ] && [[ " $(fg_argv "$1") " == *" --resume $sid "* ]] && idle "$1"; }
pids() { local t; for t in $SESSIONS; do term "$t" 'd["pid"]'; done | tr '\n' ' '; }
# history <text> <earlier>: a request that carried text also carried the earlier prompt.
history() { python3 -I -c '
import json, sys
for l in open(sys.argv[1]):
    u = json.loads(l).get("user_texts") or []
    if any(sys.argv[2] in t for t in u) and any(sys.argv[3] in t for t in u):
        sys.exit(0)
sys.exit(1)' "$SB_API_LOG" "$1" "$2"; }
# envof <terminal> <name>: a variable of the program the terminal runs now.
envof() { tr '\0' '\n' <"/proc/$(term "$1" 'd["pid"]')/environ" | sed -n "s/^$2=//p"; }
# briefs <session-id>: human-origin brief pointers in a transcript (the brief is sent once).
briefs() {
  local f; f=$(find "$SB/claude/projects" -name "$1.jsonl" | head -1)
  [ -n "$f" ] || { echo none; return; }
  python3 -I - "$f" <<'EOF'
import json, re, sys
n = 0
for line in open(sys.argv[1]):
    e = json.loads(line)
    if e.get("type") == "user" and (e.get("origin") or {}).get("kind") == "human":
        c = e["message"]["content"]
        text = c if isinstance(c, str) else " ".join(b.get("text", "") for b in c if b.get("type") == "text")
        n += bool(re.fullmatch(r"Read \S+/brief\.md and carry out the task it describes\.", text))
print(n)
EOF
}
finished() { [ "$(term "$1" 'd["state"]')" = finished ]; }
# letter_in <from> <kind> <text>: letters from <from> of <kind> that say <text>, read or not.
letter_in() { grep -ls "\"from\": \"$1\"" "$H/mail/coord/"*.json "$H/mail/.archive/"*.json 2>/dev/null | xargs -r grep -ls "\"kind\": \"$2\"" | xargs -r grep -ls -- "$3" | wc -l; }
# read_letter <from> <kind> <text>: such a letter was read by the coordinator.
read_letter() { [ "$(grep -ls "\"from\": \"$1\"" "$H/mail/.archive/"*.json 2>/dev/null | xargs -r grep -ls "\"kind\": \"$2\"" | xargs -r grep -ls -- "$3" | wc -l)" -ge 1 ]; }
working() { [ "$(term "$1" '(d.get("status") or {}).get("state") or ""')" = working ]; }

# swarm_up: the swarm section 1 checks as it grows, for the parts that start from it: a coordinator
# and the drones d1, d2 and d3, briefed, answered and idle.
swarm_up() {
  local t
  sb env HIVE_COORD_EFFORT=high hc-hive coord-start && wait_for 60 idle hive-coord || return 1
  COORD=$(json "$H/coord.json" 'd["terminal"]')
  for t in d1 d2 d3; do brief "$t" "$t first" "$SB/work/$t.md"; done
  sb hc-hive task d1 "$SB/work/d1.md" && sb env HIVE_EFFORT=medium hc-hive task d2 "$SB/work/d2.md" --remote-control &&
    sb hc-hive task d3 "$SB/work/d3.md" || return 1
  for t in d1 d2 d3; do wait_for 90 acked "$t" && wait_for 60 mailbox_empty "$t" || return 1; done
  for t in hive-coord d1 d2 d3; do wait_for 60 idle "$t" || return 1; done
}
# coord_up: a coordinator alone.
coord_up() { sb hc-hive coord-start && wait_for 60 idle hive-coord; }

# cx_home <dir> [out]: a codex account, signed in unless "out". The [tui] key is one codex writes itself.
cx_home() {
  mkdir -p "$1"
  cat >"$1/config.toml" <<EOF
model = "config-model"
model_provider = "standin"
[model_providers.standin]
name = "standin"
base_url = "http://127.0.0.1:$SB_PORT/v1"
wire_api = "responses"
[tui]
screen_reader_detection_done = true
EOF
  [ "${2:-}" = out ] || printf '{"OPENAI_API_KEY":"%s"}\n' "$SB_KEY" >"$1/auth.json"
}

printf -- '- Work only inside the sandbox.\n' >"$SB/herdr-hive/rules/sandbox.md"
cd "$SB/work" || exit 2

if part 1; then
echo "=== 1. swarm: coordinator, two nested drones, brief -> report -> mail -> wake-up"
check "coord-start" sb env HIVE_COORD_EFFORT=high hc-hive coord-start
check "the coordinator settles" wait_for 60 idle hive-coord
COORD=$(json "$H/coord.json" 'd["terminal"]')
brief d1 "d1 first" "$SB/work/d1.md"
brief d2 "d2 first" "$SB/work/d2.md"
check "task d1 starts the drone" sb hc-hive task d1 "$SB/work/d1.md"
check "task d2 starts the drone" sb env HIVE_EFFORT=medium hc-hive task d2 "$SB/work/d2.md" --remote-control
check "d1 writes its report" wait_for 90 has_file "$H/drones/d1/report.md"
check "d2 writes its report" wait_for 90 has_file "$H/drones/d2/report.md"
check "the coordinator is woken and answers d1" wait_for 90 acked d1
check "the coordinator answers d2" wait_for 30 acked d2
check "d1 is woken by the answer and reads it" wait_for 60 mailbox_empty d1
check "d2 is woken by the answer and reads it" wait_for 60 mailbox_empty d2
for t in hive-coord d1 d2; do wait_for 60 idle "$t"; done
sb hc ls --table | tee "$SB/ls.txt"
check "both drones are children of the coordinator" test "$(sb hc ls --json | json - '",".join(t["name"] for t in d["terminals"] if t.get("parent") == "'"$COORD"'")')" = "d1,d2"
check "drones outlive the coordinator and send it no hc notes" test "$(term d1 '(d["die_with_parent"], d["notify"])')" = "(False, False)"
check "drones carry the hive labels" test "$(term d2 'd["labels"]["hive.role"]+" "+d["labels"]["hive.drone"]')" = "drone d2"
check "the coordinator is placed in a tab of its own in the app's hive space, pinned" test "$(term hive-coord 'd["labels"]["herdr.space"]+" "+d["labels"]["herdr.tab"]+" "+d["labels"]["herdr.pinned"]')" = "hive hive-coord 1"
check "the reports went to the coordinator as letters" test "$(grep -l 'turn ended (report: DONE)' "$H/mail/.archive/"*-d[12].json | wc -l)" -ge 2

echo "=== 1b. a second task reaches the running drone by letter"
brief d1 "d1 second" "$SB/work/d1b.md"
t0=$(turn d1)
check "task d1 on the running drone" sb hc-hive task d1 "$SB/work/d1b.md"
check "d1 runs the new brief" wait_for 90 grep -q 'd1 second' "$H/drones/d1/report.md"
check "the first report is kept beside" test "$(ls "$H/drones/d1/"report.*.md | wc -l)" = 1
check "d1 was not restarted" same "$(term d1 'd["address"]')" "$(json "$H/drones/d1/meta.json" 'd["terminal"]')"
wait_for 60 turn_above d1 "$t0"
for t in hive-coord d1 d2; do wait_for 60 idle "$t"; done

echo "=== 1c. a task for a busy or just started drone is refused, and the current brief runs"
cat >"$SB/work/d1c.md" <<EOF
# Brief d1
Rules: sandbox
## Task
FAKE-RUN: sleep 12 && printf 'STATUS: DONE\\n## Result\\nd1 slow\\n' > $H/drones/d1/report.md
EOF
brief d1 "d1 intruder" "$SB/work/d1d.md"
refused_for() { ! sb hc-hive task "$1" "$2" 2>"$SB/refusal.txt" && grep -q 'Wait for its report and retry' "$SB/refusal.txt"; }
refused() { refused_for d1 "$SB/work/d1d.md"; }
check "task d1 with a slow brief" sb hc-hive task d1 "$SB/work/d1c.md"
check "a second task while the task letter is unread is refused" refused
check "d1 starts the slow brief" wait_for 30 working d1
check "a second task while d1 is working is refused" refused
check "d1 writes the slow brief's report" wait_for 60 grep -q 'd1 slow' "$H/drones/d1/report.md"
check "the refused brief was never installed" test "$(grep -c 'd1 intruder' "$H/drones/d1/brief.md")" = 0
brief d3 "d3 first" "$SB/work/d3.md"
brief d3 "d3 intruder" "$SB/work/d3b.md"
check "task d3 starts the drone" sb hc-hive task d3 "$SB/work/d3.md"
check "a second task for the drone just started is refused" refused_for d3 "$SB/work/d3b.md"
revive_refused() { ! sb hc-hive revive "$1" >/dev/null 2>"$SB/refusal.txt" && grep -q 'has not reported a state yet' "$SB/refusal.txt"; }
check "a revive of the drone just started is refused" revive_refused d3
check "d3 runs its first brief" wait_for 90 grep -q 'd3 first' "$H/drones/d3/report.md"
for t in hive-coord d1 d2 d3; do wait_for 60 idle "$t"; done

untyped coord "$H/coord.json"
for who in d1 d2; do untyped "$who" "$H/drones/$who/meta.json"; done
check "the API saw no prompt but brief pointers and hook wake-ups" api_untyped

echo "=== 2. a person's draft survives a delivery"
tc=$(turn hive-coord); td=$(turn d1)
check "a person types into the coordinator" sb python3 -I "$HERE/person-types.py" hive-coord "DRAFT-COORD half typed"
check "a person types into d1" sb python3 -I "$HERE/person-types.py" d1 "DRAFT-D1 half typed"
sleep 2
check "d2 writes to the coordinator" sb env HIVE_DRONE=d2 hc-hive send coord 'question from d2' --body 'are you there'
check "the coordinator writes to d1" sb hc-hive send d1 'note for d1' --body 'keep going'
check "the coordinator's woken turn ran" wait_for 60 turn_above hive-coord "$tc"
check "d1's woken turn ran" wait_for 60 turn_above d1 "$td"
composer() { sb hc read "$1" --lines 5 | grep '^❯' | tail -1; }
coord_composer() { grep -q 'DRAFT-COORD half typed' <<<"$(composer hive-coord)"; }
check "the coordinator's draft is still in its composer" wait_for 10 coord_composer
check "d1's draft is still in its composer" grep -q 'DRAFT-D1 half typed' <<<"$(composer d1)"
echo "      composers now: coordinator '$(composer hive-coord)', d1 '$(composer d1)'"
check "no draft reached the API" test "$(grep -c 'DRAFT-' "$SB_API_LOG")" = 0

refused_effort() {
  ! sb env HIVE_EFFORT=turbo hc-hive task d9 "$SB/work/d2.md" 2>"$SB/refusal.txt" &&
    grep -q "HIVE_EFFORT='turbo' is not a reasoning effort — low, medium, high, xhigh, max" "$SB/refusal.txt" && [ ! -e "$H/drones/d9" ]
}

echo "=== 3. --remote-control passes through"
check "the coordinator runs, unasked, with --remote-control hive-coord" test "$(term hive-coord '" ".join(d["argv"])' | grep -c -- '--remote-control hive-coord')" = 1
check "d2 runs with --remote-control d2 before its prompt" test "$(term d2 'd["argv"][d["argv"].index("--remote-control")+1]+" "+d["argv"][-2]')" = "d2 --"
check "d2's recorded argv (what a resume starts) keeps it and holds no prompt" test "$(json "$H/drones/d2/meta.json" '("--remote-control" in d["argv"], "--" in d["argv"])')" = "(True, False)"

echo "=== 3b. HIVE_EFFORT and HIVE_COORD_EFFORT pass through as --effort"
effort() { python3 -I -c 'import sys; a=sys.argv[1:]; print(a[a.index("--effort")+1] if "--effort" in a else "none")' "$@"; }
mapfile -t argv < <(term hive-coord '"\n".join(d["argv"])')
check "the coordinator runs with --effort high" test "$(effort "${argv[@]}")" = high
mapfile -t argv < <(term d2 '"\n".join(d["argv"][:d["argv"].index("--")])')
check "d2 runs with --effort medium" test "$(effort "${argv[@]}")" = medium
mapfile -t argv < <(json "$H/drones/d2/meta.json" '"\n".join(d["argv"])')
check "d2's recorded argv (what a resume starts) keeps it" test "$(effort "${argv[@]}")" = medium
mapfile -t argv < <(term d1 '"\n".join(d["argv"][:d["argv"].index("--")])')
check "d1, started with no HIVE_EFFORT, has no --effort" test "$(effort "${argv[@]}")" = none
check "an effort Claude Code would not take is refused before a drone starts" refused_effort

echo "=== 3c. HIVE_DRONE_DISALLOWED_TOOLS takes tools away from a Claude Code drone"
# offered <drone> <tool...>: which of the tools the drone's last request offered the model.
offered() {
  local sid; sid=$(json "$H/drones/$1/meta.json" 'd["session_id"]'); shift
  python3 -I -c 'import json, sys; r = [e for e in map(json.loads, open(sys.argv[1])) if e.get("session") == sys.argv[2] and e.get("tools")]
print(" ".join(t for t in sys.argv[3:] if t in r[-1]["tool_names"]))' "$SB_API_LOG" "$sid" "$@"
}
brief lean "lean first" "$SB/work/lean.md"
check "task lean with the setting and a list of its own after --" sb env HIVE_DRONE_DISALLOWED_TOOLS=Agent,Workflow hc-hive task lean "$SB/work/lean.md" -- --disallowedTools Skill
check "lean writes its report" wait_for 90 has_file "$H/drones/lean/report.md"
wait_for 60 idle lean
check "lean has none of the tools of either list" test "$(offered lean Bash Edit Agent Workflow Skill)" = "Bash Edit"
echo 'HIVE_DRONE_DISALLOWED_TOOLS=Edit' >"$H/hive.conf"
check "revive lean, with another list in hive.conf" sb hc-hive revive lean
wait_for 60 idle lean
t0=$(turn lean)
check "a letter wakes the revived lean" sb hc-hive send lean 'note for lean' --body x
check "its woken turn ran" wait_for 60 turn_above lean "$t0"
check "lean lost that tool too, and got none back" test "$(offered lean Bash Edit Agent Workflow Skill)" = Bash
rm -f "$H/hive.conf"
sb hc kill lean >/dev/null

fi # part 1

if part 2; then
check "the swarm of section 1 comes up" swarm_up
echo "=== 4. fronts: a second front beside the default one"
W=$H/fronts/web
cat >"$SB/work/w1.md" <<EOF
# Brief w1
Rules: sandbox
## Task
FAKE-RUN: hc-hive send coord 'w1 says hello' --body 'from inside front web'
FAKE-RUN: printf 'STATUS: DONE\\n## Result\\nw1 first\\n' > $W/drones/w1/report.md
EOF
refused_with() { # refused_with <text> <command...>: fails in the sandbox and says text on stderr
  local want=$1; shift
  ! sb "$@" 2>"$SB/refusal.txt" && grep -q -- "$want" "$SB/refusal.txt"
}
check "a task for a front no coordinator made is refused" refused_with "unknown front 'web'" hc-hive --front web task w1 "$SB/work/w1.md"
check "coord-start --front web" sb hc-hive --front web coord-start
check "the web coordinator settles" wait_for 60 idle hive-coord-web
check "its Remote Control name tells its front" grep -q -- "--remote-control hive-coord-web$" <<<"$(term hive-coord-web '" ".join(d["argv"])')"
check "the default coordinator still runs, the same terminal" same "$(term hive-coord 'd["address"]')" "$COORD"
WCOORD=$(json "$W/coord.json" 'd["terminal"]')
check "the web coordinator has a terminal of its own" test -n "$WCOORD" -a "$WCOORD" != "$COORD"
check "it is a second tab of the one hive space, pinned, labelled with its front" test "$(term hive-coord-web 'd["labels"]["herdr.space"]+" "+d["labels"]["herdr.tab"]+" "+d["labels"]["herdr.pinned"]+" "+d["labels"]["hive.front"]')" = "hive hive-coord-web 1 web"
check "a second coord-start --front web leaves it alone" grep -q "runs already in $WCOORD" <<<"$(sb hc-hive --front web coord-start)"
check "task w1 in front web" sb hc-hive --front web task w1 "$SB/work/w1.md"
check "w1 writes its report" wait_for 90 has_file "$W/drones/w1/report.md"
check "the web coordinator is woken and answers w1" wait_for 90 acked_in "$W" w1
check "w1 is woken by the answer and reads it" wait_for 60 mailbox_empty_in "$W" w1
for t in hive-coord hive-coord-web w1; do wait_for 60 idle "$t"; done
check "w1 nests under the web coordinator" test "$(term w1 'd["parent"]')" = "$WCOORD"
names_by_front() { sb hc ls --json --label "hive.front=$1" | json - '",".join(sorted(t["name"] for t in d["terminals"]))'; }
check "hc ls by front label: the web coordinator and w1 only" test "$(names_by_front web)" = "hive-coord-web,w1"
check "hc ls by front label: the default coordinator and its drones only" test "$(names_by_front default)" = "d1,d2,d3,hive-coord"
check "w1's own letter (front from its HIVE_FRONT) reached the web coordinator" grep -qs 'w1 says hello' "$W/mail/.archive/"*-w1.json
check "and so did w1's turn letter" grep -qs 'turn ended (report: DONE)' "$W/mail/.archive/"*-w1.json
check "no letter of w1 reached the default coordinator" test -z "$(ls "$H/mail/coord/" "$H/mail/.archive/" | grep -- '-w1\.json$')"
check "a drone name is unique across fronts" refused_with "belongs to front default" hc-hive --front web task d1 "$SB/work/w1.md"
tw=$(turn hive-coord-web)
check "the default coordinator writes to web:coord" sb hc-hive send web:coord 'cross-front hello' --body 'from the default front'
cross_read() { grep -qs '"from": "default:coord"' "$W/mail/.archive/"*-default:coord.json && mailbox_empty_in "$W" coord; }
check "the web coordinator is woken and reads it, from default:coord" wait_for 60 cross_read
check "its woken turn ran" wait_for 60 turn_above hive-coord-web "$tw"
check "the default coordinator's mail never held it" test -z "$(grep -ls 'cross-front hello' "$H/mail/coord/"* "$H/mail/.archive/"* 2>/dev/null)"
check "a drone of web writes to default:coord" sb env HIVE_DRONE=w1 HIVE_FRONT=web hc-hive send default:coord 'w1 across' --body x
check "it lands with the default coordinator, from web:w1" wait_for 30 grep -qs '"from": "web:w1"' "$H/mail/coord/"*-web:w1.json "$H/mail/.archive/"*-web:w1.json
for t in hive-coord hive-coord-web w1; do wait_for 60 idle "$t"; done
untyped "the web coordinator" "$W/coord.json"
untyped w1 "$W/drones/w1/meta.json"

echo "=== 5. plugins: today's ClickUp plugin, unchanged, against hc-hive"
CU=$H/clickup FAKE_CU=$SB/cu
mkdir -p "$H/plugins/bin" "$CU" "$FAKE_CU/tasks" "$FAKE_CU/comments"
cp "$BUILD/hive-clickup" "$H/plugins/bin/"
printf 'HIVE_PLUGINS=clickup\nHIVE_REPORT_ARCHIVE={hive}/kept/{front}-{drone}.md\n' >"$H/hive.conf"
printf 'pk_fake_SECRET_TOKEN\n' >"$SB/cu-token"  # the token fakecu accepts
cat >"$CU/config" <<EOF
workspace = 1234567
space = 7654321
list = 9012345678
token_cmd = cat $SB/cu-token
status_early = backlog | ready
status_active = ready | in progress | in review
status_closed = done | cancelled
status_start = in progress
status_done = done
EOF
printf '# taxonomy\nkind\ttag\tdefinition\tepic\tdefault front\nfront\tfront-default\tdefault\t\tdefault\nfront\tfront-web\tweb\t\tweb\nmodule\tmod-docs\tdocs\t\tweb\narea\tarea-other\tother\t\tweb\n' >"$CU/taxonomy.tsv"
echo '[{"status":"backlog","type":"open"},{"status":"ready","type":"custom"},{"status":"in progress","type":"custom"},{"status":"in review","type":"custom"},{"status":"done","type":"closed"},{"status":"cancelled","type":"closed"}]' >"$FAKE_CU/statuses.json"
echo '[{"name":"mod-docs"}]' >"$FAKE_CU/space-tags.json"
touch "$FAKE_CU/requests.log"
python3 -I -c '
import json, sys
json.dump({"id": "tpl0001", "name": "Docs: hc-hive fronts", "url": "https://app.clickup.com/t/tpl0001",
           "status": {"status": "ready", "type": "custom"}, "list": {"id": "9012345678"},
           "tags": [{"name": "front-web"}, {"name": "area-other"}, {"name": "mod-docs"}], "parent": None,
           "text_content": "Description", "date_updated": sys.argv[2]}, open(sys.argv[1], "w"))' "$FAKE_CU/tasks/tpl0001.json" "$(date +%s)000"
sb setsid "$BUILD/fakecu" -dir "$FAKE_CU" </dev/null >"$SB/fakecu.log" 2>&1 &
wait_for 10 has_file "$FAKE_CU/url" || cat "$SB/fakecu.log"
API=$(cat "$FAKE_CU/url" 2>/dev/null)
cu() { sb env HIVE_CLICKUP_API="$API" "$@"; }
task_status() { json "$FAKE_CU/tasks/$1.json" 'd["status"]["status"]'; }
comments() { cat "$FAKE_CU/comments/$1.json" 2>/dev/null; }
cat >"$SB/work/p0.md" <<EOF
# Brief p0
Rules: sandbox
## Task
nothing
EOF
cat >"$SB/work/p1.md" <<EOF
# Brief p1
ClickUp: tpl0001
Modules: docs
Impact: none
Rules: sandbox
## Task
FAKE-RUN: printf 'STATUS: DONE\\n## Result\\np1 done\\n## ClickUp\\ntask: tpl0001\\nstatus: in review\\ncomment: written by an hc-hive drone\\n' > $W/drones/p1/report.md
EOF
check "the plugin's gate refuses a brief without a ClickUp line" refused_with "(hc-hive ct find / hc-hive ct new)" env HIVE_CLICKUP_API="$API" hc-hive --front web task p0 "$SB/work/p0.md"
check "the refused drone was never started" test -z "$(sb hc ls --json --label hive.drone=p0 | json - '",".join(t["name"] for t in d["terminals"])')"
check "task p1 passes the gate" cu hc-hive --front web task p1 "$SB/work/p1.md"
check "the gate's meta keys are in p1's meta.json, beside hc-hive's" test "$(json "$W/drones/p1/meta.json" 'd["clickup_task"]+" "+d["modules"]+" "+d["role"]')" = "tpl0001 docs drone"
check "the brief carries the plugin's report section" grep -q '## ClickUp' "$W/drones/p1/brief.md"
check "  which names hc-hive's commands" test "$(grep -c "'hc-hive ct show" "$W/drones/p1/brief.md"):$(grep -cE "'hive (ct|send)" "$W/drones/p1/brief.md")" = 2:0
check "the coordinator's rules have the plugin's" grep -q 'Everything about tasks goes through `hc-hive ct`' \
  <<<"$(sb env HC_HIVE_ROLE=coordinator HIVE_FRONT=web hc-hive hook coord-creed <<<'{"session_id":"s","source":"compact"}')"
check "the start writes reached ClickUp (task.assigned): status" test "$(task_status tpl0001)" = "in progress"
check "and the start comment names the drone and its front" grep -q 'drone p1 (front web) start' <<<"$(comments tpl0001)"
check "p1 writes its report" wait_for 90 has_file "$W/drones/p1/report.md"
turn_note() { grep -qs 'turn ended (report: DONE, ClickUp' "$W/mail/coord/"*-p1.json "$W/mail/.archive/"*-p1.json; }
check "the turn letter carries the plugin's note (drone.turn_ended)" wait_for 150 turn_note
grep -hs '"subject"' "$W/mail/coord/"*-p1.json "$W/mail/.archive/"*-p1.json | sed 's/^/      /'
check "p1's report is copied to where HIVE_REPORT_ARCHIVE says" cmp -s "$W/drones/p1/report.md" "$H/kept/web-p1.md"
check "the plugin's sync job runs against hc-hive" cu hc-hive plugin run clickup sync
check "it applied p1's report: status" test "$(task_status tpl0001)" = "in review"
check "and comment" grep -q 'written by an hc-hive drone' <<<"$(comments tpl0001)"
check "which names the copy" grep -q "report: $H/kept/web-p1.md" <<<"$(comments tpl0001)"
state_p1() { cu hc-hive state --json | json - '[(f["name"], x["name"], x["status"] in ("idle", "done"), x["meta"]["clickup_task"], x["report"]["status"], x["report"]["written"]) for f in d["fronts"] for x in f["drones"] if x["name"] == "p1"]'; }
check "hc-hive state --json: p1 in front web, alive, its meta and report" test "$(state_p1)" = "[('web', 'p1', True, 'tpl0001', 'DONE', True)]"
check "and a drone whose terminal ended reads dead" test "$(sb hc kill d3 >/dev/null; cu hc-hive state --json | json - '[x["status"] for f in d["fronts"] for x in f["drones"] if x["name"] == "d3"][0]')" = dead
check "the plugin's ct command runs through hc-hive" grep -q 'tpl0001' <<<"$(cu hc-hive --front web ct show tpl0001 2>&1)"
# hiveplugin.Send's call, as Slack's watch and ClickUp's sync make it: HIVE_DRONE=<sender> $HIVE_BIN --front F send coord …
check "a plugin's letter reaches the coordinator of the front it names" sb env HIVE_DRONE=slack-watch hc-hive --front web send coord 'SLACK: sandbox' --body x
check "in that front's mailbox" wait_for 30 grep -qs 'SLACK: sandbox' "$W/mail/coord/"*-slack-watch.json "$W/mail/.archive/"*-slack-watch.json
# hc-hive rewrites the whole meta.json at a revive: the plugin's keys stay, and the empty "Extra"
# older versions put in their place goes.
wait_for 60 idle p1
python3 -I -c 'import json, sys; p = sys.argv[1]; d = json.load(open(p)); d["Extra"] = {}; json.dump(d, open(p, "w"))' "$W/drones/p1/meta.json"
check "revive p1" cu hc-hive --front web revive p1
check "the plugin's keys survive hc-hive's rewrite of p1's meta.json, a stray Extra does not" test "$(json "$W/drones/p1/meta.json" 'd.get("clickup_task"), d.get("modules"), "Extra" in d')" = "('tpl0001', 'docs', False)"
wait_for 90 idle p1
check "a move to a front that does not exist is refused" refused_with "unknown front 'nosuch'" hc-hive move p1 nosuch
psid=$(json "$W/drones/p1/meta.json" 'd["session_id"]'); wait_for 60 mailbox_empty_in "$W" p1
given=$(stat -c %Y "$W/drones/p1/brief.md")
check "move p1 to the default front" cu hc-hive move p1 default
check "p1's directory went along" test -s "$H/drones/p1/report.md" -a ! -e "$W/drones/p1"
check "its brief is as old as it was, so its report still answers it" test "$(stat -c %Y "$H/drones/p1/brief.md")" = "$given"
check "it goes on in its conversation, under the default coordinator, with the label of its front" \
  test "$(term p1 'd["parent"]+" "+d["labels"]["hive.front"]') $(json "$H/drones/p1/meta.json" 'd["session_id"]')" = "$COORD default $psid"
check "nothing it runs with or is told names the old place" test -z "$(grep -l "$W/drones/p1" "$H/drones/p1/"{meta.json,brief.md,prompt.md})"
told_paths() { grep -qs "the report goes to $H/drones/p1/report.md" "$H/mail/.archive/"*-coord.json; }
p1_turn() { grep -qs 'turn ended' "$H/mail/coord/"*-p1.json "$H/mail/.archive/"*-p1.json; }
check "its ear hears the letter with the new paths" wait_for 60 told_paths
told_coord() { grep -qs "drone p1 is yours now, moved from front 'web'" "$H/mail/.archive/"*-hc-hive.json; }
check "the default coordinator is woken by a letter about it" wait_for 60 told_coord
check "its turn letter goes to the default coordinator" wait_for 60 p1_turn
check "the web coordinator hears of no death" test -z "$(grep -ls 'died' "$W/mail/coord/"*-p1.json "$W/mail/.archive/"*-p1.json 2>/dev/null)"
check "its ClickUp task follows (drone.moved)" test "$(json "$FAKE_CU/tasks/tpl0001.json" '",".join(sorted(t["name"] for t in d["tags"] if t["name"].startswith("front-")))')" = front-default
check "with a comment" grep -q 'hc-hive move p1 (front web -> default)' <<<"$(comments tpl0001)"
wait_for 90 idle p1
check "somebody sets the task's status by hand" cu hc-hive ct set tpl0001 --status "in progress"
check "the next sync" cu hc-hive plugin run clickup sync
check "  does not apply p1's report again from its new place" test "$(task_status tpl0001)" = "in progress"
check "and back" cu hc-hive move p1 web
check "a drone that does not run is only moved" grep -q 'd3 does not run' <<<"$(cu hc-hive move d3 web)"
check "with its files" test -s "$W/drones/d3/report.md" -a ! -e "$H/drones/d3"
for t in p1 hive-coord hive-coord-web; do wait_for 90 idle "$t"; done
# The Slack plugin's job, with the reader's answer from a file: one new message in a conversation of front web.
cp "$BUILD/hive-slack" "$H/plugins/bin/"
printf 'HIVE_PLUGINS=clickup,slack\n' >"$H/hive.conf"
printf 'dm Bob D1 web\nself UOWNER\n' >"$H/slack-watch.conf"
now=$(date +%s)
printf 'D1 %s.000100\n' $((now - 3600)) >"$H/slack-watch-last.txt"
printf '{"results":[{"key":"D1","ok":true,"messages":[{"user":"U2","user_name":"Bob","ts":"%s.000100","text":"is the release out"}]}]}' $((now - 60)) >"$SB/slack.json"
check "the Slack watch runs as a job of hc-hive" sb env HIVE_SLACK_REPLAY="$SB/slack.json" hc-hive plugin run slack watch
check "its letter reaches the coordinator of the conversation's front" \
  wait_for 30 grep -qs 'SLACK: Bob is the release out' "$W/mail/coord/"*-slack-watch.json "$W/mail/.archive/"*-slack-watch.json
check "its marker moved" grep -qx "D1 $((now - 60)).000100" "$H/slack-watch-last.txt"
check "its notes on the letters are in the guide" grep -q '^## Slack letters' <<<"$(sb hc-hive guide)"
rm -f "$H/hive.conf"

echo "=== 6. restarts: the coordinator and the drones come back in their conversations"
SESSIONS="hive-coord d1 d2 hive-coord-web w1" # d3 was killed in section 5
all_back() { local t; for t in $SESSIONS; do back "$t" || return 1; done; }
# archived <subject>: how many archived letters carry this subject.
archived() { grep -ls "\"subject\": \"$1\"" "$H/mail/.archive/"*.json "$W/mail/.archive/"*.json 2>/dev/null | wc -l; }
read_once() { [ "$(archived "$1")" = 1 ]; }
# wakes <terminal> <text>: hook wake-ups in its transcript that name text.
wakes() {
  local f; f=$(find "$SB/claude/projects" -name "$(sid_of "$1").jsonl" | head -1)
  [ -n "$f" ] || { echo 0; return; }
  python3 -I - "$f" "$2" <<'EOF'
import json, sys
n = 0
for line in open(sys.argv[1]):
    e = json.loads(line)
    if e.get("type") == "user" and "HIVE-MAIL" in line and sys.argv[2] in line and (e.get("origin") or {}).get("kind") != "human":
        n += 1
print(n)
EOF
}

echo "--- 4a. hc server stop, a letter while it is down, hc server start"
# A session stopped amid its inbox call would come back with Claude Code's note about it, a prompt to api_untyped.
wait_for 60 mailbox_empty coord; wait_for 60 mailbox_empty_in "$W" coord
for t in $SESSIONS; do wait_for 60 idle "$t"; done
check "the core stops" sb hc server stop
check "a letter for d1 is written while the core is down" sb hc-hive send d1 'while down' --body 'sent with the core stopped'
check "a letter for w1 in front web, too" sb env HIVE_FRONT=web hc-hive send w1 'web while down' --body 'sent with the core stopped'
check "the core starts" sb hc server start
for t in $SESSIONS; do check "$t comes back in its conversation (--resume)" wait_for 90 back "$t"; done
check "coord-start takes the restarted coordinator for running" grep -q "runs already in $COORD" <<<"$(sb hc-hive coord-start)"
check "the coordinator keeps its terminal, so the drones stay nested" same "$(term hive-coord 'd["address"]')" "$COORD"
check "Remote Control survives: coordinator" grep -q -- '--remote-control hive-coord' <<<"$(fg_argv hive-coord)"
check "Remote Control survives: d2" grep -q -- '--remote-control d2' <<<"$(fg_argv d2)"
check "the resumed coordinator and d2 keep their --effort" test "$(fg_argv hive-coord | grep -c -- ' --effort high ')$(fg_argv d2 | grep -c -- ' --effort medium ')" = 11
check "no brief prompt in a resumed command line" test "$(for t in d1 d2 w1; do fg_argv "$t"; done | grep -c 'brief.md')" = 0
check "each front's coordinator resumes with its own prompt file" test "$(fg_argv hive-coord | grep -c -- "--append-system-prompt-file $H/coord-prompt.md ")$(fg_argv hive-coord-web | grep -c -- "--append-system-prompt-file $W/coord-prompt.md ")" = 11
check "the web coordinator's prompt file names its front" grep -q web "$W/coord-prompt.md"
check "d1's ear hears the letter sent while it was down" wait_for 60 mailbox_empty d1
check "the letter is read once" test "$(archived 'while down')" = 1
check "d1 is woken for it once" test "$(wakes d1 'while down')" = 1
# The request with the letter's text goes out only after the inbox call that emptied the mailbox.
check "d1's conversation survived: the request carried its brief turn" wait_for 30 history 'while down' "drones/d1/brief.md"
check "w1's ear, on front web's mail, hears its letter" wait_for 60 mailbox_empty_in "$W" w1
check "w1 reads it once, woken once" test "$(archived 'web while down') $(wakes w1 'web while down')" = "1 1"

echo "--- 4b. SIGKILL of the core alone: the holder keeps every session, the new core adopts them"
before=$(pids)
check "kill -9 the core" kill -9 "$(sb hc server status | json - 'd["pid"]')"
sleep 1
check "the core starts" sb hc server start
same_pids() { [ "$(pids)" = "$1" ]; }
check "no session was restarted" wait_for 30 same_pids "$before"

echo "--- 4c. SIGKILL of the core, its holders and every Claude Code (a crash, or a reboot)"
# A resumed program lost within 10 s of its start is not resumed again (the core's rapid-loss
# guard): give the sessions resumed in 4a that long.
sleep 10
victims="$(sb hc server status | json - '" ".join(str(p) for p in [d["pid"]] + [h["pid"] for h in d["holders"]])') $before"
check "kill -9 core, holders and sessions" kill -9 $victims
sleep 1
check "the core starts" sb hc server start
check "every session comes back in its conversation" wait_for 120 all_back
check "resumed sessions keep the resume-summary dialog out of reach" test "$(envof d1 CLAUDE_CODE_RESUME_TOKEN_THRESHOLD)" = 1000000000
check "every session runs in a new process" test -z "$(comm -12 <(tr ' ' '\n' <<<"$before" | sort) <(tr ' ' '\n' <<<"$(pids)" | sort) | grep .)"
tc=$(turn hive-coord)
check "d2 writes to the coordinator" sb env HIVE_DRONE=d2 hc-hive send coord 'after the crash' --body 'are you back'
check "the coordinator's ear wakes it and it reads the letter" wait_for 60 read_once 'after the crash'
check "the coordinator's woken turn ran" wait_for 60 turn_above hive-coord "$tc"
check "the web coordinator writes to w1" sb env HIVE_FRONT=web hc-hive send w1 'after the crash too' --body 'keep going'
check "w1's ear wakes it and it reads the letter" wait_for 60 mailbox_empty_in "$W" w1
check "w1's conversation survived" wait_for 30 history 'after the crash too' "fronts/web/drones/w1/brief.md"
tw=$(turn hive-coord-web)
check "w1 writes to its coordinator" sb env HIVE_DRONE=w1 HIVE_FRONT=web hc-hive send coord 'web after the crash' --body x
check "the web coordinator's ear wakes it and it reads the letter" wait_for 60 read_once 'web after the crash'
check "the web coordinator's woken turn ran" wait_for 60 turn_above hive-coord-web "$tw"
for t in $SESSIONS; do wait_for 60 idle "$t"; done
for t in $SESSIONS; do
  out=$(typed "$(sid_of "$t")"); rc=$?
  check "after the restarts, still nothing typed into the prompt of $t" test "$rc" = 0 -a -z "$out"
  [ -n "$out" ] && echo "$out"
done
for t in d1 d2 w1; do check "$t got its brief prompt once, across three restarts" test "$(briefs "$(sid_of "$t")")" = 1; done
check "the API saw no prompt but brief pointers and hook wake-ups" api_untyped
check "no restarted drone was taken for a dead one" test -z "$(grep -ls '"kind": "died"' "$H/mail/coord/"*.json "$H/mail/.archive/"*.json "$W/mail/coord/"*.json "$W/mail/.archive/"*.json)"

echo "--- 4d. /clear in d1, a letter told but not handled, then a restart before d1's next prompt"
# /clear makes a new session id whose transcript appears only after the hook ran: the restart must
# still --resume it, never start it as new with the brief. Typed on purpose, after the checks above.
sid0=$(sid_of d1)
sb hc send d1 /clear >/dev/null
cleared() { local s; s=$(sid_of d1) && [ "$s" != "$sid0" ] && [ -n "$(find "$SB/claude/projects" -name "$s.jsonl")" ]; }
check "the clear gives d1 a new session with a transcript" wait_for 30 cleared
sid1=$(sid_of d1)
wait_for 30 idle d1
check "the core stops" sb hc server stop
# A letter whose wake-up was told to the old process, which died before reading it.
check "a letter for d1 while the core is down" sb hc-hive send d1 'told before' --body 'told, never read'
told=$(grep -ls '"subject": "told before"' "$H/mail/d1/"*.json | head -1)
check "the letter is in d1's box" test -n "$told"
echo "${told##*/}" >>"$H/mail/d1/.ear.told"
check "the core starts" sb hc server start
check "d1 comes back in its cleared conversation (--resume)" wait_for 90 back d1
check "d1's resumed command line has no brief" test -n "$(fg_argv d1)" -a "$(fg_argv d1 | grep -c brief.md)" = 0
check "the cleared session never got the brief" test "$(briefs "$sid1")" = 0
check "the told letter is read after the restart" wait_for 60 mailbox_empty d1
check "it is read once" test "$(archived 'told before')" = 1
check "every session is back" wait_for 120 all_back

echo "=== 7. control: the transcript check catches typing"
sb hc send d2 "TYPED-BY-HC-SEND" >/dev/null
typed_into_d2() { local out; out=$(typed "$(json "$H/drones/d2/meta.json" 'd["session_id"]')") && [ -n "$out" ]; }
check "an hc send into d2 shows up as a typed prompt" wait_for 30 typed_into_d2

fi # part 2

if part 3; then
check "the swarm of section 1 comes up" swarm_up
echo "=== 8. hc kill of the coordinator: the drones keep running, the coordinator stays down"
before=$(SESSIONS="d1 d2" pids)
check "hc kill hive-coord" sb hc kill hive-coord
check "the coordinator is finished, not resumed" wait_for 15 finished "$COORD"
sleep 3
check "its drones (outlive_parent) run on in the same processes" test "$(SESSIONS="d1 d2" pids)" = "$before"

echo "=== 8b. coord-start typed into the shell a lost coordinator's terminal fell back to"
# A kept terminal whose Claude Code is lost with no session to resume comes back as a bare shell
# that still carries the coordinator's labels (a reboot leaves it so too). It is no coordinator:
# coord-start starts a fresh one, and must not end the shell it was typed into.
check "a new coordinator after the kill" sb hc-hive coord-start
STALE=$(json "$H/coord.json" 'd["terminal"]')
sid_stale=$(json "$H/coord.json" 'd["session_id"]')
fg_name() { term "$1" '(d.get("foreground") or {}).get("name") or ""'; }
role() { term "$1" 'd["labels"].get("hive.role", "")'; }
check "it settles" wait_for 60 idle "$STALE"
check "kill -9 its Claude Code alone" kill -9 "$(term "$STALE" 'd["pid"]')"
bare_shell() { [ "$(fg_name "$1")" = bash ]; }
check "its terminal falls back to a shell, still labelled coordinator" wait_for 30 bare_shell "$STALE"
check "the label is still there" same "$(role "$STALE")" coordinator
sb hc send "$STALE" 'hc-hive coord-start --model sonnet -- --fallback-model haiku --rc mine' >/dev/null # options 8c wants back
fresh() { local t; t=$(json "$H/coord.json" 'd["terminal"]') && [ "$t" != "$STALE" ] && [ "$(fg_name "$t")" = claude ] && idle "$t"; }
check "coord-start typed into that shell starts a coordinator in a terminal of its own" wait_for 60 fresh
check "in a new conversation, not the lost one" test "$(json "$H/coord.json" '(d["session_id"] != sys.argv[3], "--resume" in d["argv"])' "$sid_stale")" = "(True, False)"
check "the shell it was typed into lives on, a coordinator no more" same "$(term "$STALE" 'd["state"]'):$(fg_name "$STALE"):$(role "$STALE")" "live:bash:"
# A coordinator on its way back after a core start is no fallback shell: for as long as the
# shell's rc files take, its terminal's foreground is not Claude Code yet. Under bash it is the
# core's resume step, under zsh whatever command the rc runs.
FRESH=$(json "$H/coord.json" 'd["terminal"]')
resuming() { local n; n=$(fg_name "$FRESH") && [ -n "$n" ] && [ "$n" != claude ]; }
resumed() { same "$(json "$H/coord.json" 'd["terminal"]')" "$FRESH" && [ "$(fg_name "$FRESH")" = claude ] && idle "$FRESH"; }
for sh in bash zsh; do
  sleep 10 # the core's rapid-loss guard: a program resumed less than 10 s ago is not resumed again
  printf 'shell = ["%s"]\n' "$(command -v "$sh")" >"$SB/home/.config/herdr-core/config.toml"
  echo 'sleep 6' >"$SB/home/.${sh}rc"
  sb hc server stop >/dev/null
  check "$sh: the core starts, with a slow shell rc" sb hc server start
  check "$sh: the coordinator's terminal is on its way back, Claude Code not there yet" wait_for 15 resuming
  check "$sh: coord-start from elsewhere leaves a coordinator that is being resumed alone" grep -q 'runs already' <<<"$(sb hc-hive coord-start 2>&1)"
  rm -f "$SB/home/.${sh}rc"
  check "$sh: it comes back in its own terminal" wait_for 60 resumed
done
printf 'shell = ["/bin/bash"]\n' >"$SB/home/.config/herdr-core/config.toml"

echo "--- 8c. two core restarts within 10 s: coord-start brings the conversation back"
# need <label> <command...>: a check the rest of the section stands on; false when it fails.
need() { local n=$fails; check "$@"; [ "$fails" = "$n" ]; }
asleep() { [ "$(fg_name "$FRESH")" = sleep ]; }
# kept: the coordinator on record runs the kept session, resumed, and has settled.
kept() { local t; t=$(json "$H/coord.json" 'd["terminal"]') && [[ " $(fg_argv "$t") " == *" --resume $sid_kept "* ]] && idle "$t"; }
background() { pgrep -P "$(term "$FRESH" 'd["pid"]')" -xf 'sleep 301'; }
in_background() { background >/dev/null; }
no_background() { ! in_background; }
lost() { finished "$1" || bare_shell "$1"; }
two_restarts() {
  local turns out rc pid back log refused
  sid_kept=$(json "$H/coord.json" 'd["session_id"]')
  turns=$(turn "$FRESH")
  sb hc send "$FRESH" 'said before the two restarts' >/dev/null
  need "the coordinator has a conversation" wait_for 60 turn_above "$FRESH" "$turns" || return
  sleep 10 # so that the first restart resumes it, and only the second falls to the guard
  sb hc server stop >/dev/null; sb hc server start >/dev/null
  need "the first restart resumes it" wait_for 9 resumed || return
  echo 'sleep 302 & disown' >"$SB/home/.bashrc" # a helper of the shell's, not a job of the owner's
  sb hc server stop >/dev/null; sb hc server start >/dev/null
  need "the second leaves a bare shell" wait_for 30 bare_shell "$FRESH" || return
  sb hc send "$FRESH" 'sleep 300' >/dev/null
  rm -f "$SB/home/.bashrc"
  need "with a helper its rc started" pgrep -P "$(term "$FRESH" 'd["pid"]')" -xf 'sleep 302' || return
  need "a program runs in that shell" wait_for 15 asleep || return
  pid=$(term "$FRESH" 'd["foreground"]["pid"]')
  out=$(sb hc-hive coord-start 2>&1); rc=$?
  check "coord-start says that it is not Claude Code, and starts nothing" test "$rc" != 0 -a -n "$(grep "'sleep 300', not Claude Code" <<<"$out")" -a "$(json "$H/coord.json" 'd["terminal"]')" = "$FRESH"
  need "it is the sleep that gets ended" same "$(cat "/proc/$pid/comm")" sleep || return
  kill "$pid"
  need "the shell is bare again" wait_for 15 bare_shell "$FRESH" || return
  sb hc send "$FRESH" 'sleep 301 &' >/dev/null
  need "a program runs in that shell's background" wait_for 15 in_background || return
  out=$(sb hc-hive coord-start 2>&1); rc=$?
  check "coord-start names it, and ends nothing" test "$rc" != 0 -a -n "$(grep "'sleep 301', suspended or in the background" <<<"$out")" -a "$(term "$FRESH" 'd["state"]')" = live
  kill "$(background)"
  need "it is gone" wait_for 15 no_background || return
  # Rules that change while it is lost: a resumed Claude Code keeps the prompt it began with.
  mkdir -p "$H/text" && printf 'NEW-SITE-RULE\n' >"$H/text/coord.creed.md"
  out=$(sb hc-hive coord-start 2>&1)
  check "the rc's helper does not stop coord-start, which says that it resumed the conversation" grep -q 'RESUMED its previous conversation' <<<"$out"
  back=$(json "$H/coord.json" 'd["terminal"]')
  need "the same session runs again" wait_for 60 kept || return
  check "in a new terminal" test "$back" != "$FRESH"
  check "with the coordinator's settings and prompt" test "$(fg_argv "$back" | grep -- "--settings $H/coordinator-settings.json " | grep -c -- "--append-system-prompt-file $H/coord-prompt.md ")" = 1
  check "and the options it was started with" test "$(fg_argv "$back" | grep -- '--model sonnet ' | grep -- '--remote-control mine ' | grep -v hive-coord | grep -c -- '--fallback-model haiku')" = 1
  turns=$(turn "$back")
  sb hc send "$back" 'said after the two restarts' >/dev/null
  check "it answers" wait_for 60 turn_above "$back" "$turns"
  check "its next request carries the earlier conversation" history 'said after the two restarts' 'said before the two restarts'
  log=$(find "$SB/claude/projects" -name "$sid_kept.jsonl")
  check "it is told the rules as they are now" grep -q 'NEW-SITE-RULE' "$log"
  rm "$H/text/coord.creed.md"
  # A resume that Claude Code refuses ends the new terminal, with the old shell gone too.
  kill -9 "$(term "$back" 'd["pid"]')"
  need "its Claude Code is lost" wait_for 30 bare_shell "$back" || return
  cp "$log" "$SB/kept.jsonl" && : >"$log"
  need "coord-start tries to resume an unreadable transcript" sb hc-hive coord-start || return
  refused=$(json "$H/coord.json" 'd["terminal"]')
  need "in a terminal of its own" test -n "$refused" -a "$refused" != "$back" || return
  need "Claude Code refuses it" wait_for 30 lost "$refused" || return
  cp "$SB/kept.jsonl" "$log"
  sb hc-hive coord-start >/dev/null 2>&1
  check "the next coord-start still resumes the conversation" wait_for 60 kept
}
two_restarts

fi # part 3

if part 4; then
check "a coordinator comes up" coord_up
echo "=== 9. accounts and gate, shared with today's hive"
S=$SB/herdr-hive
sb_account alt
sb_account spare
cat >"$S/accounts.conf" <<EOF
max_age = 60
account spare    prio=1
account alt      prio=2
account default  prio=3
EOF
python3 -I - "$S/usage-cache.json" <<'EOF'
import json, sys, time
now = int(time.time())
week = {"spare": 100, "alt": 10, "default": 5}
json.dump({"accounts": {n: {"measured_at": now, "session_pct": None, "session_reset": None, "session_reset_text": None,
                            "week_pct": p, "week_reset": now + 3 * 86400, "week_reset_text": None} for n, p in week.items()}},
          open(sys.argv[1], "w"))
EOF
envbrief() { # envbrief <drone> <file>: the drone reports the CLAUDE_CONFIG_DIR its tools see
  cat >"$2" <<EOF
# Brief $1
Rules: sandbox
## Task
FAKE-RUN: printf 'STATUS: DONE\\n## Result\\ncfg=%s\\n' "\${CLAUDE_CONFIG_DIR-unset}" > $H/drones/$1/report.md
EOF
}
account_of() { json "$H/drones/$1/meta.json" 'd.get("account", "")'; }
envbrief da "$SB/work/da.md"
check "task da with no --account" sb hc-hive task da "$SB/work/da.md"
check "da lands on alt, the account with room (spare is full)" test "$(account_of da)" = alt
check "da runs with alt's CLAUDE_CONFIG_DIR" wait_for 90 grep -qx "cfg=$SB/home/.claude-alt" "$H/drones/da/report.md"
envbrief db "$SB/work/db.md"
check "task db --account default, from a caller on another account" sb env "CLAUDE_CONFIG_DIR=$SB/home/.claude-spare" hc-hive task db "$SB/work/db.md" --account default
check "db runs with no CLAUDE_CONFIG_DIR (the default account)" wait_for 90 grep -qx 'cfg=unset' "$H/drones/db/report.md"
envbrief dc "$SB/work/dc.md"
full_refused() { ! sb hc-hive task dc "$SB/work/dc.md" --account spare 2>"$SB/refusal.txt" && grep -q 'account spare has no room' "$SB/refusal.txt"; }
check "a named account without room is refused" full_refused
check "nothing was started for dc" test ! -e "$H/drones/dc/meta.json"
wait_for 60 acked da; wait_for 60 mailbox_empty da; wait_for 60 idle da # the answer to its report gives it one more turn
envbrief da "$SB/work/da2.md"
moved_refused() { ! sb hc-hive task da "$SB/work/da2.md" --account default 2>"$SB/refusal.txt" && grep -q 'runs on account alt' "$SB/refusal.txt"; }
check "--account for a running drone on another account is refused" moved_refused

gate_rc() { # gate_rc <want> <command...>: the command's exit code is <want>
  local want=$1; shift
  "$@" >/dev/null 2>&1; [ "$?" = "$want" ]
}
printf 'HIVE_GATE_CAPACITY=1\n' >"$S/hive.conf"
# tui_hive [VAR=value...] hive <args...>: today's hive on the shared dir. It wants herdr on PATH but
# its gate never calls it, so a stub that fails stands in, on a PATH only these calls get.
mkdir -p "$SB/tui-bin" && printf '#!/bin/sh\nexit 1\n' >"$SB/tui-bin/herdr" && chmod +x "$SB/tui-bin/herdr" && ln -s "$BUILD/hive" "$SB/tui-bin/hive"
tui_hive() { sb env "HIVE_DIR=$S" "PATH=$SB/tui-bin:$SB/bin:/usr/bin:/bin" "$@"; }
check "a drone of today's hive enters the gate" gate_rc 0 tui_hive HIVE_DRONE=tui1 hive gate enter 'tui build, ~1 min'
cat >"$SB/work/dg.md" <<EOF
# Brief dg
Rules: sandbox
## Task
FAKE-RUN: hc-hive gate enter 'dg build, ~1 min'; printf 'STATUS: DONE\\n## Result\\ngate=%s\\n' "\$?" > $H/drones/dg/report.md
EOF
check "task dg" sb hc-hive task dg "$SB/work/dg.md"
check "the hc-hive drone is refused while today's drone holds the window" wait_for 90 grep -qx 'gate=3' "$H/drones/dg/report.md"
check "today's drone releases" gate_rc 0 tui_hive HIVE_DRONE=tui1 hive gate release
check "an hc-hive drone enters" gate_rc 0 sb env HIVE_DRONE=dg hc-hive gate enter 'dg build, ~1 min'
check "today's drone is refused while the hc-hive drone holds the window" gate_rc 3 tui_hive HIVE_DRONE=tui1 hive gate enter 'tui build, ~1 min'
check "today's gate status names the hc-hive drone" grep -q ' dg ENTER ' <<<"$(tui_hive hive gate status 2>&1)"
check "the hc-hive drone releases" gate_rc 0 sb env HIVE_DRONE=dg hc-hive gate release
check "today's coordinator enters" gate_rc 0 tui_hive hive gate enter 'coord proof, ~1 min'
sb hc-hive gate release >/dev/null 2>&1
check "the hc-hive coordinator's release leaves today's coordinator's window open" gate_rc 3 tui_hive hive gate status
tui_hive hive gate release >/dev/null 2>&1

mkdir -p "$S/drones/tuidrone"
brief tuidrone "never" "$SB/work/tuidrone.md"
name_refused() { ! sb hc-hive task tuidrone "$SB/work/tuidrone.md" 2>"$SB/refusal.txt" && grep -q "taken by today's hive" "$SB/refusal.txt"; }
check "a drone name today's hive uses is refused" name_refused
check "nothing was started for it" test ! -e "$H/drones/tuidrone/meta.json"

# A start the core refuses leaves no drone behind: a terminal that is no drone holds the name.
check "a terminal that is no drone takes the name squat" sb hc run --bg --no-notify --name squat sleep 600
brief squat "never" "$SB/work/squat.md"
check "task squat fails on the core" test "$(sb hc-hive task squat "$SB/work/squat.md" >/dev/null 2>&1; echo $?)" != 0
check "the failed start left no drone directory" test ! -e "$H/drones/squat"
sb hc kill squat >/dev/null 2>&1

# The core gives every terminal its environment under the terminal's own: a caller's account must
# not reach it, and a default-account drone must not take one a core carries anyway.
core_env_clean() { local pid; pid=$(sb hc server status | json - 'd["pid"]') && [ -n "$pid" ] && ! tr '\0' '\n' <"/proc/$pid/environ" | grep -q '^CLAUDE_CONFIG_DIR='; }
sb hc server stop >/dev/null 2>&1
check "coord-start from a caller on another account auto-starts the core" sb env "CLAUDE_CONFIG_DIR=$SB/home/.claude-spare" hc-hive coord-start
check "the core it started carries no CLAUDE_CONFIG_DIR" core_env_clean
envbrief de "$SB/work/de.md"
check "task de --account default" sb env "CLAUDE_CONFIG_DIR=$SB/home/.claude-spare" hc-hive task de "$SB/work/de.md" --account default
check "de runs with no CLAUDE_CONFIG_DIR" wait_for 90 grep -qx 'cfg=unset' "$H/drones/de/report.md"
sb hc server stop >/dev/null 2>&1
check "a core started with CLAUDE_CONFIG_DIR in its own environment" sb env "CLAUDE_CONFIG_DIR=$SB/home/.claude-spare" hc server start
# Stopped twice within 10 s, the core leaves a bare shell: no coordinator that "runs already".
check "coord-start on it leaves a coordinator that runs" coord_up
envbrief df "$SB/work/df.md"
check "task df --account default" sb hc-hive task df "$SB/work/df.md" --account default
check "df runs with no CLAUDE_CONFIG_DIR, whatever the core carries" wait_for 90 grep -qx 'cfg=unset' "$H/drones/df/report.md"

echo "=== 8. the coordinator's settings, style and reminders; today's hive stays out"
P=$H/fronts/par
mkdir -p "$S/coord" "$H/coord"
printf 'STYLE-CARD line one\nSTYLE-CARD-RULE on a later line\n' >"$S/coord/style.md" # today's home: the shared fallback
printf '  PROMPT-REMINDER-LINE keep it short  \nsecond line is ignored\n' >"$H/coord/prompt-reminder.txt"
mkdir -p "$S/coord/par" && printf 'MAIL-REMINDER-LINE\n' >"$S/coord/par/mail-reminder.txt" # today's home of front par
printf 'MAIL-REMINDER-COMMON\n' >"$S/coord/mail-reminder.txt"
check "coord-start --front par" sb hc-hive --front par coord-start
check "the par coordinator settles" wait_for 60 idle hive-coord-par
settings_of() {
  json "$H/coordinator-settings.json" '(d["autoCompactEnabled"], d["autoCompactWindow"], d["env"]["CLAUDE_CODE_AUTO_COMPACT_WINDOW"], d["env"]["CLAUDE_CODE_IDLE_COMPACT_MIN_TOKENS"], d["env"]["HIVE_COORD_WARN_TOKENS"], sorted(e for e, gs in d["hooks"].items() for g in gs for h in g["hooks"] if " hook coord-" in h["command"] and "coord-ear" not in h["command"]))'
}
check "its settings carry auto-compaction, the 400k window, the idle floor and the coordinator hooks" \
  test "$(settings_of)" = "(True, 400000, '400000', '330000', '330000', ['PreCompact', 'SessionStart', 'Stop', 'UserPromptSubmit'])"
check "its hooks run with the guard's threshold" wait_for 10 grep -qx 'HIVE_COORD_WARN_TOKENS=330000' "$SB/par-env.txt"
check "  with the 400k window" grep -qx 'CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000' "$SB/par-env.txt"
check "  with the idle-compaction floor" grep -qx 'CLAUDE_CODE_IDLE_COMPACT_MIN_TOKENS=330000' "$SB/par-env.txt"
check "  and with hc-hive's marker" grep -qx 'HC_HIVE_ROLE=coordinator' "$SB/par-env.txt"
# style_in_prompt: the system prompt file its argv names ends with the style card, lines intact.
style_in_prompt() { term hive-coord-par 'open(d["argv"][d["argv"].index("--append-system-prompt-file")+1]).read().endswith("STYLE-CARD line one\nSTYLE-CARD-RULE on a later line\n") and not any("\n" in a for a in d["argv"])'; }
check "the style card from today's coordinator home is in its system prompt file, lines intact" test "$(style_in_prompt)" = True
# in_coord <text>: the par coordinator's transcript holds text (the stand-in API's log cuts long texts).
in_coord() {
  local f
  f=$(find -L "$SB/home" -path '*/projects/*' -name "$(json "$P/coord.json" 'd["session_id"]').jsonl" | head -1)
  [ -n "$f" ] && grep -qF -- "$1" "$f"
}
tp=$(turn hive-coord-par)
sb hc send hive-coord-par "PAR-TYPED-HELLO" >/dev/null
check "a typed message gets its turn" wait_for 60 turn_above hive-coord-par "$tp"
check "the prompt reminder rode along with it, trimmed, first line only" in_coord 'UserPromptSubmit hook additional context: PROMPT-REMINDER-LINE keep it short\n'
tp=$(turn hive-coord-par)
check "a letter to the par coordinator" sb env HIVE_DRONE=px HIVE_FRONT=par hc-hive send coord 'hello par' --body x
check "the coordinator is woken" wait_for 60 turn_above hive-coord-par "$tp"
check "its HIVE-MAIL line carries the mail reminder of its own front in today's hive" in_coord 'hello par — run: hc-hive inbox — MAIL-REMINDER-LINE'
check "today's coord-start-alarm stayed silent in every hc-hive session of this suite" test ! -s "$SB/alarm.log"
[ -s "$SB/alarm.log" ] && sed 's/^/      /' "$SB/alarm.log"
# Today's hive run in the coordinator's terminal: its environment, today's hive on PATH.
coord_env() { grep -E '^(HOME|HIVE_DIR|HIVE_FRONT|HC_HIVE_ROLE|HIVE_SHARED_DIR)=' "$SB/par-env.txt"; }
hive_in_coord() { local -a e; mapfile -t e < <(coord_env); sb env "${e[@]}" "PATH=$SB/tui-bin:$SB/bin:/usr/bin:/bin" hive status; }
refused_in_coord() { ! hive_in_coord >"$SB/hs.out" 2>&1 && grep -q "is hc-hive's data directory" "$SB/hs.out"; }
check "today's 'hive status' in the coordinator's environment refuses hc-hive's HIVE_DIR" refused_in_coord
check "  and lists none of hc-hive's drones" test "$(grep -cw 'da\|db\|dg' "$SB/hs.out")" = 0
check "  while today's hive works on its own HIVE_DIR" gate_rc 0 tui_hive hive gate status
# HIVE_DIR exported for a hive of today's kept elsewhere: hc-hive run in that shell leaves it usable.
T=$SB/tui-elsewhere
mkdir -p "$T/drones/tp" && printf '{"name": "tp", "pane_id": "w1:p1"}\n' >"$T/drones/tp/meta.json"
check "hc-hive runs with HIVE_DIR on a directory of today's hive" gate_rc 0 sb env "HIVE_DIR=$T" hc-hive state --json
check "  and today's hive still works there" gate_rc 0 tui_hive "HIVE_DIR=$T" hive gate queue
: >"$T/.hc-hive-dir"
check "  and names the marker to remove when an older hc-hive left one" grep -q "remove $T/.hc-hive-dir" <<<"$(tui_hive "HIVE_DIR=$T" hive gate queue 2>&1)"
rm -rf "$T"
coord_hook() { # coord_hook <hook> <payload>: an hc-hive hook as the par coordinator runs it
  local -a e; mapfile -t e < <(coord_env); sb env "${e[@]}" hc-hive hook "$1" <<<"$2"
}
check "a new session with no drone in flight gets no board" test -z "$(coord_hook coord-creed '{"session_id":"s","source":"startup"}')"
mkdir -p "$P/drones/pj" && printf '# Brief pj\nRules: sandbox\n## Task\nnothing yet\n' >"$P/drones/pj/brief.md"
coord_hook coord-creed '{"session_id":"s","source":"compact","hook_event_name":"SessionStart"}' >"$SB/creed.out"
check "the creed is in the coordinator's system prompt" grep -q 'Never type into a drone' "$P/coord-prompt.md"
check "after a compaction the board comes, naming the drone in flight" grep -q '^  pj ' "$SB/creed.out"
check "  and not the creed again" test "$(grep -c 'Never type into a drone' "$SB/creed.out")" = 0
mkdir -p "$H/text" && printf 'SITE-RULE\n' >"$H/text/coord.creed.md" && printf 'SITE-DOC\n' >"$H/text/skill.doc.md"
printf 'HIVE_CREED_MODE=replace\n' >"$H/hive.conf"
coord_hook coord-creed '{"session_id":"s","source":"compact","hook_event_name":"SessionStart"}' >"$SB/creed.out"
check "rules the session was not started with come along: a site's own, instead of hc-hive's" \
  test "$(grep -c '^SITE-RULE$' "$SB/creed.out"):$(grep -c 'Never type into a drone' "$SB/creed.out")" = 1:0
printf 'LONG-RULES %s\n' "$(seq -s ' ' 3000)" >"$H/text/coord.creed.md"
coord_hook coord-creed '{"session_id":"s","source":"compact","hook_event_name":"SessionStart"}' >"$SB/creed.out"
check "rules too long for a hook are left in a file it names" \
  test "$(grep -c "$P/coord-rules.md: read it in full now" "$SB/creed.out"):$(grep -c '^  pj ' "$SB/creed.out"):$(grep -c LONG-RULES "$P/coord-rules.md")" = 1:1:1
sb hc-hive guide >"$SB/guide.out"
check "the guide ends with the site's additions" test "$(tail -1 "$SB/guide.out")" = SITE-DOC
check "  and neither it nor the prompt names a herdr or hive command" \
  test "$(cat "$SB/guide.out" "$P/coord-prompt.md" | grep -cE "herdr([^-]|$)|'hive |\`hive |(^|[^-])hive (inbox|status|task)")" = 0
rm "$H/text/coord.creed.md" "$H/text/skill.doc.md" "$H/hive.conf"
coord_hook coord-creed '{"session_id":"s","source":"startup","hook_event_name":"SessionStart"}' >"$SB/board.out"
check "a new session beside a drone in flight gets the board" grep -q '^  pj ' "$SB/board.out"
check "  without the creed" test "$(grep -c 'Never type into a drone' "$SB/board.out")" = 0
check "the PreCompact brief names the front and hc-hive" grep -q "front 'par' of hc-hive" <<<"$(coord_hook coord-compact '{"session_id":"s"}')"
python3 -I -c 'import json; print(json.dumps({"type":"assistant","message":{"model":"m","usage":{"input_tokens":10,"cache_read_input_tokens":340000,"cache_creation_input_tokens":0}}}))' >"$SB/work/big.jsonl"
guard() { coord_hook coord-guard '{"session_id":"g1","transcript_path":"'"$SB/work/big.jsonl"'","hook_event_name":"Stop","stop_hook_active":true}'; } # as in a turn that mail started
check "the context guard blocks a turn end past 330k" grep -q '"decision": *"block"' <<<"$(guard)"
check "  once per epoch, its state in the front's directory" test -z "$(guard)" -a -s "$P/.context-guard"
check "  and never in a drone" test -z "$(sb env HC_HIVE_ROLE=drone HIVE_DRONE=pj hc-hive hook coord-guard <<<'{}')"

echo "=== 10. a drone's end is never unheard; revive brings it back in its conversation"
printf 'HIVE_REVIVE_AGAIN=0\n' >"$H/hive.conf" # takes the default: 10b's second death is not revived
check "a coordinator runs" sb hc-hive coord-start
check "the coordinator settles" wait_for 60 idle hive-coord
killed_flag() { sb hc-hive state --json | json - '[x["killed"] for f in d["fronts"] for x in f["drones"] if x["name"] == "'"$1"'"][0]'; }
cat >"$SB/work/dk.md" <<EOF
# Brief dk
Rules: sandbox
## Task
FAKE-RUN: sleep 120
EOF
check "task dk, a long turn" sb hc-hive task dk "$SB/work/dk.md"
check "dk works" wait_for 60 working dk
check "state: dk is not killed while it runs" test "$(killed_flag dk)" = False
check "hc kill dk mid-turn, without a report" sb hc kill dk
check "the coordinator gets a letter that dk died, and reads it" wait_for 60 read_letter dk died 'died without a report: killed'
check "state tells the kill from a crash" test "$(killed_flag dk)" = True
dk_old=$(json "$H/drones/dk/meta.json" 'd["terminal"]')
check "revive dk" sb hc-hive revive dk
check "dk resumes its session in a new terminal" wait_for 90 back dk
check "under the coordinator" same "$(term dk 'd["parent"]')" "$(json "$H/coord.json" 'd["terminal"]')"
check "the coordinator writes to dk" sb hc-hive send dk 'after revive' --body 'go on'
check "dk reads it" wait_for 60 mailbox_empty dk
check "dk's conversation survived the kill: the request carried its brief turn" wait_for 30 history 'after revive' "drones/dk/brief.md"
check "one letter for one death" test "$(letter_in dk died 'died without a report')" = 1

echo "--- 10b. a lone SIGKILL of a drone's Claude Code: revived by itself, in its conversation"
wait_for 60 idle dk
dk_t=$(term dk 'd["address"]')
check "kill -9 dk's Claude Code, core and holder alive" kill -9 "$(term dk 'd["pid"]')"
check "the coordinator is told dk was revived, and reads it" wait_for 90 read_letter dk died "revived in"
check "dk resumes its session again" wait_for 90 back dk
check "in a new terminal" test "$(term dk 'd["address"]')" != "$dk_t"
check "the shell its old terminal fell back to is ended" test "$(term "$dk_t" 'd["state"]')" = finished
check "no letter that dk died" test "$(letter_in dk died 'died without a report')" = 1
check "the coordinator writes to dk again" sb hc-hive send dk 'after sigkill' --body 'go on'
check "dk reads it" wait_for 60 mailbox_empty dk
check "dk's conversation survived the SIGKILL" wait_for 30 history 'after sigkill' "drones/dk/brief.md"
wait_for 60 idle dk
dk_t=$(term dk 'd["address"]')
check "kill -9 dk's Claude Code again, right after the revive" kill -9 "$(term dk 'd["pid"]')"
check "the coordinator is told dk died again and was not revived" wait_for 90 read_letter dk died 'died again after a revive, not revived'
check "dk was revived once, and its terminal is left a shell" test "$(letter_in dk died 'revived in'):$(term dk 'd["address"]'):$(term "$dk_t" '(d.get("foreground") or {}).get("name")')" = "1:$dk_t:bash"

echo "--- 10c. revive onto another account, which sees the transcript"
python3 -I - "$S/usage-cache.json" <<'EOF'
import json, sys, time
now = int(time.time())
week = {"spare": 100, "alt": 10, "default": 5}
json.dump({"accounts": {n: {"measured_at": now, "session_pct": None, "session_reset": None, "session_reset_text": None,
                            "week_pct": p, "week_reset": now + 3 * 86400, "week_reset_text": None} for n, p in week.items()}},
          open(sys.argv[1], "w"))
EOF
sb_account share
mkdir -p "$SB/home/.claude/projects" && ln -s "$SB/home/.claude/projects" "$SB/home/.claude-share/projects"
brief dr "dr first" "$SB/work/dr.md"
check "task dr --account share (its projects/ shared with the default account)" sb hc-hive task dr "$SB/work/dr.md" --account share
check "dr writes its report" wait_for 90 has_file "$H/drones/dr/report.md"
wait_for 60 idle dr
dr_t=$(term dr 'd["address"]')
refused() { # refused <text> <hc-hive args...>
  local text=$1; shift
  ! sb hc-hive "$@" 2>"$SB/refusal.txt" && grep -q -- "$text" "$SB/refusal.txt"
}
check "a revive onto an account that does not see the session is refused" refused 'does not see session' revive dr --account alt
check "a revive onto a full account is refused" refused 'has no room' revive dr --account spare
check "the refusals left dr running where it was" same "$(term dr 'd["address"]')" "$dr_t"
check "revive dr --account default" sb hc-hive revive dr --account default
check "dr resumes its session on the default account" wait_for 90 back dr
check "with no CLAUDE_CONFIG_DIR" test -z "$(envof dr CLAUDE_CONFIG_DIR)"
check "its meta names the default account" test "$(account_of dr)" = default
check "the coordinator writes to dr" sb hc-hive send dr 'dr after the move' --body 'go on'
check "dr reads it" wait_for 60 mailbox_empty dr
check "dr's conversation came along" wait_for 30 history 'dr after the move' "drones/dr/brief.md"

fi # part 4

if part 5; then
check "a coordinator comes up" coord_up
echo "=== 11. inbox: one sender's letters, and waiting for them"
mkdir -p "$H/drones/dw" && printf '{"name": "dw", "role": "drone"}\n' >"$H/drones/dw/meta.json"
check "d1 writes to dw" sb env HIVE_DRONE=d1 hc-hive send dw 'from d1 to dw' --body x
check "the coordinator writes to dw" sb hc-hive send dw 'from coord to dw' --body y
check "inbox --from coord" sb env HIVE_DRONE=dw hc-hive inbox --from coord >"$SB/inbox.txt"
check "it shows the coordinator's letter" grep -q 'from coord to dw' "$SB/inbox.txt"
check "and not d1's" test "$(grep -c 'from d1 to dw' "$SB/inbox.txt")" = 0
check "d1's letter stays in the mailbox" test "$(ls "$H/mail/dw" | wc -l)" = 1
(sleep 3; sb hc-hive send dw 'late answer' --body z >/dev/null) &
late=$!
waited() { local t0=$SECONDS; sb env HIVE_DRONE=dw hc-hive inbox --from coord --wait=30 >"$SB/inbox.txt" && grep -q 'late answer' "$SB/inbox.txt" && [ $((SECONDS - t0)) -lt 25 ]; }
check "inbox --from coord --wait returns when the answer lands" waited
gives_up() { sb env HIVE_DRONE=dw hc-hive inbox --from coord --wait=2 >/dev/null; [ $? = 1 ]; }
check "inbox --wait exits 1 when nothing came" gives_up
wait "$late"

echo "=== 12. a letter reaches a working drone after its next tool call, labelled as mail"
mkdir -p "$H/next" && printf 'FAKE-RUN: sleep 10\n' >"$H/next/brief.md"
cat >"$SB/work/dm.md" <<EOF
# Brief dm
Rules: sandbox
## Task
FAKE-RUN: sleep 10
EOF
# absorbed <drone> <text>: Claude Code took a wake-up naming text into the turn that was running.
absorbed() {
  local f; f=$(find -L "$SB/home" -path '*/projects/*' -name "$(sid_of "$1").jsonl" | head -1)
  [ -n "$f" ] && python3 -I -c '
import json, sys
for l in open(sys.argv[1]):
    e = json.loads(l)
    if e.get("type") == "queue-operation" and e.get("reason") == "absorbed_mid_turn" and sys.argv[2] in (e.get("content") or ""):
        sys.exit(0)
sys.exit(1)' "$f" "$2"
}
check "task dm" sb hc-hive task dm "$SB/work/dm.md"
check "dm works" wait_for 60 working dm
sleep 2
check "a letter for dm while its tool runs" sb hc-hive send dm 'first mid-turn' --body "Read $H/next/brief.md and carry out the task it describes."
check "dm reads it" wait_for 60 mailbox_empty dm
check "a second letter while its next tool runs" sb hc-hive send dm 'second mid-turn' --body x
check "dm reads the second one too" wait_for 60 mailbox_empty dm
check "the first is taken into the running turn" absorbed dm 'first mid-turn'
check "the second is taken into the same turn, after the next tool call" absorbed dm 'second mid-turn'
sb hc read dm --lines 300 >"$SB/dm-screen.txt"
check "the wake-up is labelled as swarm mail" grep -q 'hc-hive: swarm mail' "$SB/dm-screen.txt"
check "and not as a hook error" test "$(grep -c 'hook blocking error\|Stop hook feedback' "$SB/dm-screen.txt")" = 0

echo "=== 13. the drone's soft context guard holds the turn end that crosses its limit"
printf 'HIVE_DRONE_WARN_TOKENS=5\n' >"$H/hive.conf"
cat >"$SB/work/dx.md" <<EOF
# Brief dx
Rules: sandbox
## Task
FAKE-RUN: true
EOF
api_saw() { grep -q "$1" "$SB_API_LOG"; }
check "task dx" sb hc-hive task dx "$SB/work/dx.md"
check "dx's turn end is held: the model is asked for a handoff" wait_for 90 api_saw 'Context limit 0k'
limit_letter() { [ "$(letter_in dx done 'context limit 0k')" = 1 ]; }
check "the letter that follows names the limit" wait_for 60 limit_letter
# dx_next [line]: dx's next task, with that line in its brief, is read and its turn is over.
dx_next() {
  local t
  wait_for 60 mailbox_empty dx && wait_for 60 idle dx && t=$(turn dx) && sed "s/^Rules:.*/&\n${1:-}/" "$SB/work/dx.md" >"$SB/work/dx2.md" &&
    sb hc-hive task dx "$SB/work/dx2.md" && wait_for 60 turn_above dx "$t" && wait_for 60 mailbox_empty dx
}
dx_guard() { json "$H/drones/dx/.ctx-guard" '(d["limit"], d.get("warned_at"))'; }
check "dx's next task, with 'Context: large'" dx_next 'Context: large'
check "  has no limit" test "$(dx_guard)" = "('off', None)"
check "  and names none in its letter" limit_letter
check "the task after it, without the line" dx_next
limit_letters() { [ "$(letter_in dx done 'context limit 0k')" = 2 ]; }
check "  is held at the default limit again: each task starts the guard afresh" wait_for 60 limit_letters
: >"$H/hive.conf"

echo "=== 14. mail a drone does not read reaches the coordinator as a reminder"
printf 'HIVE_MAIL_OVERDUE=3\n' >"$H/hive.conf"
check "a letter makes the coordinator's ear start again, with the setting" sb env HIVE_DRONE=d1 hc-hive send coord 'nudge' --body x
check "the coordinator is told that dw has not read d1's letter" wait_for 60 read_letter hc-hive stranded 'dw has not read 1 letter'
check "told once" test "$(letter_in hc-hive stranded 'dw has not read')" = 1
: >"$H/hive.conf"

echo "=== 15. a letter for a coordinator that does not run raises a desktop notice"
printf '#!/bin/sh\necho "$*" >>%s/notify.log\n' "$SB" >"$SB/bin/notify-send" && chmod +x "$SB/bin/notify-send"
check "with the coordinator running, a letter to it" sb env HIVE_DRONE=d1 HIVE_UNHEARD_RENOTIFY=0 hc-hive send coord 'heard' --body x
check "raises no notice" test ! -e "$SB/notify.log"
check "hc kill hive-coord" sb hc kill hive-coord
check "a drone writes to the coordinator" sb env HIVE_DRONE=d1 HIVE_UNHEARD_RENOTIFY=0 hc-hive send coord 'nobody home' --body x
check "a desktop notice names the letter" grep -q 'nobody home' "$SB/notify.log"

echo "=== 15b. another machine's coordinator of the same front is not this one's"
check "a second machine connects" sb_machine box
check "it starts a coordinator of its own" sb_on box hc-hive coord-start
THEIRS=box/$(json "$SB/box/hc-hive/coord.json" 'd["terminal"]')
their_pid=$(term "$THEIRS" 'd["pid"]')
# ours: a live coordinator of this core is on record.
ours() { local t; t=$(json "$H/coord.json" 'd["terminal"]') && [[ $t = t* ]] && [ "$(term "$t" 'd["state"]')" = live ]; }
check "this core lists it as a coordinator of the front" grep -q "\"$THEIRS\"" <<<"$(sb hc ls --json --label hive.role=coordinator --label hive.front=default)"
check "coord-start after the kill of the one here" sb hc-hive coord-start
check "starts one here" ours
check "hc kill it" sb hc kill hive-coord
# What a coord-start that did not get to its end leaves behind.
python3 -I -c 'import json,sys; p=sys.argv[1]; d=json.load(open(p)); d["terminal"]=""; json.dump(d, open(p, "w"))' "$H/coord.json"
check "coord-start on a record without a terminal" sb hc-hive coord-start
check "starts one here too" ours
check "the other machine's runs on in the same process" test -n "$their_pid" -a "$(term "$THEIRS" '(d["state"], d["pid"])')" = "('live', $their_pid)"
fi # part 5

if part 6 || part 7; then source "$HERE/opencode.sh"; fi
if part 8; then source "$HERE/codex.sh"; fi
if part 9; then source "$HERE/stuck.sh"; fi
if part 10 || part 11; then source "$HERE/remote.sh"; fi
if part 12 || part 13; then source "$HERE/coord-codex.sh"; fi
if part 14 || part 15; then source "$HERE/coord-opencode.sh"; fi
if part 16; then source "$HERE/clean.sh"; fi
if part 17; then source "$HERE/rename.sh"; fi

echo
[ "$fails" = 0 ] && { echo "hc-hive suite: all passed"; exit 0; }
echo "hc-hive suite: $fails failed"
exit 1
