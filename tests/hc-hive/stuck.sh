# tests/hc-hive/stuck.sh — section 18 of test-hc-hive.sh (sourced): the coordinator hears of a drone
# that runs and gets nowhere. It waits out the two minutes a state has to last, so the drones share
# them; what comes later (again, or not yet) is TestStuck in internal/hc/hive.
echo "=== 18. drones that are stuck"
mkdir -p "$SB/home/.config/opencode"
cat >"$SB/home/.config/opencode/opencode.json" <<EOT
{"providers": {"standin": {"name": "standin", "package": "@ai-sdk/anthropic",
  "settings": {"baseURL": "http://127.0.0.1:$SB_PORT/v1", "apiKey": "$SB_KEY"}, "models": {"fake-1": {"name": "fake"}}}}}
EOT
mkdir -p "$SB/home/.codex"
cat >"$SB/home/.codex/config.toml" <<EOT
model = "config-model"
model_provider = "standin"
[model_providers.standin]
name = "standin"
base_url = "http://127.0.0.1:$SB_PORT/v1"
wire_api = "responses"
[tui]
screen_reader_detection_done = true
EOT
printf '{"OPENAI_API_KEY":"%s"}\n' "$SB_KEY" >"$SB/home/.codex/auth.json"
printf 'HIVE_WORKING_WARN=60\nHIVE_SWEEP_BGWAIT=60\n' >"$H/hive.conf"
stask() { # stask <drone> <brief line> [task options]
  local n=$1; printf '# Brief %s\nRules: sandbox\n## Task\n%s\n' "$n" "$2" >"$SB/work/$n.md"; shift 2
  sb hc-hive task "$n" "$SB/work/$n.md" "$@"
}
stuck() { letter_in "$1" stuck "${2:-}"; } # stuck <drone> [<text>]: how many such letters came from it
# An account on which nobody has approved the API key: Claude Code asks before it does anything.
sb_account raw
sed -i 's/"customApiKeyResponses":{[^}]*},//' "$SB/home/.claude-raw/.claude.json"
sb_account asks
sb_ask_bypass "$SB/home/.claude-asks"
# Claude Code looks a folder's trust up by its real path.
mkdir "$SB/real"; ln -s real "$SB/link"
check "a coordinator comes up" coord_up
check "a task on an account that would ask about the bypass mode is refused" \
  eval '! stask sno "FAKE-RUN: true" --account asks --force 2>"$SB/refusal.txt" && grep -q "on account asks: run CLAUDE_CONFIG_DIR=$SB/home/.claude-asks claude --dangerously-skip-permissions" "$SB/refusal.txt"'
check "  before anything of it is there" test ! -e "$H/drones/sno"
check "task sraw, which stops at a dialog before its first turn" stask sraw 'FAKE-RUN: true' --account raw --force
check "task sask, which asks the person a question" stask sask 'FAKE-ASK: which way to go'
check "task sidle, in a directory behind a link, whose turn ends without a report" stask sidle 'FAKE-RUN: true' --cwd "$SB/link/"
check "task soc, the same on opencode" stask soc 'FAKE-RUN: true' --engine opencode --model standin/fake-1
check "task sxbg, on codex, whose turn ends beside a background shell" stask sxbg 'FAKE-BG: sleep 500' --engine codex
check "task sxwork, one long turn on codex" stask sxwork 'FAKE-THINK: 280' --engine codex
check "task swork, one long turn" stask swork 'FAKE-RUN: sleep 500'
check "task sbg, whose turn ends beside a background shell" stask sbg 'FAKE-BG: sleep 500'
check "task sdone, which reports" stask sdone "FAKE-RUN: printf 'STATUS: DONE\\n' > $H/drones/sdone/report.md"
check "task skill, killed in its turn" stask skill 'FAKE-RUN: sleep 500'
check "skill works" wait_for 60 working skill
check "hc kill skill" sb hc kill skill
in_state() { [ "$(term "$1" '(d.get("status") or {}).get("state")')" = "$2" ]; }
check "the core says that sask is blocked" wait_for 60 in_state sask blocked
check "  that sidle is done" wait_for 60 in_state sidle done
check "  that soc is idle" wait_for 60 in_state soc idle
check "  that sxbg is done: codex says nothing of its background shell, and is not woken by its end" wait_for 60 in_state sxbg done
check "  that sxwork works" wait_for 60 in_state sxwork working
bg_waits() { [ "$(term sbg 'd["status"]["state"]+" "+d["status"].get("msg", "")')" = "working 1 shell still running" ]; }
check "  and that sbg works, on a shell that still runs" wait_for 60 bg_waits
check "  and nothing at all of sraw" test "$(term sraw '(d["state"], d["status"])')" = "('live', None)"

stays() { ! sb hc-hive move "$1" web 2>"$SB/refusal.txt" && grep -q "$2" "$SB/refusal.txt" || { cat "$SB/refusal.txt"; return 1; }; }
mkdir -p "$H/fronts/web"
check "a move that would end a turn is refused" stays swork 'in the middle of a turn'
check "  or a dialog" stays sask 'waits on a dialog'
check "  or a background shell" stays sbg 'background work: 1 shell still running'
check "  also one that codex keeps quiet about" stays sxbg 'background work: .*sleep 500'

check "the coordinator is woken over swork's long turn, and reads it" wait_for 200 read_letter swork stuck 'working in one turn since'
check "  and over sxwork's" wait_for 70 read_letter sxwork stuck 'working in one turn since'
check "it is told of sask's dialog, with the question" wait_for 70 read_letter sask stuck 'blocked on a dialog since .*which way to go'
check "  of sidle's end without a report" wait_for 70 read_letter sidle stuck 'idle since .* without a report'
check "  of soc's" wait_for 70 read_letter soc stuck 'idle since .* without a report'
check "  of sxbg's" wait_for 70 read_letter sxbg stuck 'idle since .* without a report'
check "    whose letter names the background shell codex keeps quiet about" test "$(stuck sxbg 'which codex does not report')" = 1
check "  of sbg's wait" wait_for 70 read_letter sbg stuck 'idle since .* on background work, no report: 1 shell still running'
check "  and of sraw, which has said nothing" wait_for 70 read_letter sraw stuck 'no state reported since its start'
check "each was told once, though the coordinator's ear started anew after every letter" \
  test "$(stuck sask):$(stuck sidle):$(stuck soc):$(stuck sxbg):$(stuck swork):$(stuck sbg):$(stuck sraw)" = 1:1:1:1:1:1:1
check "never a word of sdone, which has reported, or of skill, which was killed" test "$(stuck sdone):$(stuck skill)" = 0:0
: >"$H/hive.conf"
