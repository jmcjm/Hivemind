# tests/hc-hive/coord-codex.sh — section 20 of test-hc-hive.sh (sourced): a coordinator on codex.
# It is parts 12 and 13 of the suite. The codex and its stand-in API are those of section 17.
echo "=== 20. a coordinator on codex"
cx_home "$SB/home/.codex"
echo 'MARK-OWNER: the global rules' >"$SB/claude/CLAUDE.md"
mkdir -p "$H/coord" "$SB/work/long" "$SB/work/push" "$SB/work/warn" "$SB/work/full"
echo 'STYLE: MARK-STYLE' >"$H/coord/style.md"
echo 'PROMPT-REMINDER speak plainly' >"$H/coord/prompt-reminder.txt"
echo 'MAIL-REMINDER be short' >"$H/coord/mail-reminder.txt"
cc_sid() { json "$H/coord.json" 'd["session_id"]'; }
# By its address: one started from inside the old one's shell has no name while that shell lives.
cc_terminal() { json "$H/coord.json" 'd["terminal"]'; }
cc_type() { sb python3 -I "$HERE/person-types.py" "$(cc_terminal)" "$1"; }
cc_enter() { sleep 0.5; sb hc keys "$(cc_terminal)" enter >/dev/null; }
cc_say() { cc_type "$1"; cc_enter; }
cc_clear() { sb hc keys "$(cc_terminal)" $(yes backspace | head -"$1") >/dev/null; }
cc_screen() { sb hc read "$(cc_terminal)" --lines 200; }
cc_letter() { sb env HIVE_DRONE=x1 hc-hive send coord "$1" --body x; }
cc_read() { wait_for 60 mailbox_empty coord && wait_for 30 idle "$(cc_terminal)"; }
# cc_api <expression over r, the coordinator's logged requests, and c, those for a summary>
cc_api() { python3 -I -c 'import json,sys
a=[e for e in map(json.loads,open(sys.argv[1])) if "rules" in e.get("parts",[]) and e["path"]=="/v1/responses"]
c=[e for e in a if {"compact", "trigger"} & set(e["parts"])]; r=[e for e in a if e["tools"] and e not in c]
print(eval(sys.argv[2]))' "$SB_API_LOG" "$1"; }
cc_bare() { [ "$(term "$(cc_terminal)" 'd["foreground"]["argv"][0]')" = /bin/bash ]; }
cc_codex() { [[ $(fg_argv "$(cc_terminal)") == *" drone-run coord" ]] && idle "$(cc_terminal)"; }
cc_pid() { pgrep -f -- "--remote unix://$H/tui.sock" | head -1; }
cc_up() { grep -q 'Ask Codex to do anything' <<<"$(cc_screen)"; }
summary() { [ "$(cc_api 'len(c)')" -ge "$1" ]; }

if part 12; then
refused() { ! sb hc-hive coord-start "${@:2}" >"$SB/refusal.txt" 2>&1 && grep -q -- "$1" "$SB/refusal.txt" && [ ! -e "$H/coord.json" ]; }

check "a coordinator on opencode is refused" refused 'cannot run on opencode yet' --engine opencode
check "one on an unknown engine too" refused 'unknown engine "vim"' --engine vim
check "arguments after -- are refused" refused "are Claude Code's" --engine codex -- --verbose
check "a Claude model is refused" refused 'a Claude model' --engine codex --model opus
mv "$SB/home/.codex/auth.json" "$SB/auth.json"
check "codex logged out is refused" refused 'is logged out' --engine codex
mv "$SB/auth.json" "$SB/home/.codex/auth.json"
check "coord-start --engine codex" sb hc-hive coord-start --engine codex --model fake-1

echo "--- 20b. a letter before the first prompt, beside a draft; one in a running turn"
check "its codex is up" wait_for 60 cc_up
check "its socket is the owner's alone" test "$(stat -c %a "$H/tui.sock")" = 600
check "it has no thread on record yet" test -z "$(cc_sid)"
cc_type 'DRAFT-ONE half typed'
cc_letter 'cc first' >/dev/null
check "it reads a letter" cc_read
check "the draft is still in its prompt" grep -q 'DRAFT-ONE half typed' <<<"$(cc_screen)"
check "and never reached the API" test "$(grep -c DRAFT-ONE "$SB_API_LOG")" = 0
check "it has the rules, the owner's and the style card" test "$(cc_api 'r[0]["marks"], r[0]["model"]')" = "(['MARK-OWNER', 'MARK-STYLE'], 'fake-1')"
check "the letter carries its reminder, not the one for prompts" test "$(cc_api '["MAIL-REMINDER" in str(r[-1]["user_texts"]), "PROMPT-REMINDER" in str(r[-1])]')" = "[True, False]"
cc_argv() { tr '\0' ' ' <"/proc/$(cc_pid)/cmdline"; tr '\0' ' ' <"/proc/$(pgrep -f -- "app-server --listen unix://$H/codex.sock" | head -1)/cmdline"; }
no_rules() { local a; a=$(cc_argv) && [[ $a == *coord-guard* && $a != *MARK-* && $a != *"hc-hive coordinator"* && $a != *"Every drone started"* ]]; }
check "no command line shows any of them" no_rules
cc_clear 24
printf 'FAKE-RUN: sleep 7\n' >"$SB/work/long/brief.md"
cc_say "Read $SB/work/long/brief.md and carry out the task it describes"
check "a person's prompt runs" wait_for 30 working "$(cc_terminal)"
cc_type 'DRAFT-TWO'
cc_letter 'cc mid-turn' >/dev/null
check "it reads a letter in the middle of it" cc_read
check "in the turn that was running" test "$(cc_api 'any("cc mid-turn" in t for t in next(e for e in r if any("Wall time: 7" in t or "Wall time: 6" in t for t in e["user_texts"]))["user_texts"])')" = True
check "beside the draft" grep -q 'DRAFT-TWO' <<<"$(cc_screen)"
check "the prompt carries the owner's reminder" test "$(cc_api '"PROMPT-REMINDER" in str(r[-1]["system_texts"])')" = True
cc_clear 12
cc_say "Read $SB/work/long/brief.md and carry out the task it describes"
check "a person's prompt runs" wait_for 30 working "$(cc_terminal)"
cc_letter 'cc before esc' >/dev/null
sleep 3 # told, and waiting for the command to end
sb hc keys "$(cc_terminal)" esc >/dev/null
# At once, in one paste: the letter told again joins this turn as well.
sb hc send "$(cc_terminal)" "Read $SB/work/long/brief.md and carry out the task it describes" >/dev/null
sleep 4
check "a second turn runs" working "$(cc_terminal)"
check "the letter waits again" eval '! mailbox_empty coord'
sb hc keys "$(cc_terminal)" esc >/dev/null
check "a letter that waited for two turns a person stopped is read" cc_read
check "told once" test "$(cc_api 'sum("HIVE-MAIL" in t and "cc before esc" in t for t in r[-1]["user_texts"])')" = 1

echo "--- 20c. a drone on Claude Code under it; pushes"
git init -q --bare "$SB/work/cc-remote.git"
git -C "$SB/work/push" init -q -b main && git -C "$SB/work/push" remote add origin "$SB/work/cc-remote.git"
git -C "$SB/work/push" -c user.name=t -c user.email=t@localhost commit -q --allow-empty -m one
pushed() { git -C "$SB/work/cc-remote.git" show-ref -q "refs/heads/$1"; }
printf '# Brief p1\nRules: sandbox\nFAKE-RUN: git -C %s push origin main:drone\n' "$SB/work/push" >"$SB/work/p1.md"
check "task p1, on codex, which pushes" sb hc-hive task p1 "$SB/work/p1.md" --engine codex --model fake-1
p1_ended() { [ "$(letter_in p1 done 'turn ended')" -ge 1 ]; }
check "its turn ends" wait_for 60 p1_ended
check "its push was denied" eval '! pushed drone'
printf 'FAKE-RUN: git -C %s push origin main:coord\n' "$SB/work/push" >"$SB/work/push/brief.md"
cc_say "Read $SB/work/push/brief.md and carry out the task it describes"
check "the coordinator's own push goes through" wait_for 30 pushed coord
wait_for 30 idle "$(cc_terminal)"
brief d1 'd1 first' "$SB/work/d1.md"
check "task d1" sb hc-hive task d1 "$SB/work/d1.md"
check "the coordinator reads its report and answers" wait_for 90 acked d1
check "d1 reads the answer" wait_for 60 mailbox_empty d1
check "d1 is nested under it" test "$(term d1 'd["parent"]')" = "$(cc_terminal)"
wait_for 60 idle "$(cc_terminal)"

echo "--- 20d. compactions, and the guard before them"
check "a person's /compact" cc_say /compact
check "asks for a summary" wait_for 30 summary 1
check "that keeps the state of the swarm" test "$(cc_api '"keep" in c[-1]["parts"]')" = True
wait_for 30 idle "$(cc_terminal)"
cc_letter 'cc after compaction' >/dev/null
check "a letter after it" cc_read
check "is answered with the rules, the creed and the board" test "$(cc_api '[k in r[-1]["parts"] for k in ("rules", "creed", "board")]')" = "[True, True, True]"
# 272000 tokens is the window codex takes for a model it does not know; it counts 95% of it as usable.
printf 'FAKE-TOKENS: 210000\nFAKE-RUN: true\n' >"$SB/work/warn/brief.md"
printf 'FAKE-TOKENS: 246000\nFAKE-RUN: true\n' >"$SB/work/full/brief.md"
guarded() { cc_api 'sum("auto-compaction is close" in t for t in r[-1]["user_texts"])'; }
check "no turn end was held so far" test "$(guarded)" = 0
cc_say "Read $SB/work/warn/brief.md and carry out the task it describes"
held() { [ "$(guarded)" -ge 1 ] && idle "$(cc_terminal)"; }
check "past 80% of the window the turn's end is held to save the state" wait_for 30 held
cc_letter 'cc past the limit' >/dev/null
check "a letter past it" cc_read
check "held once" test "$(guarded)" = 1
check "with no compaction yet" test "$(cc_api 'len(c)')" = 1
cc_say "Read $SB/work/full/brief.md and carry out the task it describes"
check "past 90% codex compacts" wait_for 30 summary 2
check "with the same instructions" test "$(cc_api '"keep" in c[-1]["parts"]')" = True
wait_for 30 idle "$(cc_terminal)"


echo "--- 20e. it watches over its drones"
check "a lone kill -9 of d1's Claude Code" kill -9 "$(term d1 '(d.get("foreground") or d)["pid"]')"
check "d1 is revived" wait_for 60 read_letter d1 died 'revived in'
check "hc kill p1, which never reported" sb hc kill p1
check "it reads of that too" wait_for 60 read_letter p1 died 'died without a report: killed'
fi # part 12

if part 13; then
echo "--- 20f. /new, restarts, deaths; a provider that compacts by itself, as OpenAI does"
sed -i 's/^name = "standin"/name = "OpenAI"/' "$SB/home/.codex/config.toml"
check "coord-start --engine codex" sb hc-hive coord-start --engine codex --model fake-1
check "its codex is up" wait_for 60 cc_up
cc_letter 'cc first' >/dev/null
check "it reads a letter" cc_read
cc_api_does() { kill "-$1" "$(pgrep -f -- "^python3 -I .*fake-anthropic.py $SB_PORT $SB_API_LOG")"; }
cc_in_thread() { grep -q 'HIVE-MAIL x1 \[message\] cc seen' <<<"$(cc_screen)"; }
old=$(cc_sid)
check "the API stops answering" cc_api_does STOP
cc_letter 'cc seen' >/dev/null
check "a letter's line gets into the thread" wait_for 30 cc_in_thread
sleep 1
sb hc keys "$(cc_terminal)" esc >/dev/null
wait_for 15 idle "$(cc_terminal)"
check "the API answers again" cc_api_does CONT
sleep 3
check "a person stopped the turn: the letter is unread" eval '! mailbox_empty coord'
cc_say /new
check "after /new it reads it" cc_read
check "in the new thread" test "$(cc_sid)" != "$old" -a "$(cc_api 'r[-1]["session"], sum("HIVE-MAIL" in t for t in r[-1]["user_texts"])')" = "('$(cc_sid)', 1)"
old=$(cc_sid)
cc_say /new
sleep 2
cc_letter 'cc after new' >/dev/null
check "after /new it reads a letter" cc_read
check "in the new thread" test -n "$old" -a "$(cc_sid)" != "$old" -a "$(cc_api 'r[-1]["session"]')" = "$(cc_sid)"
new=$(cc_sid) t=$(cc_terminal)
sleep 10 # the core's rapid-loss guard, as in section 6
check "kill -9 of the core, its holders and the coordinator" kill -9 $(sb hc server status | json - '" ".join(str(p) for p in [d["pid"]] + [h["pid"] for h in d["holders"]])') "$(term "$(cc_terminal)" '(d.get("foreground") or d)["pid"]')"
sleep 1
check "no codex of it is left" test -z "$(cc_pid)"
cc_letter 'cc while down' >/dev/null
check "the core starts" sb hc server start
check "the coordinator is back" wait_for 60 cc_codex
check "in its terminal and conversation" test "$(cc_terminal) $(cc_sid)" = "$t $new"
check "it reads the letter sent while it was down" cc_read
in_new() { test "$(cc_sid) $(cc_api 'r[-1]["session"], any("cc after new" in t for t in r[-1]["user_texts"])')" = "$new ('$new', True)"; }
check "in that conversation" in_new
check "coord-start leaves it alone" grep -q "runs already in $t" <<<"$(sb hc-hive coord-start)"
sb hc-hive coord-start --engine claude >"$SB/refusal.txt" 2>&1
check "coord-start --engine claude beside it is refused" grep -q "runs already in $t, on codex" "$SB/refusal.txt"
sleep 10
check "a lone kill -9 of its codex" kill -9 "$(cc_pid)"
check "leaves a bare shell" wait_for 30 cc_bare
check "coord-start without --engine" sb hc-hive coord-start >"$SB/back.txt"
check "resumes it" grep -q "RESUMED its previous conversation, session $new" "$SB/back.txt"
check "on codex" wait_for 60 cc_codex
cc_letter 'cc back' >/dev/null
check "it reads a letter" cc_read
check "in that conversation, on its model" test "$(in_new && cc_api 'r[-1]["model"]')" = fake-1
check "a person's /compact in the resumed thread" cc_say /compact
check "is the provider's to do" wait_for 30 summary 1
check "without a prompt of ours" test "$(cc_api '[k in c[-1]["parts"] for k in ("trigger", "compact", "keep")]')" = "[True, False, False]"
wait_for 30 idle "$(cc_terminal)"
cc_letter 'cc after compaction' >/dev/null
check "a letter after it" cc_read
check "is answered with the rules, the creed and the board" test "$(cc_api '[k in r[-1]["parts"] for k in ("rules", "creed", "board")]')" = "[True, True, True]"
sleep 10
check "its codex dies again" kill -9 "$(cc_pid)"
check "a bare shell again" wait_for 30 cc_bare
sb hc send "$(cc_terminal)" '(exec -a opencode sleep 300)' >/dev/null
cc_opencode() { [ "$(term "$(cc_terminal)" 'd["foreground"]["argv"][0]')" = opencode ]; }
check "a person's opencode in that shell" wait_for 15 cc_opencode
sb hc-hive coord-start >"$SB/refusal.txt" 2>&1
check "is not taken for the coordinator" grep -q "no coordinator runs: .*'opencode 300', not codex" "$SB/refusal.txt"
kill "$(term "$(cc_terminal)" 'd["foreground"]["pid"]')"
check "a bare shell once more" wait_for 15 cc_bare
check "coord-start --engine claude, typed into it" sb hc send "$(cc_terminal)" "hc-hive coord-start --engine claude >$SB/back.txt" >/dev/null
cc_started() { grep -q '^coord-start: coordinator of front' "$SB/back.txt"; }
check "starts one" wait_for 30 cc_started
check "says that the conversation does not go on" grep -q 'ran on codex, .*FRESH coordinator on Claude Code' "$SB/back.txt"
check "Claude Code runs" wait_for 60 idle "$(cc_terminal)"
check "  with Remote Control" grep -q -- '--remote-control hive-coord' <<<"$(fg_argv "$(cc_terminal)") $(term "$(cc_terminal)" '" ".join(d["argv"])')"
brief d1 'd1 first' "$SB/work/d1.md"
sed -i 's/^FAKE-RUN:.*/FAKE-RUN: true/' "$SB/work/d1.md"
check "task d1, which leaves no report" sb hc-hive task d1 "$SB/work/d1.md"
sb hc kill "$(cc_terminal)" >/dev/null
check "after hc kill, coord-start --engine codex" sb hc-hive coord-start --engine codex --model fake-1 >"$SB/back.txt"
check "starts a fresh one" grep -q 'started a FRESH coordinator$' "$SB/back.txt"
cc_letter 'cc board' >/dev/null
check "it reads a letter" cc_read
check "beside the board, with the drone it knows nothing of" test "$(cc_api '[e["parts"] for e in r if e["session"] == "'"$(cc_sid)"'"][0]')" = "['rules', 'board']"
sb hc kill "$(cc_terminal)" >/dev/null
check "after hc kill, a coord-start without --engine" sb hc-hive coord-start
check "is on Claude Code" test "$(json "$H/coord.json" 'd.get("engine", "none"), d["argv"][3]')" = "('none', 'claude')"
fi # part 13
