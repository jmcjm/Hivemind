# tests/hc-hive/coord-opencode.sh — section 21 of test-hc-hive.sh (sourced): a coordinator on opencode.
# It is parts 14 and 15 of the suite. The opencode is that of section 16.
echo "=== 21. a coordinator on opencode"
source "$HERE/coord-lib.sh"
mkdir -p "$SB/home/.config/opencode"
cat >"$SB/home/.config/opencode/opencode.json" <<EOF
{"providers": {"standin": {"name": "standin", "package": "@ai-sdk/anthropic",
  "settings": {"baseURL": "http://127.0.0.1:$SB_PORT/v1", "apiKey": "$SB_KEY"},
  "models": {"fake-1": {"name": "fake", "limit": {"context": 200000, "output": 8000}}}}}}
EOF
co_start() { sb hc-hive coord-start --engine opencode --model standin/fake-1; }
co_up() { grep -q '╹▀' <<<"$(cc_screen)"; } # its prompt; the model's name under it may come later
co_runs() { [ "$(fg_argv "$(cc_terminal)")" = "opencode --standalone --auto --session $(cc_sid)" ] && idle "$(cc_terminal)"; }
co_pid() { term "$(cc_terminal)" '(d.get("foreground") or d)["pid"]'; }
co_esc() { sb hc keys "$(cc_terminal)" esc >/dev/null; sleep 0.3; sb hc keys "$(cc_terminal)" esc >/dev/null; } # opencode asks for the second
co_command() { cc_type "$1"; sleep 0.5; cc_enter; } # its menu must have found the command
co_home() { grep -q 'Ask anything' <<<"$(cc_screen)"; }
unread() { ! mailbox_empty coord; }
long="Read $SB/work/long/brief.md and carry out the task it describes"
printf 'FAKE-RUN: sleep 7\n' >"$SB/work/long/brief.md"

if part 14; then
check "no model: refused" refused 'needs a model' --engine opencode
check "a model without a provider is refused" refused 'takes <provider>/<model>' --engine opencode --model fake-1
check "one opencode does not know too" refused 'knows no model standin/nope' --engine opencode --model standin/nope
check "arguments after -- are refused" refused "are Claude Code's" --engine opencode --model standin/fake-1 -- --verbose
check "coord-start --engine opencode" co_start

echo "--- 21a. a draft from the first moment, a letter before the first prompt; one in a running turn"
check "its opencode is up" wait_for 60 co_up
cc_type 'DRAFT-ONE half typed'
check "what a person types at once is all there" grep -q 'DRAFT-ONE half typed' <<<"$(cc_screen)"
cc_letter 'cc first' >/dev/null
check "it reads a letter" cc_read
check "the draft is still in its prompt" grep -q 'DRAFT-ONE half typed' <<<"$(cc_screen)"
check "and never reached the API" test "$(grep -c DRAFT-ONE "$SB_API_LOG")" = 0
check "it has the rules, the owner's and the style card" test "$(cc_api 'r[0]["marks"], r[0]["model"]')" = "(['MARK-OWNER', 'MARK-STYLE'], 'fake-1')"
check "the letter carries its reminder, not the one for prompts" test "$(cc_api '["MAIL-REMINDER" in str(r[-1]["user_texts"]), "PROMPT-REMINDER" in str(r[-1])]')" = "[True, False]"
co_env() { tr '\0' '\n' <"/proc/$(co_pid)/environ"; }
check "it is no drone by its environment" test "$(co_env | grep -c '^HC_HIVE_ROLE=coordinator$') $(co_env | grep -c '^HIVE_DRONE=')" = "1 0"
cc_clear 24
cc_say "$long"
check "a person's prompt runs" wait_for 30 working "$(cc_terminal)"
cc_type 'DRAFT-TWO'
cc_letter 'cc mid-turn' >/dev/null
check "it reads a letter in the middle of it" cc_read
check "in the turn that was running" test "$(cc_api 'any("cc mid-turn" in t for t in next(e for i, e in enumerate(r) if r[i-1]["arg"] == "sleep 7")["user_texts"])')" = True
check "beside the draft" grep -q 'DRAFT-TWO' <<<"$(cc_screen)"
check "the prompt carries the owner's reminder" test "$(cc_api '"PROMPT-REMINDER" in str(r[-1]["user_texts"])')" = True
cc_clear 12

echo "--- 21b. letters whose turn a person stops"
mkdir -p "$SB/work/stopped"
printf 'FAKE-RUN: sleep 60\n' >"$SB/work/stopped/brief.md"
stopped="Read $SB/work/stopped/brief.md and carry out the task it describes"
for n in first second; do
  cc_say "$stopped"
  check "a person's prompt runs" wait_for 30 working "$(cc_terminal)"
  cc_letter "cc before the $n esc" >/dev/null
  sleep 3 # told, and waiting for the command to end
  check "a letter waits for it" unread
  co_esc
  check "the person stops it: the letter is read" cc_read
done
printf 'FAKE-ASK: shall we go on?\n' >"$SB/work/stopped/brief.md"
co_asks() { grep -q 'shall we go on?' <<<"$(cc_screen)" && grep -q 'esc dismiss' <<<"$(cc_screen)"; }
cc_say "$stopped"
check "it asks the person a question" wait_for 30 co_asks
cc_letter 'cc beside a question' >/dev/null
sleep 3
check "a letter waits for the answer" unread
sb hc keys "$(cc_terminal)" esc >/dev/null
check "the person dismisses the question: the letter is read" cc_read
sleep 3
requests=$(cc_api 'len(r)')
sleep 4
check "and starts no turn after that" test "$(cc_api 'len(r)')" = "$requests"

echo "--- 21c. drones under it; pushes"
git init -q --bare "$SB/work/cc-remote.git"
git -C "$SB/work/push" init -q -b main && git -C "$SB/work/push" remote add origin "$SB/work/cc-remote.git"
git -C "$SB/work/push" -c user.name=t -c user.email=t@localhost commit -q --allow-empty -m one
pushed() { git -C "$SB/work/cc-remote.git" show-ref -q "refs/heads/$1"; }
printf '# Brief p1\nRules: sandbox\nFAKE-RUN: git -C %s push origin main:drone\n' "$SB/work/push" >"$SB/work/p1.md"
check "task p1, on opencode, which pushes" sb hc-hive task p1 "$SB/work/p1.md" --engine opencode --model standin/fake-1
p1_ended() { [ "$(letter_in p1 done 'turn ended')" -ge 1 ]; }
check "its turn ends" wait_for 60 p1_ended
check "its push was denied" eval '! pushed drone'
printf 'FAKE-RUN: git -C %s push origin main:coord\n' "$SB/work/push" >"$SB/work/push/brief.md"
wait_for 30 idle "$(cc_terminal)"
cc_say "Read $SB/work/push/brief.md and carry out the task it describes"
check "the coordinator's own push goes through" wait_for 30 pushed coord
wait_for 30 idle "$(cc_terminal)"
brief d1 'd1 first' "$SB/work/d1.md"
check "task d1, on Claude Code" sb hc-hive task d1 "$SB/work/d1.md"
check "the coordinator reads its report and answers" wait_for 90 acked d1
check "d1 reads the answer" wait_for 60 mailbox_empty d1
check "d1 is nested under it" test "$(term d1 'd["parent"]')" = "$(cc_terminal)"
wait_for 60 idle "$(cc_terminal)"

echo "--- 21d. compactions, and the guard before them"
check "a person's /compact" co_command /compact
check "asks for a summary" wait_for 30 summary 1
check "that keeps the state of the swarm" test "$(cc_api '"keep" in c[-1]["parts"]')" = True
wait_for 30 idle "$(cc_terminal)"
sleep 1
cc_letter 'cc after compaction' >/dev/null
check "a letter after it" cc_read
check "is answered with the rules, the creed and the board" test "$(cc_api '[k in r[-1]["parts"] for k in ("rules", "creed", "board")]')" = "[True, True, True]"
printf 'FAKE-TOKENS: 165000\nFAKE-RUN: true\n' >"$SB/work/warn/brief.md"
printf 'FAKE-TOKENS: 181000\nFAKE-RUN: true\n' >"$SB/work/full/brief.md"
guarded() { cc_api 'sum("auto-compaction is close" in t for t in r[-1]["user_texts"])'; }
check "it was not asked to save its state so far" test "$(guarded)" = 0
cc_say "Read $SB/work/warn/brief.md and carry out the task it describes"
asked() { [ "$(guarded)" -ge 1 ] && idle "$(cc_terminal)"; }
check "past 80% of the window it is, in a turn of its own" wait_for 30 asked
cc_letter 'cc past the limit' >/dev/null
check "a letter past it" cc_read
check "asked once" test "$(guarded)" = 1
check "with no compaction yet" test "$(cc_api 'len(c)')" = 1
cc_say "Read $SB/work/full/brief.md and carry out the task it describes"
check "past 90% opencode compacts" wait_for 30 summary 2
check "with the same instructions" test "$(cc_api '"keep" in c[-1]["parts"]')" = True
wait_for 30 idle "$(cc_terminal)"

echo "--- 21e. it watches over its drones, on another machine too"
check "a lone kill -9 of d1's Claude Code" kill -9 "$(term d1 '(d.get("foreground") or d)["pid"]')"
check "d1 is revived" wait_for 60 read_letter d1 died 'revived in'
check "hc kill p1, which never reported" sb hc kill p1
check "it reads of that too" wait_for 60 read_letter p1 died 'died without a report: killed'
check "a second machine connects" sb_machine box
far=$SB/box/home/.hc-hive/from/$(sb hc server status --json | json - 'd["core"]["id"]')
printf "# Brief far1\nRules: sandbox\nFAKE-RUN: printf 'STATUS: DONE\\\\n' > %s/drones/far1/report.md\n" "$far" >"$SB/work/far1.md"
check "task far1 --on box" sb hc-hive task far1 "$SB/work/far1.md" --on box --cwd "$SB/box/work"
check "it reads that drone's report and answers" wait_for 90 acked far1
check "which far1 reads" wait_for 60 mailbox_empty_in "$far" far1
fi # part 14

if part 15; then
echo "--- 21f. /new and /undo"
check "coord-start --engine opencode" co_start
check "its opencode is up" wait_for 60 co_up
cc_letter 'cc first' >/dev/null
check "it reads a letter" cc_read
co_api_does() { kill "-$1" "$(pgrep -f -- "^python3 -I .*fake-anthropic.py $SB_PORT $SB_API_LOG")"; }
co_lines() { grep -c 'swarm mail' <<<"$(cc_screen)"; }
co_told() { [ "$(co_lines)" -gt "$1" ]; } # another line than the $1 before it
old=$(cc_sid)
check "the API stops answering" co_api_does STOP
lines=$(co_lines)
cc_letter 'cc seen' >/dev/null
check "a letter's line gets into the conversation" wait_for 30 co_told "$lines"
sleep 1
co_esc
wait_for 15 idle "$(cc_terminal)"
check "the API answers again" co_api_does CONT
sleep 3
check "a person stopped the turn: the letter is unread" unread
co_command /new
check "after /new it reads it" cc_read
check "in the new conversation, which has the rules and the board" test "$(cc_sid)" != "$old" -a "$(cc_api 'r[-1]["session"], sum("HIVE-MAIL" in t for t in r[-1]["user_texts"]), [k in r[-1]["parts"] for k in ("rules", "creed", "board")]')" = "('$(cc_sid)', 1, [True, True, True])"
old=$(cc_sid)
co_command /new
check "/new shows the home screen" wait_for 15 co_home
cc_type 'DRAFT-NEW'
cc_letter 'cc after new' >/dev/null
sleep 6
check "a letter waits while a draft is on it" unread
check "which stays" grep -q 'DRAFT-NEW' <<<"$(cc_screen)"
cc_clear 9
check "once it is gone the letter is read" cc_read
new=$(cc_sid)
check "in a new conversation" test "$new" != "$old" -a "$(cc_api 'r[-1]["session"]')" = "$new"
cc_say 'to be taken back'
sleep 2
wait_for 15 idle "$(cc_terminal)"
co_command /undo
sleep 2
cc_letter 'cc while undoing' >/dev/null
sleep 4
check "a letter waits while a person takes messages back" unread
cc_clear 20
cc_say 'said instead'
check "and is read with the next one" cc_read
check "in that conversation" test "$(cc_api 'r[-1]["session"], any("cc while undoing" in t for t in r[-1]["user_texts"]), any("taken back" in t for t in r[-1]["user_texts"])')" = "('$new', True, False)"
check "the API stops answering" co_api_does STOP
lines=$(co_lines)
cc_letter 'cc undone' >/dev/null
check "a letter's line gets into the conversation" wait_for 30 co_told "$lines"
sleep 1
co_esc
wait_for 15 idle "$(cc_terminal)"
check "the API answers again" co_api_does CONT
co_command /undo
sleep 3
check "the person stopped its turn and takes the line back: the letter is unread" unread
cc_clear 20
cc_say 'said instead, again'
check "with the next message it is told again and read" cc_read
check "in that conversation, without the line taken back" test "$(cc_api 'r[-1]["session"], sum("HIVE-MAIL" in t and "cc undone" in t for t in r[-1]["user_texts"])')" = "('$new', 1)"

echo "--- 21g. an opencode it runs itself is no coordinator"
mkdir -p "$SB/work/nested"
printf 'FAKE-RUN: opencode run --standalone nested-hello >%s/nested/out 2>&1\n' "$SB/work" >"$SB/work/nested/brief.md"
cc_say "Read $SB/work/nested/brief.md and carry out the task it describes"
check "it runs one" wait_for 30 grep -q FAKE-REPLY "$SB/work/nested/out"
wait_for 30 idle "$(cc_terminal)"
check "whose session is not taken for its own" test "$(cc_sid)" = "$new"

echo "--- 21h. restarts and deaths"
t=$(cc_terminal)
sleep 8 # the core's rapid-loss guard, as in section 6
check "the core stops" sb hc server stop
cc_letter 'cc while stopped' >/dev/null
check "the core starts" sb hc server start
check "the coordinator is back, in the conversation of the last /new" wait_for 60 co_runs
check "  in its terminal" test "$(cc_terminal) $(cc_sid)" = "$t $new"
check "it reads the letter sent while it was down" cc_read
in_new() { test "$(cc_sid) $(cc_api 'r[-1]["session"], any("said instead" in t for t in r[-1]["user_texts"])')" = "$new ('$new', True)"; }
check "with all that was said before" in_new
sleep 10
check "kill -9 of the core, its holders and the coordinator" kill -9 $(sb hc server status | json - '" ".join(str(p) for p in [d["pid"]] + [h["pid"] for h in d["holders"]])') "$(co_pid)"
sleep 1
cc_letter 'cc while down' >/dev/null
check "the core starts" sb hc server start
check "the coordinator is back" wait_for 60 co_runs
check "it reads the letter sent while it was down" cc_read
check "in that conversation" in_new
check "coord-start leaves it alone" grep -q "runs already in $t" <<<"$(sb hc-hive coord-start)"
sb hc-hive coord-start --engine claude >"$SB/refusal.txt" 2>&1
check "coord-start --engine claude beside it is refused" grep -q "runs already in $t, on opencode" "$SB/refusal.txt"
sleep 10
check "a lone kill -9 of its opencode" kill -9 "$(co_pid)"
check "leaves a bare shell" wait_for 30 cc_bare
sb hc send "$(cc_terminal)" opencode >/dev/null
co_own() { [ "$(fg_argv "$(cc_terminal)")" = opencode ]; }
check "a person's own opencode in that shell" wait_for 15 co_own
sb hc-hive coord-start >"$SB/refusal.txt" 2>&1
check "is not taken for the coordinator" grep -q "no coordinator runs: .*'opencode', not opencode" "$SB/refusal.txt"
kill -9 "$(co_pid)"
check "a bare shell again" wait_for 15 cc_bare
check "coord-start without --engine and --model" sb hc-hive coord-start >"$SB/back.txt"
check "resumes it" grep -q "RESUMED its previous conversation, session $new" "$SB/back.txt"
check "on opencode" wait_for 60 co_runs
cc_letter 'cc back' >/dev/null
check "it reads a letter" cc_read
check "in that conversation, on its model" test "$(in_new && cc_api 'r[-1]["model"]')" = fake-1
brief d1 'd1 first' "$SB/work/d1.md"
sed -i 's/^FAKE-RUN:.*/FAKE-RUN: true/' "$SB/work/d1.md"
check "task d1, which leaves no report" sb hc-hive task d1 "$SB/work/d1.md"
sb hc kill "$(cc_terminal)" >/dev/null
sb hc-hive coord-start --engine opencode >"$SB/refusal.txt" 2>&1
check "after hc kill, --engine opencode needs its --model again" grep -q 'needs a model' "$SB/refusal.txt"
check "with it" co_start >"$SB/back.txt"
check "a fresh one starts" grep -q 'started a FRESH coordinator$' "$SB/back.txt"
cc_letter 'cc board' >/dev/null
check "it reads a letter" cc_read
check "beside the board, with the drone it knows nothing of" test "$(cc_api '[e["parts"] for e in r if e["session"] == "'"$(cc_sid)"'"][0]')" = "['rules', 'creed', 'board']"
sb hc kill "$(cc_terminal)" >/dev/null
check "after hc kill, a coord-start without --engine" sb hc-hive coord-start
check "is on Claude Code" test "$(json "$H/coord.json" 'd.get("engine", "none"), d["argv"][3]')" = "('none', 'claude')"
fi # part 15
