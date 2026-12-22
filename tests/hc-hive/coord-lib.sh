# tests/hc-hive/coord-lib.sh — sourced by coord-codex.sh and coord-opencode.sh: the owner's files of a
# coordinator, the directories of the briefs a person gives it, and what both suites ask of it.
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
a=[e for e in map(json.loads,open(sys.argv[1])) if (e["path"]=="/v1/responses" or e.get("session","").startswith("ses_")) and {"rules","compact"} & set(e.get("parts",[]))]
c=[e for e in a if {"compact", "trigger"} & set(e["parts"])]; r=[e for e in a if e["tools"] and e not in c]
print(eval(sys.argv[2]))' "$SB_API_LOG" "$1"; }
cc_bare() { [ "$(term "$(cc_terminal)" 'd["foreground"]["argv"][0]')" = /bin/bash ]; }
summary() { [ "$(cc_api 'len(c)')" -ge "$1" ]; }
refused() { ! sb hc-hive coord-start "${@:2}" >"$SB/refusal.txt" 2>&1 && grep -q -- "$1" "$SB/refusal.txt" && [ ! -e "$H/coord.json" ]; }
