# tests/hc-hive/codex.sh — section 17 of test-hc-hive.sh (sourced): drones on codex. It is
# part 8 of the suite.
#
# A real codex against the stand-in API (its Responses side), as a provider of the sandbox's own
# codex config, signed in with a dummy key. The config's own model runs only in c9: every other drone
# names one, or takes it from hive.conf.
echo "=== 17. codex drones"
check "a coordinator comes up" coord_up
mkdir -p "$SB/work/cx"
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
cx_home "$SB/home/.codex"
cx_home "$SB/home/.codex-second"
cx_home "$SB/home/.codex-gone" out
cp "$SB/home/.codex/config.toml" "$SB/cx-config.toml"
echo 'MARK-OWNER: the global rules' >"$SB/claude/CLAUDE.md"
echo 'MARK-PROJECT: the rules of the project' >"$SB/work/cx/CLAUDE.md"
git init -q --bare "$SB/work/cx-remote.git"
git -C "$SB/work/cx" init -q -b main && git -C "$SB/work/cx" remote add origin "$SB/work/cx-remote.git"
git -C "$SB/work/cx" -c user.name=t -c user.email=t@localhost commit -q --allow-empty -m one

cxtask() { local n=$1; shift; sb hc-hive task "$n" "$SB/work/$n.md" --engine codex --cwd "$SB/work/cx" "$@"; }
cxbrief() { printf '# Brief %s\nRules: sandbox\n## Task\n%s\n' "$1" "$2" >"$SB/work/$1.md"; }
cx_sid() { json "$H/drones/$1/meta.json" 'd["session_id"]'; }
cx_state() { term "$1" '(d.get("status") or {}).get("state") or ""'; }
cx_works() { [ "$(cx_state "$1")" = working ]; }
# cx_pid <drone> <server|tui>: the drone's codex processes, found by its socket.
cx_pid() { case $2 in server) pgrep -f -- "app-server --listen unix://$H/drones/$1/codex.sock" ;; tui) pgrep -f -- "--remote unix://$H/drones/$1/tui.sock" ;; esac | head -1; }
cx_refused() { ! cxtask "${@:2}" >"$SB/refusal.txt" 2>&1 && grep -q -- "$1" "$SB/refusal.txt" && [ ! -e "$H/drones/$2" ]; }
# cx_letters <drone> <kind> <text>: how many letters of the drone to the coordinator, read or not.
cx_letters() { { grep -ls "\"from\": \"$1\"" "$H/mail/coord/"*.json "$H/mail/.archive/"*.json 2>/dev/null || true; } | xargs -r grep -ls "\"kind\": \"$2\"" | xargs -r grep -ls -- "$3" | wc -l; }
cx_letter() { [ "$(cx_letters "$@")" -gt 0 ]; }
refused_revive() { ! sb hc-hive revive "$1" "${@:3}" >"$SB/refusal.txt" 2>&1 && grep -q -- "$2" "$SB/refusal.txt"; }
# cx_api <drone> <expression over r, the drone's logged requests>
cx_api() { python3 -I -c 'import json,sys; r=[e for e in map(json.loads,open(sys.argv[1])) if e.get("session")==sys.argv[2] and e.get("tools")]; print(eval(sys.argv[3]))' "$SB_API_LOG" "$(cx_sid "$1")" "$2"; }

cxbrief c1 "FAKE-RUN: printf 'STATUS: DONE\\n## Result\\nc1 first\\n' > $H/drones/c1/report.md"
check "a Claude model is refused before anything starts" cx_refused 'a Claude model' c1 --model opus
check "a codex account that is logged out is refused" cx_refused "codex account 'gone' is logged out" c1 --account gone
check "arguments after -- are refused" cx_refused "are Claude Code's" c1 -- --verbose
printf 'HIVE_ENGINE=codex\nHIVE_CODEX_MODEL=conf-1\n' >"$H/hive.conf"
check "task c1, engine and model from hive.conf" sb hc-hive task c1 "$SB/work/c1.md" --cwd "$SB/work/cx" --remote-control >"$SB/c1.out"
: >"$H/hive.conf"
check "--remote-control is named as ignored" grep -q -- '--remote-control is ignored for c1' "$SB/c1.out"
check "c1 executes its brief" wait_for 60 has_file "$H/drones/c1/report.md"
check "the coordinator is woken by its letter and answers" wait_for 60 acked c1
check "the answer wakes the idle c1, which reads it" wait_for 60 mailbox_empty c1
check "c1 settles, by codex's own status" wait_for 30 idle c1
check "hc ls shows it, under the coordinator" test "$(sb hc ls --json | json - '[(t["parent"], t["status"] in ("idle", "done")) for t in d["terminals"] if t["name"] == "c1"]')" = "[('$(json "$H/coord.json" 'd["terminal"]')', True)]"
check "every request ran on the drone's model" test "$(cx_api c1 'len(r) > 1 and {e["model"] for e in r}')" = "{'conf-1'}"
check "the model got the owner's and the project's CLAUDE.md" test "$(cx_api c1 'r[0]["marks"]')" = "['MARK-OWNER', 'MARK-PROJECT']"
# cx_argv <drone>: the command lines of its server and TUI.
cx_argv() { tr '\0' ' ' <"/proc/$(cx_pid "$1" server)/cmdline" && tr '\0' ' ' <"/proc/$(cx_pid "$1" tui)/cmdline"; }
no_rules_in_argv() { local a; a=$(cx_argv "$1") && [[ $a != *MARK-* && $a != *"You are drone"* ]]; }
check "no command line of c1 shows them" no_rules_in_argv c1
check "and the swarm protocol" test "$(cx_api c1 'r[0]["protocol_of"]')" = "['c1']"
check "the owner's codex config is as it was" cmp "$SB/home/.codex/config.toml" "$SB/cx-config.toml"

echo "--- 17b. a letter leaves a person's draft alone, reaches a running turn, and is heard after Esc"
check "a person types into c1" sb python3 -I "$HERE/person-types.py" c1 "DRAFT-C1 half typed"
check "a letter for c1" sb hc-hive send c1 'beside a draft' --body x
check "c1 reads it" wait_for 60 mailbox_empty c1
wait_for 30 idle c1
check "the draft is still in its prompt" grep -q 'DRAFT-C1 half typed' <<<"$(sb hc read c1 --lines 30)"
check "and never reached the API" test "$(grep -c 'DRAFT-C1' "$SB_API_LOG")" = 0
cxbrief c2 'FAKE-RUN: sleep 8'
check "task c2, a long turn, on the second account" cxtask c2 --model fake-1 --account second
check "c2 works" wait_for 30 cx_works c2
check "a letter while its command runs" sb hc-hive send c2 'mid-turn' --body x
check "c2 reads it" wait_for 60 mailbox_empty c2
check "in the turn that was running" test "$(cx_api c2 'any("mid-turn" in t and "HIVE-MAIL" in t for t in r[1]["user_texts"])')" = True
cx_in_second() { local id; id=$(cx_sid "$1") && [ -n "$id" ] && [ "$(find "$SB/home/.codex-second/sessions" -name "*$id.jsonl" | wc -l)" = 1 ]; }
check "its thread is in the second account" cx_in_second c2
wait_for 30 idle c2
cxbrief c7 'FAKE-RUN: sleep 60'
check "task c7" cxtask c7 --model fake-1
check "c7 works" wait_for 30 cx_works c7
sleep 2
check "a person presses Esc" sb hc keys c7 esc
check "its turn stops" wait_for 30 idle c7
check "a letter for c7" sb hc-hive send c7 'after esc' --body x
check "c7 reads it" wait_for 60 mailbox_empty c7

echo "--- 17c. a denied command, a failed turn"
cxbrief c3 'FAKE-RUN: git push origin main'
check "task c3, which pushes" cxtask c3 --model fake-1
check "its turn ends" wait_for 60 cx_letter c3 done 'turn ended'
check "the push was refused" test -z "$(git -C "$SB/work/cx-remote.git" for-each-ref)"
check "though git itself would have done it" git -C "$SB/work/cx" push -q origin main
cxbrief c4 'FAKE-FAIL: FAKE-OUTAGE of the provider'
check "task c4, whose turn fails" cxtask c4 --model fake-1
check "the coordinator hears of it, with the reason" wait_for 60 cx_letter c4 done 'FAKE-OUTAGE'
check "in a letter loud enough to wake it" cx_letter c4 done 'turn failed (no report)'
check "a letter still wakes c4" sb hc-hive send c4 'after the failure' --body x
check "c4 reads it" wait_for 60 mailbox_empty c4

printf 'HIVE_DRONE_WARN_TOKENS=5\n' >"$H/hive.conf"
cxbrief c8 'FAKE-RUN: true'
check "task c8, under a context limit" cxtask c8 --model fake-1
check "its turn end is held for a handoff, and the letter names the limit" wait_for 60 cx_letter c8 done 'context limit 0k'
check "  the model was asked for it" grep -q 'Context limit 0k' "$SB_API_LOG"
: >"$H/hive.conf"
cat >"$SB/herdr-hive/accounts.conf" <<EOF
max_age = 60
account default  prio=1
account cxfull   prio=1  engine=codex  dir=$SB/home/.codex
account cxroom   prio=2  engine=codex  dir=$SB/home/.codex-second
EOF
python3 -I - "$SB/herdr-hive/usage-cache.json" <<'EOF'
import json, sys, time
now = int(time.time())
json.dump({"accounts": {n: {"measured_at": now, "session_pct": None, "session_reset": None, "session_reset_text": None,
                            "week_pct": p, "week_reset": now + 3 * 86400, "week_reset_text": None}
                        for n, p in {"default": 5, "cxfull": 100, "cxroom": 10}.items()}}, open(sys.argv[1], "w"))
EOF
cxbrief c6 'FAKE-RUN: true'
check "a named codex account without room is refused" cx_refused 'codex account cxfull has no room' c6 --account cxfull
check "task c6 with no --account" cxtask c6 --model fake-1
check "lands on the codex account with room" test "$(json "$H/drones/c6/meta.json" 'd["account"]')" = cxroom
check "and runs in its directory" wait_for 60 cx_in_second c6
rm "$SB/herdr-hive/accounts.conf"

echo "--- 17d. restarts: back in the conversation, no brief twice"
# cx_back <drone>: its codex runs again, on its thread.
cx_back() { tr '\0' ' ' <"/proc/$(cx_pid "$1" tui)/cmdline" | grep -q -- "resume $(cx_sid "$1") $" && idle "$1"; }
one_brief() { cx_api "$1" 'sum("'"$1"'/brief.md" in t for t in r[-1]["user_texts"])'; }
c1_sid=$(cx_sid c1)
check "the core stops" sb hc server stop
check "no codex of c1 is left" test -z "$(cx_pid c1 server)$(cx_pid c1 tui)"
check "a letter for c1 while it is down" sb hc-hive send c1 'cx while down' --body x
check "the core starts" sb hc server start
check "c1 comes back with resume <thread>" wait_for 60 cx_back c1
check "c2 too" wait_for 60 cx_back c2
check "c1 hears the letter sent while it was down" wait_for 60 mailbox_empty c1
wait_for 30 idle c1
check "in its conversation, with one brief" test "$(cx_sid c1) $(one_brief c1)" = "$c1_sid 1"
sleep 10 # the core's rapid-loss guard, as in section 6
check "kill -9 of the core, its holders and the drones" kill -9 $(sb hc server status | json - '" ".join(str(p) for p in [d["pid"]] + [h["pid"] for h in d["holders"]])') $(for d in c1 c2; do term $d '(d.get("foreground") or d)["pid"]'; done)
sleep 1
check "their codex went with them" test -z "$(cx_pid c1 server)$(cx_pid c1 tui)"
check "the core starts" sb hc server start
check "c1 comes back again" wait_for 60 cx_back c1

echo "--- 17e. deaths and revives"
wait_for 60 idle hive-coord
sleep 10
c1_t=$(term c1 'd["address"]')
check "a lone kill -9 of c1's codex" kill -9 "$(cx_pid c1 tui)"
check "the coordinator is told it was revived" wait_for 60 cx_letter c1 died 'revived in'
check "c1 is back in its conversation, in a new terminal" wait_for 60 cx_back c1
check "  the old one is gone" test "$(term c1 'd["address"]')" != "$c1_t"
c2_t=$(term c2 'd["address"]')
check "a lone kill -9 of c2's app-server" kill -9 "$(cx_pid c2 server)"
check "is a death too, and revived" wait_for 60 cx_letter c2 died 'revived in'
check "c2 is back, still on its account" wait_for 60 cx_back c2
check "  in a new terminal" test "$(term c2 'd["address"]')" != "$c2_t"
# Not a lone command: the shell would become it, and codex ends its shell itself.
c5_sleep="sleep 60.$$"
cxbrief c5 "FAKE-RUN: $c5_sleep; echo"
c5_runs() { pgrep -f "^$c5_sleep" >/dev/null; }
check "task c5, with a deny pattern from its task's environment" sb env "HIVE_CODEX_DENY=touch *,nope *" hc-hive task c5 "$SB/work/c5.md" --engine codex --cwd "$SB/work/cx" --model fake-1
check "c5 runs its command" wait_for 30 c5_runs
c5_socket=$(readlink "$H/drones/c5/codex.sock")
check "its server's socket is there, with a lock file" test -S "$c5_socket" -a -e "$c5_socket.lock"
check "hc kill c5" sb hc kill c5
check "a died letter" wait_for 60 cx_letter c5 died 'died without a report: killed'
check "nothing of c5 is left" test -z "$(cx_pid c5 server)$(cx_pid c5 tui)"
check "nor the command it ran" eval '! c5_runs'
check "nor its server's socket and lock file" test ! -e "$c5_socket" -a ! -e "$c5_socket.lock"
check "a revive onto an account without its thread is refused" refused_revive c5 'does not see session' --account second
echo 'MARK-LATE: other rules' >"$SB/work/late.md"
printf 'HIVE_CODEX_EFFORT=low\nHIVE_CODEX_RULES=%s\n' "$SB/work/late.md" >"$H/hive.conf"
check "revive c5, with an effort and rules new in hive.conf" sb hc-hive revive c5
check "c5 is back in its conversation" wait_for 60 cx_back c5
check "the effort is on record, the rules its thread does not take are not" test "$(json "$H/drones/c5/meta.json" 'd["settings"].get("HIVE_CODEX_EFFORT"), "HIVE_CODEX_RULES" in d["settings"]')" = "('low', False)"
check "a letter for c5" sb hc-hive send c5 'cx after revive' --body x
check "c5 reads it" wait_for 60 mailbox_empty c5
check "with one brief" test "$(one_brief c5)" = 1
check "on the new effort, with the rules it began with" test "$(cx_api c5 'r[0]["effort"] != "low", r[-1]["effort"], r[-1]["marks"]')" = "(True, 'low', ['MARK-OWNER', 'MARK-PROJECT'])"
wait_for 30 idle c5
sb hc-hive task c5 "$SB/work/c5.md" >"$SB/refusal.txt" 2>&1
check "a task under the new rules is refused" grep -q 'another .*HIVE_CODEX_RULES.*hc kill c5' "$SB/refusal.txt"
echo HIVE_CODEX_EFFORT=low >"$H/hive.conf"
cxbrief c5b "FAKE-RUN: touch $SB/work/c5-touched"
c5_ends=$(cx_letters c5 done 'turn ended')
sb hc-hive task c5 "$SB/work/c5b.md" --model other >"$SB/refusal.txt" 2>&1
check "another --model for the running c5 is refused" grep -q 'c5 runs on fake-1' "$SB/refusal.txt"
sb hc-hive task c5 "$SB/work/c5b.md" >"$SB/refusal.txt" 2>&1
check "so is a task without the deny pattern c5 was started with" grep -q 'another HIVE_CODEX_DENY.*hc kill c5' "$SB/refusal.txt"
check "a second task for c5, by letter, the same settings spelled otherwise" sb env "HIVE_CODEX_DENY=nope *, touch *," HIVE_DRONE_DISALLOWED_TOOLS=PushNotification hc-hive task c5 "$SB/work/c5b.md"
: >"$H/hive.conf"
c5_ran() { [ "$(cx_letters c5 done 'turn ended')" -gt "$c5_ends" ] && grep -q c5-touched "$SB_API_LOG"; }
check "runs" wait_for 60 c5_ran
check "and the revived c5 still denies its task's pattern" test ! -e "$SB/work/c5-touched"
cxbrief c9 "FAKE-RUN: printf 'STATUS: DONE\\n' > $H/drones/c9/report.md"
check "task c9, on the account's own model" cxtask c9
c9_socket() { readlink "$H/drones/c9/codex.sock" >"$SB/c9.socket"; }
wait_for 10 c9_socket
sb hc kill c9 >/dev/null
check "killed before it had a thread" test -z "$(cx_sid c9)"
c9_socket=$(<"$SB/c9.socket")
check "with nothing left of its server's socket" test -n "$c9_socket" -a ! -e "$c9_socket" -a ! -e "$c9_socket.lock"
check "revive c9" sb hc-hive revive c9 >"$SB/c9.out"
check "hands over the brief" grep -q 'with its brief, which codex had not confirmed' "$SB/c9.out"
check "which runs" wait_for 60 has_file "$H/drones/c9/report.md"
check "once" test "$(one_brief c9)" = 1
check "on that model" test "$(cx_api c9 '{e["model"] for e in r}')" = "{'config-model'}"
wait_for 30 idle c9
sb hc-hive task c9 "$SB/work/c9.md" --model other >"$SB/refusal.txt" 2>&1
check "another --model for the running c9 is refused" grep -q "c9 runs on the account's model" "$SB/refusal.txt"
check "the failed turn of c4 was reported once" test "$(cx_letters c4 done 'turn failed')" = 1

echo "--- 17f. a setting codex refuses, in hive.conf over a core restart"
echo HIVE_DRONE_DISALLOWED_TOOLS=Agent >"$H/hive.conf"
check "the core stops" sb hc server stop
check "the core starts" sb hc server start
check "c5 does not come back" wait_for 60 cx_letter c5 died 'its codex exited, exit 1'
: >"$H/hive.conf"
check "with hive.conf corrected, a revive of c5" sb hc-hive revive c5
check "brings it back in its conversation" wait_for 60 cx_back c5
