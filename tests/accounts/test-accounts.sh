#!/usr/bin/env bash
# tests/accounts/test-accounts.sh <path-to-hc-hive>
# Tests of hc-hive accounts. The account a drone starts or comes back on is in tests/hc-hive, against a real
# core, and in internal/accounts, with the parser of the panel.
# Nothing real runs: tmux is the stand-in in fake-bin/, HOME and
# HIVE_DIR are throwaway directories, and the /usage panels are fixtures — captured with the machine's
# own lines replaced (fixtures/panel-*.txt): two from Claude Code 2.1.294, which still had a session
# limit, panel-week-only.txt from a later one, which shows the week alone, and
# panel-heading-suffix.txt, whose weekly heading carries a promotion; the rest built in the same
# layout by panel() below.
# The sections are split into PARTS that need nothing from each other and run side by side, each
# with a world of its own; '--part N' in front of the path runs one of them.
set -uo pipefail

HERE="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
PARTS=3
if [ "${1:-}" != --part ]; then
  . "$ROOT/tests/lib/parallel.sh"
  HIVE_ARG=("$@")
  one() { bash "$HERE/test-accounts.sh" --part "$1" "${HIVE_ARG[@]}"; }
  parallel "$PARTS" one $(seq "$PARTS")
  exit
fi
PART=$2; shift 2
part() { [ "$1" -le "$PARTS" ] || { echo "part $1 of $PARTS never runs" >&2; exit 2; }; [ "$PART" = "$1" ]; }
. "$ROOT/tests/lib/env.sh"
HIVE="$(readlink -f "${1:?usage: test-accounts.sh <path-to-hc-hive>}")"
[ -x "$HIVE" ] || { echo "not executable: $HIVE" >&2; exit 2; }
echo "testing: $HIVE"

T="$(mktemp -d)" && ERRF="$(mktemp)" || { echo "mktemp failed" >&2; exit 2; }
# world() empties "$T"/* before every section: an empty T would make that /*.
[ -n "$T" ] && [ -d "$T" ] || { echo "no temp directory: '$T'" >&2; exit 2; }
trap 'rm -rf "$T" "$ERRF"' EXIT
export TZ=Europe/Berlin
export HOME="$T/home" HIVE_DIR="$T/hive" FAKE_TMUX_DIR="$T/tmux" FAKE_PANELS="$T/panels"
export PATH="$HERE/fake-bin:$PATH"
export HIVE_SHARED_DIR="$HIVE_DIR"   # where hc-hive keeps accounts.conf and the cache
export HIVE_USAGE_TIMEOUT=5     # seconds per measurement step; the hang tests lower it

# --- assertions -------------------------------------------------------------
PASS=0; FAIL=0; SKIP=0
ok()    { PASS=$((PASS+1)); printf '  ok    %s\n' "$1"; }
skip()  { SKIP=$((SKIP+$1)); printf '  skip  %s (%d assertions)\n' "$2" "$1"; }   # skip <count> <why>
bad()   { FAIL=$((FAIL+1)); printf '  FAIL  %s\n' "$1"; shift; printf '        %s\n' "$@"; }
eq()    { if [ "$2" = "$3" ]; then ok "$1"; else bad "$1" "expected: $2" "actual:   $3"; fi; }
has()   { case "$3" in *"$2"*) ok "$1" ;; *) bad "$1" "missing:  $2" "in:       $3" ;; esac; }
hasnt() { case "$3" in *"$2"*) bad "$1" "unwanted: $2" "in:       $3" ;; *) ok "$1" ;; esac; }
like()  { if [[ "$3" =~ $2 ]]; then ok "$1"; else bad "$1" "no match: $2" "in:       $3"; fi; }
section() { printf '\n%s\n' "$1"; }

# run <command...> — OUT = stdout, ERR = stderr, RC = exit code
run() { OUT=$("$@" 2>"$ERRF"); RC=$?; ERR=$(cat "$ERRF"); }
row() { printf '%s\n' "$OUT" | grep -E "^$1 " || true; }
sessions() { grep -c "^new " "$FAKE_TMUX_DIR/log" 2>/dev/null || true; }
session_dirs() { grep '^new ' "$FAKE_TMUX_DIR/log" | awk '{print $4}' | sort -u; }      # where the sessions ran
trusted() {  # trusted <account> <dir> — True when that account's config pre-trusts the directory
  local cfg="$HOME/.claude.json"; [ "$1" = default ] || cfg="$HOME/.claude-$1/.claude.json"
  python3 -c "import json,sys; print(json.load(open(sys.argv[1])).get('projects',{}).get(sys.argv[2],{}).get('hasTrustDialogAccepted'))" "$cfg" "$2" 2>/dev/null
}
kills()    { grep -c "^kill " "$FAKE_TMUX_DIR/log" 2>/dev/null || true; }

# --- the world ----------------------------------------------------------------
account_home() {  # account_home <name> <email> — a logged-in, onboarded account sharing projects/ with the default one
  local cfg="$HOME/.claude.json"
  if [ "$1" != default ]; then
    mkdir -p "$HOME/.claude-$1"; echo '{}' > "$HOME/.claude-$1/.credentials.json"
    ln -sfn "$HOME/.claude/projects" "$HOME/.claude-$1/projects"; cfg="$HOME/.claude-$1/.claude.json"
  fi
  printf '{"hasCompletedOnboarding":true,"oauthAccount":{"emailAddress":"%s"},"projects":{"%s":{"hasTrustDialogAccepted":true}}}\n' \
    "$2" "$HOME" > "$cfg"
}
world() {  # a clean HOME, HIVE_DIR and stand-in state: accounts default, alpha, beta, gamma, delta
  rm -rf "${T:?}"/*; mkdir -p "$HOME/.claude/projects" "$HIVE_DIR" "$FAKE_TMUX_DIR" "$FAKE_PANELS"
  : > "$FAKE_TMUX_DIR/log"
  account_home default owner@example.com
  local a; for a in alpha beta gamma delta; do account_home "$a" "$a@example.com"; done
}
conf() { cat > "$HIVE_DIR/accounts.conf"; }
# cache <name>:<age s>:<session %|->:<session reset in s|->:<week %>:<week reset in s|-> ...
# A session '-' is a measurement of a panel without a session limit (session fields null).
# A reset ahead gets RESET_SLACK seconds on top: hc-hive reads the clock after the cache is written, and a
# reset 7200 s ahead must render as 'in 2h00m', not as 'in 1h59m' when a second ticks in between.
RESET_SLACK=30
cache() {
  CACHE_NOW=$(date +%s)
  python3 - "$HIVE_DIR/usage-cache.json" "$CACHE_NOW" "$RESET_SLACK" "$@" <<'PY'
import json, sys
now, slack, acc = int(sys.argv[2]), int(sys.argv[3]), {}
def reset(s):
    return None if s == '-' else now + int(s) + (slack if int(s) > 0 else 0)
for spec in sys.argv[4:]:
    name, age, sp, sr, wp, wr = spec.split(':')
    acc[name] = {'measured_at': now - int(age),
                 'session_pct': None if sp == '-' else int(sp), 'session_reset': reset(sr), 'session_reset_text': None,
                 'week_pct': int(wp), 'week_reset': reset(wr), 'week_reset_text': None}
json.dump({'accounts': acc}, open(sys.argv[1], 'w'))
PY
}
# panel <session %|-> <session reset line|-> <week %> <week reset line|-> — a /usage panel in the real layout.
# A session '-' leaves the "Current session" section out, as Claude Code does since it has no session limit.
# The per-model section and the "contributing" lines carry numbers of their own on purpose: a parser
# that reads the wrong line shows up as 77% or 93%.
panel() {
  printf '   Settings  Status   Config   Usage   Stats\n\n   Session\n\n   Total cost:            $0.0000\n\n'
  if [ "$1" != - ]; then
    printf '   Current session\n   ███▌                                               %s%% used\n' "$1"
    [ "$2" = - ] || printf '   %s\n' "$2"
  fi
  printf '\n   Current week (all models)\n   █████                                              %s%% used\n' "$3"
  [ "$4" = - ] || printf '   %s\n' "$4"
  printf '\n   Current week (Fable)\n   ██████████████                                     77%% used\n   Resets Nov 1, 1am (Europe/Berlin)\n\n'
  printf "   What's contributing to your limits usage?\n\n   93%% of your usage was at >150k context\n"
  printf '   88%% of your usage was while 4+ sessions ran in parallel\n\n   Esc to cancel\n'
}
SESSION_IN_2H="$(date -d '+2 hours' '+Resets %-I:%M%P (Europe/Berlin)')"
WEEK_IN_3D="$(date -d '+3 days' '+Resets %b %-d, %-I%P (Europe/Berlin)')"
WEEK_IN_3D_SHOWN="$(date -d '+3 days' '+%b %d %H:00')"

three() { conf <<'EOF'
max_age = 10
account alpha    prio=1  week_threshold=90
account beta     prio=2  week_threshold=90
account default  prio=3  week_threshold=90
EOF
}
if part 1; then
# =============================================================================

# =============================================================================
section "accounts.conf"
world
run "$HIVE" accounts
eq "no accounts.conf: hc-hive accounts fails"       1 "$RC"
has "no accounts.conf: says so"                  "no config at $HIVE_DIR/accounts.conf" "$ERR"
has "no accounts.conf: prints the format"        "account alt      prio=1  week_threshold=80" "$ERR"
has "no accounts.conf: says the threshold is weekly" "The threshold is on the weekly limit" "$ERR"

conf <<'EOF'
max_age = 10
account Alpha prio=1
account beta prio=one
account beta week_threshold=0
account gamma colour=red
acount delta
account delta threshold=90
account zeta session_threshold=101
EOF
run "$HIVE" accounts
eq "broken accounts.conf: fails"                 1 "$RC"
has "bad name, with its line"                    "line 2: account name 'Alpha' rejected" "$ERR"
has "bad prio"                                   "line 3: 'prio=one' not understood" "$ERR"
has "duplicate account"                          "line 4: account 'beta' is listed twice" "$ERR"
has "threshold out of range"                     "line 4: 'week_threshold=0' not understood" "$ERR"
has "unknown setting"                            "line 5: 'colour=red' not understood" "$ERR"
has "unknown line"                               'line 6: expected "account <name> ..."' "$ERR"
has "a bare 'threshold' does not say which limit: refused, with the two names" \
    "line 7: 'threshold=90' not understood — prio=<n>, week_threshold=<1-100>, session_threshold=<1-100>, hard, disabled" "$ERR"
has "session threshold out of range"             "line 8: 'session_threshold=101' not understood" "$ERR"

conf <<'EOF'
max_age = 0
account alpha
EOF
run "$HIVE" accounts
has "max_age below one minute is refused"        "line 1: max_age is in minutes, 1 or more" "$ERR"

printf 'account alpha\n\xff\xfe\x00not text\n' > "$HIVE_DIR/accounts.conf"
run "$HIVE" accounts
eq "an accounts.conf that is not text: fails"    1 "$RC"
has "an accounts.conf that is not text: says so" "$HIVE_DIR/accounts.conf cannot be read" "$ERR"
hasnt "an accounts.conf that is not text: no Python traceback" "Traceback" "$ERR"

# anything called accounts.conf is a config to judge: a directory there is broken, not absent
rm "$HIVE_DIR/accounts.conf"; mkdir "$HIVE_DIR/accounts.conf"
run "$HIVE" accounts
eq "accounts.conf is a directory: fails"         1 "$RC"
has "accounts.conf is a directory: says so"      "$HIVE_DIR/accounts.conf cannot be read" "$ERR"
rmdir "$HIVE_DIR/accounts.conf"

# the shipped example must stay a config hc-hive accepts
account_home alt alt@example.com
cp "$ROOT/docs/examples/accounts.conf.example" "$HIVE_DIR/accounts.conf"
run "$HIVE" accounts
eq "the shipped accounts.conf.example is accepted" 0 "$RC"
like "the example: its first account, to 80% of its week" '^alt +claude +1 +week 80% +alt@' "$(row alt)"
like "the example: the default account behind a hard 60%" '^default +claude +2 +week 60% hard +owner@' "$(row default)"
hasnt "the example: its commented-out account is not listed" "spare" "$OUT"

conf <<'EOF'
# comments and blank lines are fine

max_age=5
account beta                      # no prio = position in the file, no threshold = week 90
account alpha week_threshold=85% hard
account gamma week_threshold=70 session_threshold=95
EOF
run "$HIVE" accounts
eq "defaults: accepted"                          0 "$RC"
like "no prio: first line is prio 1, threshold week 90%" '^beta +claude +1 +week 90% +beta@' "$(row beta)"
like "no prio: second line is prio 2; week 85% hard" '^alpha +claude +2 +week 85% hard +alpha@' "$(row alpha)"
like "a session threshold is shown next to the weekly one" '^gamma +claude +3 +week 70%, session 95% +gamma@' "$(row gamma)"
has "never measured: says so"                    "usage: never measured — run: hc-hive accounts --refresh" "$OUT"
like "never measured: no data, and the best blind guess is marked" 'no data <- SELECTED$' "$(row beta)"

# =============================================================================
section "table and statuses (the reference picture)"
world
conf <<'EOF'
max_age = 10
account alpha    prio=1  week_threshold=90
account beta     prio=2  week_threshold=90
account gamma    prio=3  week_threshold=90
account delta    prio=4  week_threshold=90  hard
account default  prio=5  week_threshold=90
account off      prio=6  week_threshold=90  disabled
EOF
cache alpha:240:24:16080:90:432000 beta:240:0:-:100:10800 gamma:240:100:7080:23:345600 \
      delta:240:0:-:92:25200 default:240:0:-:28:500000 off:240:1:-:1:-
run "$HIVE" accounts
eq "table: exit 0"                               0 "$RC"
eq "header: age of the measurement"              "usage from 4 min ago" "$(head -1 <<<"$OUT")"
like "column headers"                            '^ACCOUNT +ENGINE +PRIO +THRESHOLD +EMAIL +SESSION +SESSION RESET +WEEK +WEEK RESET +STATUS$' "$(sed -n 2p <<<"$OUT")"
like "alpha: over threshold: week"               '^alpha +claude +1 +week 90% +alpha@example.com +24% +[A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in 4h28m\) +90% +[A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} +over threshold: week$' "$(row alpha)"
like "beta: UNAVAILABLE: week 100%, no session window" '^beta .* 0% +- +100% .* UNAVAILABLE: week 100%$' "$(row beta)"
like "gamma: UNAVAILABLE: session 100%"          '^gamma .* 100% .*\(in 1h58m\) +23% .* UNAVAILABLE: session 100%$' "$(row gamma)"
like "delta: hard threshold shown and named"     '^delta +claude +4 +week 90% hard .* 92% .* over threshold: week \(hard\)$' "$(row delta)"
like "default: available and SELECTED"           '^default +claude +5 +week 90% +owner@example.com +0% +- +28% .* available <- SELECTED$' "$(row default)"
like "off: disabled, its numbers not shown"      '^off +claude +6 +week 90% +- +- +- +- +- +disabled$' "$(row off)"
eq "exactly one account is SELECTED"             1 "$(grep -c 'SELECTED' <<<"$OUT")"
hasnt "piped output carries no colours"          $'\x1b' "$OUT"

if command -v script >/dev/null; then
  TTY_OUT=$(script -qec "$(printf '%q' "$HIVE") accounts" /dev/null)
  has "on a TTY: selected account green"         $'\x1b[32mdefault\x1b[0m' "$TTY_OUT"
  has "on a TTY: over threshold yellow"          $'\x1b[33mover threshold: week\x1b[0m' "$TTY_OUT"
  has "on a TTY: unavailable red"                $'\x1b[31mUNAVAILABLE: week 100%\x1b[0m' "$TTY_OUT"
  has "on a TTY: a full percentage red"          $'\x1b[31m100%\x1b[0m' "$TTY_OUT"
  has "on a TTY: a percentage over threshold yellow" $'\x1b[33m92%\x1b[0m' "$TTY_OUT"
  has "on a TTY: a low percentage green"         $'\x1b[32m24%\x1b[0m' "$TTY_OUT"
  TTY_OUT=$(NO_COLOR=1 script -qec "$(printf '%q' "$HIVE") accounts" /dev/null)
  hasnt "NO_COLOR switches colours off on a TTY" $'\x1b[3' "$TTY_OUT"
else
  skip 7 "colour tests: no script(1) to provide a TTY"
fi

cache alpha:2820:10:3600:10:432000
run "$HIVE" accounts
has "an old measurement is called stale"         "usage from 47 min ago — STALE (max_age 10 min)" "$OUT"

# the threshold is on the weekly limit; the session limit counts earlier than 100% only where asked
conf <<'EOF'
account alpha    prio=1  week_threshold=90  session_threshold=90
account beta     prio=2  week_threshold=90
account gamma    prio=3  week_threshold=90
EOF
cache alpha:60:95:3600:91:432000 beta:60:95:3600:10:432000 gamma:60:100:-30:20:432000
run "$HIVE" accounts
like "a session threshold, when set, counts: both windows over, both named" '^alpha +claude +1 +week 90%, session 90% .* over threshold: session, week$' "$(row alpha)"
like "without a session threshold a session at 95% is still room" '^beta .* 95% .* 10% .* available <- SELECTED$' "$(row beta)"
like "a window whose reset has passed counts as 0%" '^gamma .* 0% +- +20% .* available$' "$(row gamma)"
if command -v script >/dev/null; then
  TTY_OUT=$(script -qec "$(printf '%q' "$HIVE") accounts" /dev/null)
  has "on a TTY: a session over its own threshold yellow" $'\x1b[33m95%\x1b[0m' "$TTY_OUT"
  has "on a TTY: a session at 95% without a session threshold green" $'\x1b[32m95%\x1b[0m' "$TTY_OUT"
else
  skip 2 "session colour tests: no script(1) to provide a TTY"
fi

HIVE_ACCOUNT=beta run "$HIVE" accounts
like "HIVE_ACCOUNT: the pinned account is the SELECTED one" 'SELECTED \(HIVE_ACCOUNT\)$' "$(row beta)"
has "HIVE_ACCOUNT: the table says the selection is off" "HIVE_ACCOUNT=beta is set: a new drone runs on it and the automatic selection is off" "$OUT"

# a cache somebody edited by hand: valid JSON, wrong types
printf '{"accounts":{"alpha":{"measured_at":"yesterday","session_pct":"12","week_pct":5},"beta":["x"],"gamma":{"measured_at":%s,"session_pct":10,"session_reset":"soon","week_pct":20,"week_reset":null},"delta":7}}' \
  "$(date +%s)" > "$HIVE_DIR/usage-cache.json"
run "$HIVE" accounts
eq "a cache with wrong types: the table still comes out" 0 "$RC"
hasnt "a cache with wrong types: no Python traceback" "Traceback" "$ERR$OUT"
like "an entry with wrong types is no data"      '^alpha .* no data$' "$(row alpha)"
like "an entry that is not an object is no data" '^beta .* no data$' "$(row beta)"
like "a bad reset next to good numbers: the numbers stay, the reset goes" '^gamma .* 10% +- +20% +- +available <- SELECTED$' "$(row gamma)"
HIVE_USAGE_TIMEOUT=2 run "$HIVE" accounts --pick
eq "a cache with wrong types: the pick still works" "gamma" "${OUT%% *}"
printf 'not json at all' > "$HIVE_DIR/usage-cache.json"
run "$HIVE" accounts
has "a cache that is not JSON counts as never measured" "usage: never measured" "$OUT"

# =============================================================================
section "selection — hc-hive accounts --pick (fresh cache, nothing is measured)"
world
three; cache alpha:60:10:3600:20:432000 beta:60:0:-:0:432000 default:60:0:-:0:432000
run "$HIVE" accounts --pick
eq "lowest prio under its threshold" "alpha — prio 1, session 10%, week 20%, under its threshold (week 90%)" "$OUT"

cache alpha:60:10:3600:95:432000 beta:60:30:3600:40:432000 default:60:0:-:0:432000
run "$HIVE" accounts --pick
eq "prio 1 over threshold: prio 2 takes it" \
   "beta — prio 2, session 30%, week 40%, under its threshold (week 90%); passed over: alpha (over threshold: week)" "$OUT"

cache alpha:60:10:3600:100:432000 beta:60:100:3600:40:432000 default:60:89:3600:89:432000
run "$HIVE" accounts --pick
eq "full accounts are never taken; 89% is under 90%" \
   "default — prio 3, session 89%, week 89%, under its threshold (week 90%); passed over: alpha (UNAVAILABLE: week 100%), beta (UNAVAILABLE: session 100%)" "$OUT"

cache alpha:60:99:3600:10:432000 beta:60:0:-:0:432000 default:60:0:-:0:432000
run "$HIVE" accounts --pick
eq "the threshold is weekly: a session at 99% is still room" \
   "alpha — prio 1, session 99%, week 10%, under its threshold (week 90%)" "$OUT"

cache alpha:60:10:3600:90:432000 beta:60:10:3600:95:432000 default:60:10:3600:99:432000
run "$HIVE" accounts --pick
eq "all over threshold: the first by prio, as a last resort (90% is over 90%)" \
   "alpha — LAST RESORT — no account is under its threshold; prio 1, session 10%, week 90%, its threshold (week 90%) is not hard" "$OUT"

conf <<'EOF'
account alpha    prio=1  week_threshold=90  session_threshold=80
account beta     prio=2  week_threshold=90
EOF
cache alpha:60:85:3600:10:432000 beta:60:85:3600:10:432000
run "$HIVE" accounts --pick
eq "a session threshold, where set, takes the account out of the first choice" \
   "beta — prio 2, session 85%, week 10%, under its threshold (week 90%); passed over: alpha (over threshold: session)" "$OUT"
cache alpha:60:70:3600:10:432000 beta:60:85:3600:10:432000
run "$HIVE" accounts --pick
eq "under both of its thresholds: both are named in the reason" \
   "alpha — prio 1, session 70%, week 10%, under its threshold (week 90%, session 80%)" "$OUT"

conf <<'EOF'
account alpha    prio=1  week_threshold=90  hard
account beta     prio=2  week_threshold=90
account default  prio=3  week_threshold=90  hard
EOF
cache alpha:60:10:3600:95:432000 beta:60:10:3600:95:432000 default:60:10:3600:95:432000
run "$HIVE" accounts --pick
like "hard: over its threshold an account is not even a last resort" '^beta — LAST RESORT .*passed over: alpha \(over threshold: week \(hard\)\)$' "$OUT"

cache alpha:60:10:3600:95:432000 beta:60:10:3600:100:172800 default:60:10:3600:91:432000
run "$HIVE" accounts --pick
eq "nothing selectable: refused"                 1 "$RC"
has "nothing selectable: says so"                "no account is selectable:" "$ERR"
has "nothing selectable: each account with its state" "alpha: over threshold: week (hard) — room again" "$ERR"
like "nothing selectable: when a full account gets room" 'beta: UNAVAILABLE: week 100% — room again [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2}' "$ERR"
has "nothing selectable: the way out"            "force an account with --account NAME" "$ERR"
run "$HIVE" accounts
has "nothing selectable: the table says it too"  "no account is selectable: a new drone without --account is refused" "$OUT"
hasnt "nothing selectable: nothing is marked"    "SELECTED" "$OUT"

conf <<'EOF'
account alpha    prio=1  week_threshold=90  disabled
account beta     prio=2  week_threshold=90
EOF
cache alpha:60:0:-:0:432000 beta:60:10:3600:95:432000
run "$HIVE" accounts --pick
like "disabled: never taken, even when it is the only one with room" '^beta — LAST RESORT' "$OUT"

three; cache alpha:60:100:-30:20:432000 beta:60:0:-:0:432000 default:60:0:-:0:432000
run "$HIVE" accounts --pick
like "a full window whose reset has passed is room again" '^alpha — prio 1, session 0%, week 20%' "$OUT"

conf <<'EOF'
account default  prio=3
account beta     prio=2
account alpha    prio=1
EOF
cache alpha:60:10:3600:20:432000 beta:60:0:-:0:432000 default:60:0:-:0:432000
run "$HIVE" accounts --pick
like "prio decides, not the order in the file"   '^alpha — prio 1' "$OUT"

conf <<'EOF'
account alpha    prio=1  week_threshold=50
account beta     prio=2  week_threshold=90
EOF
cache alpha:60:20:3600:60:432000 beta:60:20:3600:60:432000
run "$HIVE" accounts --pick
like "thresholds are per account"                '^beta — prio 2, .*passed over: alpha \(over threshold: week\)$' "$OUT"

# a table of ceilings: the first account to 100%; the next two to 80% of the week, default to 60% —
# all three hard: past them an account is not taken at all
ceilings() { conf <<'EOF'
account alpha    prio=1  week_threshold=100
account beta     prio=2  week_threshold=80  hard
account gamma    prio=3  week_threshold=80  hard
account default  prio=4  week_threshold=60  hard
EOF
}
ceilings; cache alpha:60:99:3600:99:432000 beta:60:0:-:0:432000 gamma:60:0:-:0:432000 default:60:0:-:0:432000
run "$HIVE" accounts --pick
like "a 100% threshold: the first account is taken until it is full" '^alpha — prio 1, session 99%, week 99%, under its threshold \(week 100%\)$' "$OUT"
ceilings; cache alpha:60:10:3600:100:432000 beta:60:10:3600:80:432000 gamma:60:99:3600:79:432000 default:60:0:-:0:432000
run "$HIVE" accounts --pick
like "first full, second at its 80% ceiling: the third at 79% of the week takes it" '^gamma — prio 3, session 99%, week 79%, under its threshold \(week 80%\); passed over: alpha \(UNAVAILABLE: week 100%\), beta \(over threshold: week \(hard\)\)$' "$OUT"
ceilings; cache alpha:60:10:3600:100:432000 beta:60:100:3600:85:432000 gamma:60:10:3600:100:432000 default:60:10:3600:59:432000
run "$HIVE" accounts --pick
like "the default account under its 60% is taken when the others have no room" '^default — prio 4, session 10%, week 59%, under its threshold \(week 60%\)' "$OUT"

# no account has room: first full for another 2 h (session), the ceilings of the rest reset in 1, 3 and 5 days
ceilings; cache alpha:60:100:7200:10:500000 beta:60:10:3600:85:86400 gamma:60:10:3600:90:259200 default:60:10:3600:60:432000
run "$HIVE" accounts --pick
eq "every ceiling reached: nothing is taken, not even as a last resort" 1 "$RC"
eq "every ceiling reached: nothing on stdout"    "" "$OUT"
has "refusal: says so"                           "no account is selectable:" "$ERR"
like "refusal: the full account, with when its session comes back" 'alpha: UNAVAILABLE: session 100% — room again [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in 2h00m\)' "$ERR"
like "refusal: an account at its ceiling, with when its week resets" 'beta: over threshold: week \(hard\) — room again [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in 1d0h\)' "$ERR"
like "refusal: the third account"                'gamma: over threshold: week \(hard\) — room again .* \(in 3d0h\)' "$ERR"
like "refusal: the default account at exactly its 60%" 'default: over threshold: week \(hard\) — room again .* \(in 5d0h\)' "$ERR"
like "refusal: names the account that gets room first" 'First to get room: alpha, [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in 2h00m\)\.' "$ERR"
has "refusal: the way out"                       "Wait for that reset, or force an account with --account NAME." "$ERR"
run "$HIVE" accounts
has "every ceiling reached: the table says a new drone is refused" "no account is selectable: a new drone without --account is refused" "$OUT"
hasnt "every ceiling reached: nothing is marked SELECTED" "SELECTED" "$OUT"
like "every ceiling reached: the table shows the ceiling and what hit it" '^beta +claude +2 +week 80% hard .* 85% .* over threshold: week \(hard\)$' "$(row beta)"

# the account that gets room first is the one whose blocking window ends first, not the first in the list
ceilings; cache alpha:60:10:3600:100:500000 beta:60:10:3600:85:7200 gamma:60:10:3600:90:259200 default:60:10:3600:60:432000
run "$HIVE" accounts --pick
like "refusal: the first reset can belong to an account further down" 'First to get room: beta, .* \(in 2h00m\)\.' "$ERR"

three; cache alpha:60:10:3600:20:432000 beta:60:0:-:0:432000 default:60:0:-:0:432000
HIVE_ACCOUNT=beta run "$HIVE" accounts --pick
eq "HIVE_ACCOUNT pins the account"               "beta — HIVE_ACCOUNT pins it; the automatic selection is off" "$OUT"
eq "none of the picks above measured anything"   0 "$(sessions)"

fi # part 1
if part 2; then
# =============================================================================
section "measurement — hc-hive accounts --refresh (stand-in tmux, fixture panels)"
world
conf <<'EOF'
max_age = 10
account alpha    prio=1  week_threshold=90
account beta     prio=2  week_threshold=90
account default  prio=3  week_threshold=90
account gamma    prio=4  week_threshold=90  disabled
account ghost    prio=5  week_threshold=90
EOF
mkdir -p "$HOME/.claude-ghost"      # a config dir nobody logged in to
panel 24 "$SESSION_IN_2H" 91 "$WEEK_IN_3D"  > "$FAKE_PANELS/alpha.txt"
panel 100 "$SESSION_IN_2H" 12 "$WEEK_IN_3D" > "$FAKE_PANELS/beta.txt"
panel 0 - 28 'Resets tomorrow at noon'      > "$FAKE_PANELS/default.txt"
panel 1 - 1 "$WEEK_IN_3D"                   > "$FAKE_PANELS/gamma.txt"
run "$HIVE" accounts --refresh
# The stand-in panels carry a "Current week (Fable)" at 77%, resetting Nov 1: a column of the Go table.
FABLE='77%, resets Nov 01 01:00 +'
eq "refresh: exit 0"                             0 "$RC"
has "refresh: says what it measures"             "accounts: measuring alpha beta default ghost" "$ERR"
eq "refresh: one session per enabled, usable account" 3 "$(sessions)"
eq "refresh: every session is killed"            3 "$(kills)"
hasnt "refresh: a disabled account is not measured" " gamma" "$(cat "$FAKE_TMUX_DIR/log")"
eq "refresh: the sessions have distinct names"   3 "$(grep '^new ' "$FAKE_TMUX_DIR/log" | awk '{print $2}' | sort -u | wc -l)"
like "refresh: header says fresh"                '^usage from <1 min ago$' "$(head -1 <<<"$OUT")"
like "alpha measured: 24% / 91%, resets shown"   "^alpha .* 24% +[A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in (1h5[89]m|2h00m)\) +91% +$WEEK_IN_3D_SHOWN +${FABLE}over threshold: week\$" "$(row alpha)"
like "beta measured: session 100%"               'UNAVAILABLE: session 100%$' "$(row beta)"
like "default measured: unknown reset wording shown as printed" "^default .* 0% +- +28% +tomorrow at noon +${FABLE}available <- SELECTED\$" "$(row default)"
like "ghost: not logged in = UNAVAILABLE"        "^ghost .* - +- +- +- +UNAVAILABLE: account 'ghost' is not logged in" "$(row ghost)"
# The measurement runs in a directory of hc-hive's own, and that is the only directory it pre-trusts.
eq "refresh: every session runs in hc-hive's own measurement directory" "$HIVE_DIR/usage-cwd" "$(session_dirs)"
eq "refresh: that directory is private"          700 "$(stat -c %a "$HIVE_DIR/usage-cwd")"
eq "refresh: it is pre-trusted for a named account" True "$(trusted alpha "$HIVE_DIR/usage-cwd")"
eq "refresh: it is pre-trusted for the default account" True "$(trusted default "$HIVE_DIR/usage-cwd")"
eq "refresh: an account that cannot run gets no config written" no "$([ -e "$HOME/.claude-ghost/.claude.json" ] && echo yes || echo no)"
run "$HIVE" accounts --pick
like "pick after refresh: the only account with room" '^default — prio 3' "$OUT"
eq "pick on a fresh cache measures nothing"      3 "$(sessions)"

n=$(sessions)
# Its job: one account measured on demand, in hc-hive's own directory, the others left alone.
run "$HIVE" accounts --refresh alpha
eq "refresh one account: exit 0"               0 "$RC"
has "refresh one account: says what it measures" "accounts: measuring alpha — " "$ERR"
eq "refresh one account: one session"          $((n + 1)) "$(sessions)"
eq "refresh one account: its session is killed" "$(sessions)" "$(kills)"
eq "refresh one account: in hc-hive's own measurement directory" "$HIVE_DIR/usage-cwd" "$(session_dirs)"
like "refresh one account: the table follows"  "^alpha .* 24% .* 91% .* over threshold: week\$" "$(row alpha)"
# An account accounts.conf does not list, or lists disabled,
# measured on demand, shown on a line of its own, never picked.
panel - - 33 "$WEEK_IN_3D" > "$FAKE_PANELS/delta.txt"
run "$HIVE" accounts --refresh delta
eq "refresh an account not in accounts.conf: exit 0" 0 "$RC"
eq "refresh an account not in accounts.conf: its line" \
   "delta (not in accounts.conf): week 33%, resets $WEEK_IN_3D_SHOWN; WEEK (Fable) 77%, resets Nov 01 01:00" "$(tail -1 <<<"$OUT")"
run "$HIVE" accounts --refresh gamma
eq "refresh a disabled account: exit 0"        0 "$RC"
eq "refresh a disabled account: its line" \
   "gamma (disabled in accounts.conf): session 1%; week 1%, resets $WEEK_IN_3D_SHOWN; WEEK (Fable) 77%, resets Nov 01 01:00" "$(tail -1 <<<"$OUT")"
like "refresh a disabled account: its row stays disabled" '^gamma .* gamma@example\.com +- +- +- +- +- +disabled$' "$(row gamma | head -1)"
eq "each named account is measured"            $((n + 3)) "$(sessions)"
run "$HIVE" accounts --pick
hasnt "an account measured on demand is never picked" "gamma" "$OUT"
mv "$HIVE_DIR/accounts.conf" "$T/accounts.conf.aside"
run "$HIVE" accounts --refresh delta
eq "refresh one account without accounts.conf: exit 0" 0 "$RC"
eq "refresh one account without accounts.conf: only its line" \
   "delta (not in accounts.conf): week 33%, resets $WEEK_IN_3D_SHOWN; WEEK (Fable) 77%, resets Nov 01 01:00" "$OUT"
run "$HIVE" accounts --refresh
eq "a refresh of all accounts still needs accounts.conf" 1 "$RC"
mv "$T/accounts.conf.aside" "$HIVE_DIR/accounts.conf"
: > "$FAKE_PANELS/alpha.noprompt"
HIVE_USAGE_TIMEOUT=2 run "$HIVE" accounts --refresh alpha
has "refresh one account: bounded by HIVE_USAGE_TIMEOUT" "accounts: alpha: claude did not start in 2s" "$ERR"
rm -f "$FAKE_PANELS/alpha.noprompt"
HIVE_USAGE_TIMEOUT=soon run "$HIVE" accounts --refresh
has "HIVE_USAGE_TIMEOUT that is not seconds: says so" "HIVE_USAGE_TIMEOUT='soon' is not a whole number of seconds — using 45" "$ERR"
has "HIVE_USAGE_TIMEOUT that is not seconds: the default applies" "up to 45s per step" "$ERR"
HIVE_USAGE_TIMEOUT=09 run "$HIVE" accounts --refresh
eq "HIVE_USAGE_TIMEOUT with a leading zero: measured" 0 "$RC"
has "HIVE_USAGE_TIMEOUT with a leading zero: read as decimal" "up to 9s per step" "$ERR"

printf 'something else entirely\n 5%% used\n' > "$FAKE_PANELS/beta.txt"
run "$HIVE" accounts --refresh
has "unreadable panel: reported"                 "accounts: beta: the /usage panel was not understood" "$ERR"
like "unreadable panel: the last good numbers stay, flagged" '^beta .* 100% .* UNAVAILABLE: session 100% — last measurement FAILED: the /usage panel was not understood' "$(row beta)"
eq "unreadable panel: kept as evidence"          yes "$([ -s "$HIVE_DIR/usage-panel-beta.txt" ] && echo yes || echo no)"

: > "$FAKE_PANELS/alpha.noprompt"
HIVE_USAGE_TIMEOUT=2 run "$HIVE" accounts --refresh
has "a Claude Code that never starts: bounded by the timeout" "accounts: alpha: claude did not start in 2s" "$ERR"
eq "a Claude Code that never starts: its session is killed too" "$(sessions)" "$(kills)"
rm -f "$FAKE_PANELS/alpha.noprompt"

# a credentials file with a dead token: Claude Code opens on the login selector, whose cursor is a ❯ too
typed_into_alpha() { grep -c -- '-alpha /usage$' "$FAKE_TMUX_DIR/log" || true; }
: > "$FAKE_PANELS/alpha.login"
n=$(typed_into_alpha)
run "$HIVE" accounts --refresh
like "a logged-out account is UNAVAILABLE, not a timeout" "^alpha .* UNAVAILABLE: account 'alpha' is logged out \(Claude Code opens on the login screen\)" "$(row alpha)"
eq "nothing is typed into the login selector"    "$n" "$(typed_into_alpha)"
hasnt "a logged-out account is not reported as a missing panel" "no /usage panel" "$ERR"
run "$HIVE" accounts --pick
like "a logged-out account is never picked"      '^default — ' "$OUT"
rm -f "$FAKE_PANELS/alpha.login"

# Why a measurement failed, by the refresh of one account: it says it, the table keeps it, and a
# panel the parser does not know is kept, with its path in the status.
run "$HIVE" accounts --refresh ghost
has "refresh one account that is not logged in: says why" "accounts: ghost: account 'ghost' is not logged in" "$ERR"
printf 'something else entirely\n 5%% used\n' > "$FAKE_PANELS/beta.txt"
run "$HIVE" accounts --refresh beta
has "refresh one account, unreadable panel: the status names the kept panel" "raw panel kept in $HIVE_DIR/usage-panel-beta.txt" "$(row beta)"

# sessions a SIGKILLed hc-hive left behind: no trap ran, so the next measurement sweeps them
( exit 0 ) & dead=$!; wait "$dead"
echo alpha > "$FAKE_TMUX_DIR/hive-usage-$dead-alpha.account"    # its hc-hive is gone
echo beta  > "$FAKE_TMUX_DIR/hive-usage-$$-beta.account"        # its hc-hive is alive (this script's pid)
echo alpha > "$FAKE_TMUX_DIR/hive-usage-$dead.account"          # the naming of older versions
echo alpha > "$FAKE_TMUX_DIR/hive-usage-$$.account"             # the same naming, its hc-hive alive
echo alpha > "$FAKE_TMUX_DIR/hive-usage-notes.account"          # somebody's own session: no pid, not hc-hive's
run "$HIVE" accounts --refresh
eq "a session orphaned by a dead hc-hive is swept"  1 "$(grep -c -- "^kill hive-usage-$dead-alpha\$" "$FAKE_TMUX_DIR/log")"
eq "a session of a live hc-hive is left alone"      0 "$(grep -c -- "^kill hive-usage-$$-beta\$" "$FAKE_TMUX_DIR/log")"
eq "an orphan with the old naming is swept too"  1 "$(grep -c -- "^kill hive-usage-$dead\$" "$FAKE_TMUX_DIR/log")"
eq "the old naming of a live hc-hive is left alone" 0 "$(grep -c -- "^kill hive-usage-$$\$" "$FAKE_TMUX_DIR/log")"
eq "a session that only looks alike is left alone" 0 "$(grep -c -- "^kill hive-usage-notes\$" "$FAKE_TMUX_DIR/log")"

fi # part 2
if part 3; then
# tmux matches a bare target by prefix. The session of account "ab" never comes up, and while "abc"
# is still being measured the clean-up of "ab" fires: it must not reach into the session of "abc".
world
account_home ab ab@example.com; account_home abc abc@example.com
conf <<'EOF'
account abc  prio=1
account ab   prio=2
EOF
panel 11 "$SESSION_IN_2H" 12 "$WEEK_IN_3D" > "$FAKE_PANELS/abc.txt"
: > "$FAKE_PANELS/ab.nosession"
run "$HIVE" accounts --refresh
like "an account whose name is a prefix of another: abc is measured" '^abc .* 11% .* 12% ' "$(row abc)"
like "an account whose name is a prefix of another: ab failed on its own" '^ab .* no data — measurement failed' "$(row ab)"
eq "the session of abc is killed once, when its own measurement ends" 1 "$(kills)"

# The default account on a machine where no drone ever ran in $HOME: the measurement trusts its own
# directory and leaves $HOME alone. Trust for $HOME would cover every directory under it that is
# not inside a git repository.
world
conf <<'EOF'
account default prio=1
EOF
mkdir -p "$T/dotfiles"                  # the config kept in a dotfiles checkout, ~/.claude.json a link to it
printf '{"hasCompletedOnboarding":true,"oauthAccount":{"emailAddress":"owner@example.com"}}\n' > "$T/dotfiles/claude.json"
ln -sf "$T/dotfiles/claude.json" "$HOME/.claude.json"
panel 3 "$SESSION_IN_2H" 4 "$WEEK_IN_3D" > "$FAKE_PANELS/default.txt"
run "$HIVE" accounts --refresh
eq "the default account: the measurement directory is trusted before its first measurement" True \
   "$(trusted default "$HIVE_DIR/usage-cwd")"
eq "the default account: \$HOME is not trusted by a measurement" None "$(trusted default "$(cd "$HOME" && pwd)")"
eq "the default account: a symlinked config stays a link" yes "$([ -L "$HOME/.claude.json" ] && echo yes || echo no)"
like "the default account: measured, the rest of its config kept" '^default +claude +1 +week 90% +owner@example.com +3% .* 4% ' "$(row default)"

# A default account that never finished onboarding opens on its first-run screens: nothing is typed
# into them, and its config is left as it was.
world
conf <<'EOF'
account default prio=1
account alpha   prio=2
EOF
printf '{"oauthAccount":{"emailAddress":"owner@example.com"}}\n' > "$HOME/.claude.json"
cp "$HOME/.claude.json" "$T/before.json"
panel 3 "$SESSION_IN_2H" 4 "$WEEK_IN_3D" > "$FAKE_PANELS/default.txt"
panel 5 "$SESSION_IN_2H" 6 "$WEEK_IN_3D" > "$FAKE_PANELS/alpha.txt"
run "$HIVE" accounts --refresh
like "a default account without onboarding is UNAVAILABLE" "^default .* UNAVAILABLE: account 'default' never finished onboarding" "$(row default)"
hasnt "a default account without onboarding: no session is started for it" " default " "$(cat "$FAKE_TMUX_DIR/log")"
eq "a default account without onboarding: its config is untouched" same "$(cmp -s "$HOME/.claude.json" "$T/before.json" && echo same || echo changed)"
like "a default account without onboarding: the next account is picked" '^alpha .* available <- SELECTED$' "$(row alpha)"
rm -f "$HOME/.claude.json"
run "$HIVE" accounts --refresh
like "a default account without any config is UNAVAILABLE" "^default .* UNAVAILABLE: account 'default' never finished onboarding" "$(row default)"
eq "a default account without any config: none is created" no "$([ -e "$HOME/.claude.json" ] && echo yes || echo no)"

# =============================================================================
section "selection on a stale cache — measure first, then pick"
world; three
panel 100 "$SESSION_IN_2H" 10 "$WEEK_IN_3D" > "$FAKE_PANELS/alpha.txt"
panel 10 "$SESSION_IN_2H" 10 "$WEEK_IN_3D"  > "$FAKE_PANELS/beta.txt"
panel 0 - 5 "$WEEK_IN_3D"                   > "$FAKE_PANELS/default.txt"
cache alpha:1200:5:3600:5:432000 beta:1200:5:3600:5:432000 default:1200:5:3600:5:432000
run "$HIVE" accounts --pick
eq "stale cache: all three accounts are re-measured" 3 "$(sessions)"
like "stale cache: the pick follows the new numbers, not the old ones" '^beta — prio 2, session 10%, week 10%.*passed over: alpha \(UNAVAILABLE: session 100%\)$' "$OUT"
run "$HIVE" accounts --pick
eq "the next pick finds the cache fresh"         3 "$(sessions)"

world; three
cache alpha:1200:5:3600:5:432000 beta:1200:5:3600:5:432000 default:1200:5:3600:5:432000
( "$HIVE" accounts --pick >/dev/null 2>&1 & "$HIVE" accounts --pick >/dev/null 2>&1 & wait )
eq "two picks at once on a stale cache measure once" 3 "$(sessions)"

world; three
: > "$FAKE_PANELS/alpha.noprompt"
panel 10 "$SESSION_IN_2H" 10 "$WEEK_IN_3D" > "$FAKE_PANELS/beta.txt"
panel 0 - 5 "$WEEK_IN_3D"                  > "$FAKE_PANELS/default.txt"
HIVE_USAGE_TIMEOUT=2 run "$HIVE" accounts --pick
like "an account that cannot be measured is passed over for a measured one" '^beta — prio 2, .*passed over: alpha \(no fresh usage data\)$' "$OUT"
n=$(sessions)
HIVE_USAGE_TIMEOUT=2 run "$HIVE" accounts --pick
eq "a failed measurement is not retried before max_age" "$n" "$(sessions)"

world; three
for a in alpha beta default; do : > "$FAKE_PANELS/$a.noprompt"; done
HIVE_USAGE_TIMEOUT=2 run "$HIVE" accounts --pick
like "nothing can be measured: the first by prio, blind and said so" '^alpha — BLIND — no fresh usage data: no data — measurement failed: claude did not start in 2s; prio 1$' "$OUT"

world; three
for a in alpha beta default; do : > "$FAKE_PANELS/$a.noprompt"; done
cache alpha:1200:10:3600:100:172800 beta:1200:10:3600:10:432000 default:1200:10:3600:10:432000
HIVE_USAGE_TIMEOUT=2 run "$HIVE" accounts --pick
like "a stale 'full' is still full; a stale 'available' is taken blind" '^beta — BLIND — no fresh usage data: last measured 20 min ago \(session 10%, week 10%\); prio 2; passed over: alpha \(UNAVAILABLE: week 100%\)$' "$OUT"

# When no measurement succeeds (a Claude Code update changed the panel, tmux is gone) the pick falls
# back on the stored numbers — and the table must mark the very account the pick takes.
agree() {  # agree <description> — 'hc-hive accounts --pick' and the table's SELECTED name the same account
  local picked
  run "$HIVE" accounts --pick; picked="${OUT%% *}"
  run "$HIVE" accounts
  eq "$1: the table marks the account the pick takes" "$picked" "$(grep 'SELECTED' <<<"$OUT" | awk '{print $1}')"
}
export HIVE_USAGE_TIMEOUT=2
world; three
for a in alpha beta default; do : > "$FAKE_PANELS/$a.noprompt"; done
cache alpha:1200:57:14400:98:500000 beta:1200:100:9000:11:500000 default:1200:2:14400:11:500000
run "$HIVE" accounts --pick
eq "no measurement succeeds: an account last seen over its threshold goes behind one last seen under it" \
   "default — BLIND — no fresh usage data: last measured 20 min ago (session 2%, week 11%); prio 3; passed over: alpha (over threshold: week, stale), beta (UNAVAILABLE: session 100%)" "$OUT"
agree "no measurement succeeds"

world; three
for a in alpha beta default; do : > "$FAKE_PANELS/$a.noprompt"; done
cache alpha:1200:10:14400:95:500000 beta:1200:10:14400:91:500000 default:1200:100:14400:10:500000
run "$HIVE" accounts --pick
like "no measurement succeeds, every account last seen over its threshold: the first by prio" \
     '^alpha — BLIND — no fresh usage data: last measured 20 min ago \(session 10%, week 95%\); prio 1$' "$OUT"
agree "every account last seen over its threshold"

world; three
for a in alpha beta default; do : > "$FAKE_PANELS/$a.noprompt"; done
cache beta:1200:10:14400:10:500000 default:1200:10:14400:10:500000
run "$HIVE" accounts --pick
like "no measurement succeeds: a never-measured account keeps its priority over ones last seen under their threshold" '^alpha — BLIND — no fresh usage data: no data' "$OUT"
agree "a never-measured account next to old measurements"

world; three
: > "$FAKE_PANELS/alpha.noprompt"
panel 10 "$SESSION_IN_2H" 10 "$WEEK_IN_3D" > "$FAKE_PANELS/beta.txt"
panel 0 - 5 "$WEEK_IN_3D"                  > "$FAKE_PANELS/default.txt"
cache alpha:1200:5:14400:5:500000 beta:1200:5:14400:5:500000 default:1200:5:14400:5:500000
run "$HIVE" accounts --pick
like "one account fails to measure: a fresh measurement beats its old one, whatever the prio" '^beta — prio 2, session 10%, week 10%.*passed over: alpha \(no fresh usage data\)$' "$OUT"
agree "old and fresh measurements side by side"

world; three
cache alpha:60:10:3600:95:432000 beta:60:30:3600:40:432000 default:60:0:-:0:432000
agree "fresh measurements"
export HIVE_USAGE_TIMEOUT=5

world; three
for a in alpha beta default; do : > "$FAKE_PANELS/$a.noprompt"; done
mkdir "$T/tmp"
HIVE_USAGE_TIMEOUT=30 TMPDIR="$T/tmp" setsid "$HIVE" accounts --refresh >/dev/null 2>&1 &
victim=$!
for _ in $(seq 1 50); do [ "$(sessions)" = 3 ] && break; sleep 0.1; done
kill -TERM -- "-$victim" 2>/dev/null; wait "$victim" 2>/dev/null
for _ in $(seq 1 30); do [ "$(kills)" = 3 ] && break; sleep 0.1; done
eq "a hc-hive killed mid-measurement started three sessions" 3 "$(sessions)"
eq "a hc-hive killed mid-measurement leaves no session behind" 3 "$(kills)"
eq "a hc-hive killed mid-measurement leaves no temp files"  0 "$(find "$T/tmp" -mindepth 1 | wc -l)"

fi # part 3
if part 1; then
# =============================================================================
section "week only — a /usage panel without a session limit"
world

# The rule: the first account runs to 100% of its week; then the second, to 80% of its week, hard.
weekly() { conf <<'EOF'
account alpha    prio=1  week_threshold=100
account default  prio=2  week_threshold=80  hard
EOF
}
weekly; cache alpha:60:-:-:99:172800 default:60:-:-:10:86400
run "$HIVE" accounts --pick
eq "week only: the first account is taken up to its 100%" \
   "alpha — prio 1, week 99%, under its threshold (week 100%)" "$(head -1 <<<"$OUT")"
run "$HIVE" accounts
like "week only: no session columns"             '^ACCOUNT +ENGINE +PRIO +THRESHOLD +EMAIL +WEEK +WEEK RESET +STATUS$' "$(sed -n 2p <<<"$OUT")"
like "week only: alpha available and SELECTED"   '^alpha +claude +1 +week 100% +alpha@example.com +99% +[A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} +available <- SELECTED$' "$(row alpha)"
like "week only: default with its hard 80%"      '^default +claude +2 +week 80% hard +owner@example.com +10% .* available$' "$(row default)"

weekly; cache alpha:60:-:-:100:172800 default:60:-:-:79:86400
run "$HIVE" accounts --pick
eq "week only: the first account full, the second taken under its 80%" \
   "default — prio 2, week 79%, under its threshold (week 80%); passed over: alpha (UNAVAILABLE: week 100%)" "$OUT"
run "$HIVE" accounts
like "week only: a full week is UNAVAILABLE"     '^alpha .* 100% .* UNAVAILABLE: week 100%$' "$(row alpha)"

weekly; cache alpha:60:-:-:100:172800 default:60:-:-:80:86400
run "$HIVE" accounts --pick
eq "week only, both at their limit: nothing is taken" 1 "$RC"
like "week only refusal: the full account and when its week resets" 'alpha: UNAVAILABLE: week 100% — room again [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in 2d0h\)' "$ERR"
like "week only refusal: the second at its hard 80%" 'default: over threshold: week \(hard\) — room again [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in 1d0h\)' "$ERR"
like "week only refusal: names the account that gets room first" 'First to get room: default, [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} \(in 1d0h\)\.' "$ERR"

# session_threshold has nothing to act on without a session limit
conf <<'EOF'
account alpha    prio=1  week_threshold=90  session_threshold=50
account default  prio=2  week_threshold=90
EOF
cache alpha:60:-:-:20:172800 default:60:-:-:10:86400
run "$HIVE" accounts --pick
eq "week only: a session_threshold does not block the account" \
   "alpha — prio 1, week 20%, under its threshold (week 90%, session 50%)" "$(head -1 <<<"$OUT")"

# one account still on an older Claude Code with a session limit, one without: the columns stay, '-' where there is none
conf <<'EOF'
account alpha    prio=1  week_threshold=90
account default  prio=2  week_threshold=90
EOF
cache alpha:60:24:7200:30:172800 default:60:-:-:10:86400
run "$HIVE" accounts
like "mixed: session columns kept"               '^ACCOUNT +ENGINE +PRIO +THRESHOLD +EMAIL +SESSION +SESSION RESET +WEEK +WEEK RESET +STATUS$' "$(sed -n 2p <<<"$OUT")"
like "mixed: no session limit is '-'"            '^default +claude +2 +week 90% +owner@example.com +- +- +10% ' "$(row default)"
like "mixed: the account with a session shows it" '^alpha .* 24% .*\(in 2h00m\) +30% ' "$(row alpha)"

# measured through the stand-in tmux: a week-only panel is a good measurement, not a failure
weekly
panel - - 60 "$WEEK_IN_3D" > "$FAKE_PANELS/alpha.txt"
panel - - 85 "$WEEK_IN_3D" > "$FAKE_PANELS/default.txt"
run "$HIVE" accounts --refresh
eq "week-only refresh: exit 0"                   0 "$RC"
hasnt "week-only refresh: nothing failed"        "not understood" "$ERR$OUT"
# The stand-in panels carry a "Current week (Fable)" at 77%, resetting Nov 1.
like "week-only refresh: the per-model column"  '^ACCOUNT .* WEEK RESET +WEEK \(Fable\) +STATUS$' "$(sed -n 2p <<<"$OUT")"
like "week-only refresh: alpha read"           "^alpha .* 60% +$WEEK_IN_3D_SHOWN +77%, resets Nov 01 01:00 +available <- SELECTED\$" "$(row alpha)"
like "week-only refresh: default over its hard 80%" '^default .* 85% .* over threshold: week \(hard\)$' "$(row default)"

# =============================================================================
section "per-model weekly limits — the model_weeks of the cache"
world
conf <<'EOF'
account alpha    prio=1  week_threshold=90
account beta     prio=2  week_threshold=90
account default  prio=3  week_threshold=90
EOF
# models <name> <json list> — sets the model_weeks of an entry of the cache cache() wrote
models() {
  python3 - "$HIVE_DIR/usage-cache.json" "$1" "$2" <<'PY'
import json, sys
c = json.load(open(sys.argv[1]))
c['accounts'][sys.argv[2]]['model_weeks'] = json.loads(sys.argv[3])
json.dump(c, open(sys.argv[1], 'w'))
PY
}
cache alpha:60:-:-:40:172800 beta:60:-:-:10:172800 default:60:-:-:5:172800
models alpha "[{\"name\": \"Fable\", \"pct\": 100, \"reset\": $((CACHE_NOW + RESET_SLACK + 172800)), \"reset_text\": null}, {\"name\": \"Opus 5\", \"pct\": 3, \"reset\": $((CACHE_NOW - 60)), \"reset_text\": null}]"
models beta "[{\"name\": \"Fable\", \"pct\": 12, \"reset\": $((CACHE_NOW + RESET_SLACK + 3600)), \"reset_text\": null}, {\"name\": \"\", \"pct\": 1}, \"junk\"]"
run "$HIVE" accounts
eq "a cache with model_weeks: exit 0"            0 "$RC"
run "$HIVE" accounts --pick
eq "a full model week does not move the pick: information only" "alpha" "${OUT%% —*}"
run "$HIVE" accounts
like "a column per model, by its name, in order of appearance" '^ACCOUNT +ENGINE +PRIO +THRESHOLD +EMAIL +WEEK +WEEK RESET +WEEK \(Fable\) +WEEK \(Opus 5\) +STATUS$' "$(sed -n 2p <<<"$OUT")"
like "a model week resetting with the week shows its percentage alone; one whose reset passed is 0%" '^alpha .* 40% +[A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} +100% +0% +available <- SELECTED$' "$(row alpha)"
like "a model week with a reset of its own shows it; no model, '-'; malformed items dropped" '^beta .* 10% +[A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} +12%, resets [A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} +- +available$' "$(row beta)"
like "an account without model weeks: '-' in each column" '^default .* 5% +[A-Z][a-z]{2} [0-9]{2} [0-9]{2}:[0-9]{2} +- +- +available$' "$(row default)"
conf <<'EOF'
account alpha    prio=1  week_threshold=90
account beta     prio=2  week_threshold=90  disabled
EOF
models alpha '[]'
run "$HIVE" accounts
like "no column while no enabled account has a model week" '^ACCOUNT +ENGINE +PRIO +THRESHOLD +EMAIL +WEEK +WEEK RESET +STATUS$' "$(sed -n 2p <<<"$OUT")"

fi # part 1
# =============================================================================
printf '\n%d passed, %d failed, %d skipped\n' "$PASS" "$FAIL" "$SKIP"
[ "$FAIL" = 0 ]
