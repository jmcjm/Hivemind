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
#      refused. Nothing is typed into any prompt.
#   2. drafts: a person's half-typed text in the coordinator's and in a drone's prompt survives a
#      mail delivery that wakes the session.
#   3. remote control: --remote-control reaches Claude Code's argv with its name, before the
#      prompt, and the recorded argv a resume starts from keeps it.
#   4. control: a prompt typed with hc send is caught by the check that found none above.
#
# HC_HIVE_CACHE: where the pinned binaries are kept (default ~/.cache/hc-hive-tests).
set -uo pipefail
export LC_ALL=C.UTF-8 TZ=UTC
HERE=$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)
ROOT=$(cd "$HERE/../.." && pwd)
CACHE=${HC_HIVE_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/hc-hive-tests}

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
    sleep 1
  done
}

"$HERE/fetch.sh" "$CACHE" || { echo "cannot fetch the pinned hc and Claude Code" >&2; exit 2; }
BUILD=$(mktemp -d)
(cd "$ROOT" && CGO_ENABLED=0 go build -o "$BUILD/hc-hive" ./cmd/hc-hive) || { echo "cannot build hc-hive" >&2; exit 2; }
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

# json <file|-> <python expression over d>: one value of a JSON document.
json() { python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1]) if sys.argv[1]!="-" else sys.stdin); print(eval(sys.argv[2]))' "$@"; }
term() { sb hc get "$1" | json - "$2"; }
turn() { term "$1" 'd["turn"]'; }
# idle <terminal>: its agent reports a state, and it is not working. No answer is not idle.
idle() { local s; s=$(term "$1" '(d.get("status") or {}).get("state") or ""') && [ -n "$s" ] && [ "$s" != working ]; }
turn_above() { [ "$(turn "$1")" -gt "$2" ] && idle "$1"; }
has_file() { [ -s "$1" ]; }
# acked <drone>: the coordinator's answer to the drone's report was written and read.
acked() { grep -ls 'ack: report read' "$H/mail/.archive/"*-coord.json | xargs -r grep -qs "\"to\": \"$1\""; }
# mailbox_empty <who>: the mailbox exists (its ear made it) and holds no letter.
mailbox_empty() { [ -d "$H/mail/$1" ] && [ -z "$(ls "$H/mail/$1/")" ]; }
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

printf -- '- Work only inside the sandbox.\n' >"$SB/herdr-hive/rules/sandbox.md"
cd "$SB/work" || exit 2

echo "=== 1. swarm: coordinator, two nested drones, brief -> report -> mail -> wake-up"
check "coord-start" sb hc-hive coord-start --remote-control
check "the coordinator settles" wait_for 60 idle hive-coord
COORD=$(json "$H/coord.json" 'd["terminal"]')
brief d1 "d1 first" "$SB/work/d1.md"
brief d2 "d2 first" "$SB/work/d2.md"
check "task d1 starts the drone" sb hc-hive task d1 "$SB/work/d1.md"
check "task d2 starts the drone" sb hc-hive task d2 "$SB/work/d2.md" --remote-control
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
check "the coordinator is placed in the app's hive space and pinned" test "$(term hive-coord 'd["labels"]["herdr.space"]+" "+d["labels"]["herdr.pinned"]')" = "hive 1"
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
working() { [ "$(term "$1" '(d.get("status") or {}).get("state") or ""')" = working ]; }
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
check "d3 runs its first brief" wait_for 90 grep -q 'd3 first' "$H/drones/d3/report.md"
for t in hive-coord d1 d2 d3; do wait_for 60 idle "$t"; done

# Every prompt a session got, from its transcript: a prompt of human origin that is not the
# drone's brief pointer would be something typed into it.
typed() { # typed <session-id>: human-origin prompts that are not a brief pointer; fails without a transcript
  local f
  [ -n "$1" ] && f=$(find "$SB/claude/projects" -name "$1.jsonl" | head -1)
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
for who in coord d1 d2; do
  meta=$H/drones/$who/meta.json; [ "$who" = coord ] && meta=$H/coord.json
  sid=$(json "$meta" 'd["session_id"]')
  out=$(typed "$sid"); rc=$?
  check "nothing typed into the prompt of $who (transcript)" test "$rc" = 0 -a -z "$out"
  [ -n "$out" ] && echo "$out"
done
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

echo "=== 3. --remote-control passes through"
check "the coordinator runs with --remote-control hive-coord" test "$(term hive-coord '" ".join(d["argv"])' | grep -c -- '--remote-control hive-coord')" = 1
check "d2 runs with --remote-control d2 before its prompt" test "$(term d2 'd["argv"][d["argv"].index("--remote-control")+1]+" "+d["argv"][-2]')" = "d2 --"
check "d2's recorded argv (what a resume starts) keeps it and holds no prompt" test "$(json "$H/drones/d2/meta.json" '("--remote-control" in d["argv"], "--" in d["argv"])')" = "(True, False)"

echo "=== 4. control: the transcript check catches typing"
sb hc send d2 "TYPED-BY-HC-SEND" >/dev/null
typed_into_d2() { local out; out=$(typed "$(json "$H/drones/d2/meta.json" 'd["session_id"]')") && [ -n "$out" ]; }
check "an hc send into d2 shows up as a typed prompt" wait_for 30 typed_into_d2

echo
[ "$fails" = 0 ] && { echo "hc-hive suite: all passed"; exit 0; }
echo "hc-hive suite: $fails failed"
exit 1
