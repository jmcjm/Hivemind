# tests/hc-hive/opencode.sh — section 16 of test-hc-hive.sh (sourced): drones on opencode. 16 to 16c
# are part 6 of the suite, 16d to 16g are part 7.
#
# A real opencode against the stand-in API, as a provider of the sandbox's own opencode config. The
# sandbox's ANTHROPIC_API_KEY gives opencode a second provider, whose default model must never run.
echo "=== 16. opencode drones"
check "a coordinator runs" sb hc-hive coord-start
check "the coordinator settles" wait_for 60 idle hive-coord
mkdir -p "$SB/home/.config/opencode" "$SB/work/oc"
cat >"$SB/home/.config/opencode/opencode.json" <<EOF
{"providers": {"standin": {"name": "standin", "package": "@ai-sdk/anthropic",
  "settings": {"baseURL": "http://127.0.0.1:$SB_PORT/v1", "apiKey": "$SB_KEY"}, "models": {"fake-1": {"name": "fake"}}}}}
EOF
echo 'MARK-OWNER: the global rules' >"$SB/claude/CLAUDE.md"
echo 'MARK-PROJECT: the rules of the project' >"$SB/work/oc/CLAUDE.md"
git init -q --bare "$SB/work/remote.git"
git -C "$SB/work/oc" init -q -b main && git -C "$SB/work/oc" remote add origin "$SB/work/remote.git"
git -C "$SB/work/oc" -c user.name=t -c user.email=t@localhost commit -q --allow-empty -m one

octask() { local n=$1; shift; sb hc-hive task "$n" "$SB/work/$n.md" --engine opencode --cwd "$SB/work/oc" "$@"; }
ocbrief() { printf '# Brief %s\nRules: sandbox\n## Task\n%s\n' "$1" "$2" >"$SB/work/$1.md"; }
oc_sid() { json "$H/drones/$1/meta.json" 'd["session_id"]'; }
oc_argv() { term "$1" '" ".join((d.get("foreground") or {}).get("argv") or [])'; }
oc_refused() { ! octask "${@:2}" >"$SB/refusal.txt" 2>&1 && grep -q -- "$1" "$SB/refusal.txt" && [ ! -e "$H/drones/$2" ]; }
# oc_letter <drone> <kind> <text>: letters of the drone to the coordinator, read or not.
# (An empty mailbox makes the first grep fail, which pipefail would pass on.)
oc_letter() { { grep -ls "\"from\": \"$1\"" "$H/mail/coord/"*.json "$H/mail/.archive/"*.json 2>/dev/null || true; } | xargs -r grep -ls "\"kind\": \"$2\"" | xargs -r grep -ls -- "$3" | grep -q .; }
# api <drone> <expression over r, the drone's logged requests>
api() { python3 -I -c 'import json,sys; r=[e for e in map(json.loads,open(sys.argv[1])) if e.get("session")==sys.argv[2] and e.get("tools")]; print(eval(sys.argv[3]))' "$SB_API_LOG" "$(oc_sid "$1")" "$2"; }
# briefs <drone>: how often its brief was submitted, over all sessions there ever were.
briefs() { python3 -I -c 'import json,sys
n={}
for e in map(json.loads,open(sys.argv[1])):
    s=e.get("session"); n[s]=max(n.get(s,0), sum(sys.argv[2]+"/brief.md" in t for t in e.get("user_texts",[])))
print(sum(n.values()))' "$SB_API_LOG" "$1"; }
declare -A SID # the session each drone had before anything was restarted

if part 6; then
ocbrief o1 "FAKE-RUN: printf 'STATUS: DONE\\n## Result\\no1 first\\n' > $H/drones/o1/report.md"
check "no model: refused before anything starts" oc_refused 'needs a model' o1
check "a model without a provider is refused" oc_refused 'takes <provider>/<model>' o1 --model fake-1
printf 'HIVE_ENGINE=opencode\nHIVE_OPENCODE_MODEL=standin/fake-1\n' >"$H/hive.conf"
check "task o1, engine and model from hive.conf" sb env 'HIVE_OPENCODE_DENY=terraform apply*' hc-hive task o1 "$SB/work/o1.md" --cwd "$SB/work/oc" --account spare >"$SB/o1.out"
: >"$H/hive.conf"
check "--account is named as ignored" grep -q -- '--account is ignored for o1' "$SB/o1.out"
check "o1 executes its brief" wait_for 60 has_file "$H/drones/o1/report.md"
check "the coordinator is woken by its letter and answers" wait_for 60 acked o1
check "the answer wakes the idle o1, which reads it" wait_for 60 mailbox_empty o1
check "o1 settles, by opencode's own status" wait_for 30 idle o1
check "hc ls shows it idle, under the coordinator" test "$(sb hc ls --json | json - '[(t["parent"], t["status"]) for t in d["terminals"] if t["name"] == "o1"]')" = "[('$(json "$H/coord.json" 'd["terminal"]')', 'idle')]"
check "every request ran on the drone's model" test "$(api o1 'len(r) > 1 and {e["model"] for e in r}')" = "{'fake-1'}"
check "the model got the owner's and the project's CLAUDE.md" test "$(api o1 'r[0]["marks"]')" = "['MARK-OWNER', 'MARK-PROJECT']"
check "and the swarm protocol" test "$(api o1 'r[0]["protocol_of"]')" = "['o1']"
SID[o1]=$(oc_sid o1)
ocbrief o1b 'FAKE-RUN: true'
sb hc-hive task o1 "$SB/work/o1b.md" --model standin/other >"$SB/refusal.txt" 2>&1
check "another --model for the running o1 is refused" grep -q 'o1 runs on standin/fake-1' "$SB/refusal.txt"
sb hc-hive task o1 "$SB/work/o1b.md" >"$SB/refusal.txt" 2>&1
check "so is a task without the deny list o1 was started with" grep -q 'another HIVE_OPENCODE_DENY.*hc kill o1' "$SB/refusal.txt"

ocbrief o6 'FAKE-RUN: true'
check "task o6, on a model opencode does not know" octask o6 --model standin/nope

echo "--- 16b. a letter leaves a person's draft alone, and reaches a running turn"
check "a person types into o1" sb python3 -I "$HERE/person-types.py" o1 "DRAFT-O1 half typed"
check "a letter for o1" sb hc-hive send o1 'beside a draft' --body x
check "o1 reads it" wait_for 60 mailbox_empty o1
wait_for 30 idle o1
check "the draft is still in its prompt" grep -q 'DRAFT-O1 half typed' <<<"$(sb hc read o1 --lines 30)"
check "and never reached the API" test "$(grep -c 'DRAFT-O1' "$SB_API_LOG")" = 0
ocbrief o2 'FAKE-RUN: sleep 8'
check "task o2, a long turn" octask o2 --model standin/fake-1
o2_works() { [ "$(term o2 '(d.get("status") or {}).get("state") or ""')" = working ]; }
check "o2 works" wait_for 30 o2_works
check "a letter while its command runs" sb hc-hive send o2 'mid-turn' --body x
check "o2 reads it" wait_for 60 mailbox_empty o2
check "in the turn that was running" test "$(api o2 'any("mid-turn" in t and "HIVE-MAIL" in t for t in r[1]["user_texts"])')" = True
wait_for 30 idle o2
SID[o2]=$(oc_sid o2)

echo "--- 16c. a denied command, a failed turn"
ocbrief o3 'FAKE-RUN: git push origin main'
check "task o3, which pushes" octask o3 --model standin/fake-1
check "its turn ends" wait_for 60 oc_letter o3 done 'turn ended'
check "it tried to, and opencode refused" test "$(api o3 'r[0]["arg"] == "git push origin main" and any("denied" in t or "rejected" in t for t in r[1]["user_texts"])')" = True
check "nothing was pushed" test -z "$(git -C "$SB/work/remote.git" for-each-ref)"
check "though git itself would have done it" git -C "$SB/work/oc" push -q origin main
ocbrief o4 'FAKE-FAIL: FAKE-OUTAGE of the provider'
check "task o4, whose turn fails" octask o4 --model standin/fake-1
check "the coordinator hears of it, with the reason" wait_for 60 oc_letter o4 done 'FAKE-OUTAGE'
check "in a letter loud enough to wake it" oc_letter o4 done 'turn failed (no report)'

check "the unknown model is reported" wait_for 40 oc_letter o6 done 'opencode knows no model standin/nope'
check "and o6 ran on no other" test "$(briefs o6)" = 0
check "the letter says the way out" oc_letter o6 done 'hc kill o6, then hc-hive task o6'
sb hc-hive task o6 "$SB/work/o6.md" >"$SB/refusal.txt" 2>&1
check "so does a refused task" grep -q 'has not taken its brief yet.*hc kill o6' "$SB/refusal.txt"
o6_reports() { grep -ls 'opencode knows no model standin/nope' "$H/mail/coord/"*.json "$H/mail/.archive/"*.json 2>/dev/null | wc -l; }
o6_before=$(o6_reports)
check "a revive of o6" sb hc-hive revive o6
o6_again() { [ "$(o6_reports)" -gt "$o6_before" ]; }
check "tries its brief again" wait_for 60 o6_again

fi # part 6

if part 7; then
# oc_up: o1 and o2 as 16 and 16b leave them: briefed, their letters read, idle.
oc_up() {
  local n
  for n in o1 o2; do ocbrief "$n" "FAKE-RUN: printf 'STATUS: DONE\\n## Result\\n$n first\\n' > $H/drones/$n/report.md"; done
  sb env 'HIVE_OPENCODE_DENY=terraform apply*' hc-hive task o1 "$SB/work/o1.md" --engine opencode --cwd "$SB/work/oc" --model standin/fake-1 &&
    octask o2 --model standin/fake-1 || return 1
  for n in o1 o2; do
    wait_for 60 acked "$n" && wait_for 60 mailbox_empty "$n" && wait_for 30 idle "$n" || return 1
    SID[$n]=$(oc_sid "$n")
  done
}
check "o1 and o2 come up" oc_up
echo "--- 16d. restarts: back in the conversation, no brief twice"
oc_back() { [ -n "${SID[$1]}" ] && [ "$(oc_argv "$1")" = "opencode --standalone --auto --session ${SID[$1]}" ] && idle "$1"; }
# o7's record is out of reach from its start to the core's stop: all that opencode tells about its
# session is lost, as when the machine dies just then.
ocbrief o7 "FAKE-RUN: echo ran >>$SB/work/o7.ran"
check "task o7" octask o7 --model standin/fake-1
flock "$H/drones/o7/.meta-lock" sleep 300 &
o7_lock=$!
check "o7 runs its brief" wait_for 60 has_file "$SB/work/o7.ran"
check "a letter for o7" sb hc-hive send o7 'while its record is locked' --body x
check "o7 hears it, though its brief is not on record as taken" wait_for 20 mailbox_empty o7
wait_for 30 idle o7
check "  which it is not" test "$(json "$H/drones/o7/meta.json" 'd.get("briefed", False)')" = False
check "the core stops" sb hc server stop
pkill -P "$o7_lock"; kill "$o7_lock" 2>/dev/null
check "a letter for o1 while it is down" sb hc-hive send o1 'oc while down' --body x
check "the core starts" sb hc server start
check "o1 comes back with --session <id>" wait_for 60 oc_back o1
check "o2 too" wait_for 60 oc_back o2
check "o1 hears the letter sent while it was down" wait_for 60 mailbox_empty o1
wait_for 30 idle o1
check "in its conversation, with one brief" test "$(briefs o1)" = 1
o7_briefed() { [ "$(json "$H/drones/o7/meta.json" 'd.get("briefed")')" = True ] && idle o7; }
check "o7 is back, its brief on record as taken" wait_for 60 o7_briefed
check "it ran once, in one session" test "$(wc -l <"$SB/work/o7.ran") $(briefs o7)" = "1 1"
SID[o7]=$(oc_sid o7)
sleep 10 # the core's rapid-loss guard, as in section 6
check "kill -9 of the core, its holders and the agents" kill -9 $(sb hc server status | json - '" ".join(str(p) for p in [d["pid"]] + [h["pid"] for h in d["holders"]])') $(term o1 'd["pid"]') $(term o2 'd["pid"]')
sleep 1
check "the core starts, with a deny list in its environment" sb env 'HIVE_OPENCODE_DENY=core-env*' hc server start
check "o1 comes back again" wait_for 60 oc_back o1
check "o7 too" wait_for 60 oc_back o7
check "still one brief each" test "$(briefs o1) $(briefs o2) $(briefs o7)" = "1 1 1"

echo "--- 16e. deaths and revives"
o1_t=$(term o1 'd["address"]')
wait_for 60 idle hive-coord
sleep 10
check "a lone kill -9 of o1's opencode" kill -9 "$(term o1 '(d.get("foreground") or d)["pid"]')"
check "the coordinator is told it was revived" wait_for 60 oc_letter o1 died 'revived in'
check "o1 is back in its conversation, in a new terminal" wait_for 60 oc_back o1
check "  the old one is gone" test "$(term o1 'd["address"]')" != "$o1_t"
denies() { tr '\0' '\n' <"/proc/$(term "$1" '(d.get("foreground") or d)["pid"]')/environ" | grep '^OPENCODE_CONFIG_CONTENT' | grep -q -- "$2"; }
check "  with the denied commands its task was given" denies o1 'terraform apply'
o1_event() { sb env HC_HIVE_ROLE=drone HIVE_DRONE=o1 HC_TERMINAL_ID="$1" hc-hive hook drone-event failed <<<"{\"message\": \"LATE-NEWS\", \"session_id\": \"${SID[o1]}\"}" && grep -rl LATE-NEWS "$H/mail" | wc -l; }
check "a late event of the old terminal is no letter" test "$(o1_event "$o1_t")" = 0
check "the same event of the new one is" test "$(o1_event "$(term o1 'd["address"]')")" = 1
mkdir -p "$SB/oldbin" && printf '#!/bin/sh\necho 1.0.0\n' >"$SB/oldbin/opencode" && chmod +x "$SB/oldbin/opencode"
OLDPATH="PATH=$SB/oldbin:$SB/bin:/usr/local/bin:/usr/bin:/bin"
o1_t=$(term o1 'd["address"]')
sb env "$OLDPATH" hc-hive revive o1 >"$SB/refusal.txt" 2>&1
check "a revive that could not start opencode is refused" grep -q 'opencode 1.0.0 is too old' "$SB/refusal.txt"
check "  and o1 still runs where it was" test "$(oc_argv o1 | cut -d' ' -f1) $(term o1 'd["address"]')" = "opencode $o1_t"
ocbrief o5 'FAKE-RUN: sleep 60'
echo 'HIVE_OPENCODE_DENY=file-deny*' >"$H/hive.conf"
check "task o5" octask o5 --model standin/fake-1
: >"$H/hive.conf"
o5_works() { [ "$(term o5 '(d.get("status") or {}).get("state") or ""')" = working ]; }
check "o5 works" wait_for 30 o5_works
check "under the deny list its task found" denies o5 file-deny
check "  not the one in the core's environment" eval '! denies o5 core-env'
SID[o5]=$(oc_sid o5)
check "hc kill o5" sb hc kill o5
check "a died letter" wait_for 60 oc_letter o5 died 'died without a report: killed'
check "revive o5" sb hc-hive revive o5
check "o5 is back in its conversation" wait_for 60 oc_back o5
check "a letter for o5" sb hc-hive send o5 'oc after revive' --body x
check "o5 reads it" wait_for 60 mailbox_empty o5

echo "--- 16f. a task for a drone that ended"
# A brief gate that kills o2 while its task is being checked: the task finds it running, then not.
mkdir -p "$H/plugins/bin"
cat >"$H/plugins/bin/hive-latekill" <<'EOF'
#!/bin/sh
case "$2" in
manifest) echo '{"protocol":1,"name":"latekill","version":"1","capabilities":["gate"]}' ;;
brief-check) hc kill o2 >/dev/null; sleep 1; echo '{"verdict":"pass"}' ;;
esac
EOF
chmod +x "$H/plugins/bin/hive-latekill"
echo HIVE_PLUGINS=latekill >"$H/hive.conf"
ocbrief o2 "FAKE-RUN: echo again >>$SB/work/o2.ran"
wait_for 60 idle o2
sb env "$OLDPATH" hc-hive task o2 "$SB/work/o2.md" >"$SB/refusal.txt" 2>&1
check "a drone that ends under a task gets the checks of a start" grep -q 'opencode 1.0.0 is too old.*nothing started' "$SB/refusal.txt"
: >"$H/hive.conf"
# What a task left that o2 was killed over before it read the letter.
mkdir -p "$H/mail/o2"
printf '{"ts": "2026-01-01 00:00:00", "from": "coord", "to": "o2", "kind": "task", "subject": "new task", "body": "Read %s/drones/o2/brief.md and carry out the task it describes."}\n' "$H" >"$H/mail/o2/1-coord.json"
check "an ordinary letter for o2" sb hc-hive send o2 'stays' --body x
check "a task for the ended o2, without --engine" sb hc-hive task o2 "$SB/work/o2.md" --cwd "$SB/work/oc" >"$SB/o2.out"
check "says that it stays on opencode and its model" grep -q 'o2 stays on opencode, model standin/fake-1' "$SB/o2.out"
check "and runs there" wait_for 60 has_file "$SB/work/o2.ran"
check "o2 reads the ordinary letter" wait_for 60 mailbox_empty o2
wait_for 30 idle o2
check "its brief ran once, in spite of the unread task letter" test "$(wc -l <"$SB/work/o2.ran")" = 1

echo "--- 16g. a setting opencode refuses, in hive.conf over a core restart"
echo HIVE_DRONE_DISALLOWED_TOOLS=NoSuchTool >"$H/hive.conf"
check "the core stops" sb hc server stop
check "the core starts" sb hc server start
check "o5 does not come back" wait_for 60 oc_letter o5 died 'its opencode exited, exit 1'
: >"$H/hive.conf"
check "with hive.conf corrected, a revive of o5" sb hc-hive revive o5
check "brings it back in its conversation" wait_for 60 oc_back o5
fi # part 7
