#!/usr/bin/env bash
# tests/completion/test-completion.sh — Tab completion for hive, driven the way a person uses it:
# a real Tab in an interactive 'zsh -f' that loaded completion/_hive through compinit (tab.zsh, over
# a pseudo-terminal), and bash calling the function 'complete -p hive' names. Also checks that the
# commands completion offers are exactly those the dispatch at the bottom of skill/hive takes.
# Drones and fronts live in a throwaway HIVE_DIR; herdr is the stand-in from tests/fake-herdr, and
# completion must not call it at all.
set -uo pipefail

HERE="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
T="$(mktemp -d)"
trap 'rm -rf "$T"' EXIT

mkdir -p "$T/bin" "$T/work" "$T/hive/drones/kafka" "$T/hive/drones/kestrel" "$T/hive/fronts/ops/drones/owl"
ln -s "$ROOT/skill/hive" "$T/bin/hive"
touch "$T/work/brief-one.md"
export HIVE_DIR="$T/hive" FAKE_HERDR_LOG="$T/herdr.log"
export PATH="$T/bin:$ROOT/tests/fake-herdr:$PATH"
unset HIVE_DRONE HIVE_FRONT HERDR_PANE_ID HIVE_ACCOUNT
: > "$FAKE_HERDR_LOG"
cd "$T/work" || exit 2

PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok    %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL  %s\n%s\n' "$1" "${2:-}" | sed '3,$s/^/        /'; }

# --- zsh -----------------------------------------------------------------------
if command -v zsh >/dev/null; then
  # zsh_tab <line> <expected line after the Tab> [<candidate listed>...] — a Tab that lists
  # candidates leaves the line as it was; one that completes a word drops the space zsh added.
  zsh_tab() {
    local line=$1 want=$2 out c; shift 2
    out=$(timeout 20 zsh -f "$HERE/tab.zsh" "$ROOT/completion" "$line" 2>&1)
    if ! grep -qxF "BUF:$want:END" <<<"$out"; then bad "zsh: '$line' + Tab -> '$want'" "$out"; return; fi
    for c in "$@"; do
      # The listing's last entry runs straight into the redrawn prompt line ('ops:coordhive send').
      grep -qE "(^|[[:space:]])$c([[:space:]]|hive|$)" <<<"$out" || { bad "zsh: '$line' + Tab lists $c" "$out"; return; }
    done
    ok "zsh: '$line' + Tab"
  }
  zsh_tab 'hive spa'              'hive spawn'
  zsh_tab 'hive kill kaf'         'hive kill kafka'
  zsh_tab 'hive task kafka bri'   'hive task kafka brief-one.md'
  zsh_tab 'hive --front ops kill ' 'hive --front ops kill owl'
  zsh_tab 'hive send '            'hive send ' coord all kafka kestrel ops:coord
  zsh_tab 'hive move kafka '      'hive move kafka ' default ops
  zsh_tab 'hive gate queue '      'hive gate queue ' set pop clear list
  zsh_tab 'hive spawn x --acc'    'hive spawn x --account'
  zsh_tab 'hive ct decision '     'hive ct decision ' new answer info list number
else
  echo "  skip  zsh is not installed"
fi

# --- bash ----------------------------------------------------------------------
# bash_tab <word>... — COMPREPLY for the last word, as bash fills it on Tab, one per line.
bash_tab() {
  bash --norc --noprofile -c '
    source "$1"; shift
    complete -p hive >/dev/null || { echo "complete -p hive: nothing registered"; exit 1; }
    COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1)); COMP_LINE="$*"; COMP_POINT=${#COMP_LINE}
    _hive; printf "%s\n" "${COMPREPLY[@]}"' _ "$ROOT/completion/hive.bash" "$@" | sort | tr '\n' ' '
}
expect_bash() {  # expect_bash "<expected, sorted, space-separated> " <word>...
  local want=$1 got; shift
  got=$(bash_tab "$@")
  if [ "$got" = "$want" ]; then ok "bash: $*"; else bad "bash: $*" "want: $want"$'\n'"got:  $got"; fi
}
expect_bash 'spawn ' hive spa
expect_bash 'kafka kestrel ' hive kill k
expect_bash 'all coord kafka kestrel ops:coord ' hive send ''
expect_bash 'owl ' hive --front ops report ''
expect_bash 'brief-one.md ' hive task kafka bri
expect_bash '--dry-run --timer ' hive clean --
expect_bash 'kafka kestrel ' hive ctx k
expect_bash 'allow ' hive ctx kafka ''
expect_bash '800k off ' hive ctx kafka allow ''

# --- the command list and the dispatch -----------------------------------------
# The labels of the last top-level 'case "${1:-}" in' in skill/hive, internal (_*) ones left out.
dispatch=$(awk '/^case "\$\{1:-\}" in$/ { n++; delete seen; inside=1; next }
                inside && /^esac/ { inside=0; next }
                inside && match($0, /^  [a-z][a-z-]*\)/) { seen[n, substr($0, 3, RLENGTH - 3)]=1 }
                END { for (k in seen) { split(k, p, SUBSEP); if (p[1] == n) print p[2] } }' \
           "$ROOT/skill/hive" | sort)
offered=$(hive _complete 1 hive '' | tail -n +2 | cut -f1 | sort)
if [ -n "$dispatch" ] && [ "$dispatch" = "$offered" ]; then
  ok "completion offers exactly the commands the dispatch takes"
else
  bad "completion offers exactly the commands the dispatch takes" \
      "$(diff <(echo "$dispatch") <(echo "$offered") | sed 's/^</dispatch only:/; s/^>/completion only:/')"
fi

# A machine without herdr still completes, with only hive and the basic tools on PATH: in a HIVE_DIR
# hive never used, which a Tab must not create, and under a HIVE_FRONT that is gone.
mkdir -p "$T/bare"
for t in bash readlink dirname basename cat awk sort cut tail; do ln -s "$(command -v "$t")" "$T/bare/$t"; done
ln -s "$ROOT/skill/hive" "$T/bare/hive"
got=$(PATH="$T/bare" HIVE_DIR="$T/unused" hive _complete 1 hive spa 2>"$T/bare.err"
      PATH="$T/bare" HIVE_FRONT=gone hive _complete 1 hive spa 2>>"$T/bare.err")
if [ "$(grep -c '^spawn' <<<"$got")" = 2 ] && [ ! -s "$T/bare.err" ] && [ ! -e "$T/unused" ]; then
  ok "completion works without herdr and under a stale front, and creates nothing"
else
  bad "completion works without herdr and under a stale front, and creates nothing" "$got$(cat "$T/bare.err")"
fi

[ -s "$FAKE_HERDR_LOG" ] && bad "completion called herdr" "$(cat "$FAKE_HERDR_LOG")" || ok "completion never calls herdr"

echo "completion: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
