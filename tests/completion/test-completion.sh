#!/usr/bin/env bash
# tests/completion/test-completion.sh [skill-dir]  (default: $HIVE_SKILL_DIR) — Tab completion for
# hive, driven the way a person uses it: a real Tab in an interactive 'zsh -f' that loaded the script
# of 'hive completion zsh' through compinit (tab.zsh, over a pseudo-terminal), and bash calling the
# function 'complete -p hive' names in the script of 'hive completion bash'. Which words each
# position offers is the table of TestCompletion (internal/cli/cli_test.go); this proves the
# generated scripts hand them to the shells.
# Drones and fronts live in a throwaway HIVE_DIR; herdr is the stand-in from tests/fake-herdr, and
# completion must not call it at all.
set -uo pipefail

HERE="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
. "$ROOT/tests/lib/env.sh"
SRC="$(hive_skill_dir "$ROOT" "${1:-}")" || exit 2
T="$(mktemp -d)"
trap 'rm -rf "$T"' EXIT

mkdir -p "$T/bin" "$T/fpath" "$T/work" "$T/hive/drones/kafka" "$T/hive/drones/kestrel" "$T/hive/fronts/ops/drones/owl"
ln -s "$SRC/hive" "$T/bin/hive"
touch "$T/work/brief-one.md"
export HOME="$T/home" HIVE_DIR="$T/hive" FAKE_HERDR_LOG="$T/herdr.log"
export PATH="$T/bin:$ROOT/tests/fake-herdr:$PATH"
mkdir -p "$HOME"
: > "$FAKE_HERDR_LOG"
hive completion zsh > "$T/fpath/_hive" && hive completion bash > "$T/hive.bash" || { echo "hive completion failed" >&2; exit 2; }
cd "$T/work" || exit 2
echo "testing: $SRC"

PASS=0; FAIL=0
ok()  { PASS=$((PASS+1)); printf '  ok    %s\n' "$1"; }
bad() { FAIL=$((FAIL+1)); printf '  FAIL  %s\n%s\n' "$1" "${2:-}" | sed '3,$s/^/        /'; }

# --- zsh -----------------------------------------------------------------------
if command -v zsh >/dev/null; then
  # zsh_tab <line> <expected line after the Tab> [<candidate listed>...] — a Tab that lists
  # candidates leaves the line as it was; one that completes a word drops the space zsh added.
  zsh_tab() {
    local line=$1 want=$2 out c; shift 2
    out=$(timeout 20 zsh -f "$HERE/tab.zsh" "$T/fpath" "$line" 2>&1)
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
else
  echo "  skip  zsh is not installed"
fi

# --- bash ----------------------------------------------------------------------
# The script cobra generates calls the helpers of the bash-completion package.
BASH_COMPLETION=""
for f in /usr/share/bash-completion/bash_completion /etc/bash_completion; do
  [ -f "$f" ] && { BASH_COMPLETION=$f; break; }
done
if [ -n "$BASH_COMPLETION" ]; then
  # bash_tab <word>... — COMPREPLY for the last word, as bash fills it on Tab, one per line. compopt
  # complains outside a real Tab; that is all it says on stderr.
  bash_tab() {
    bash --norc --noprofile -c '
      source "$1"; source "$2"; shift 2
      fn=$(complete -p hive 2>/dev/null | sed -n "s/.* -F \([^ ]*\) hive$/\1/p")
      [ -n "$fn" ] || { echo "complete -p hive: nothing registered"; exit 1; }
      COMP_WORDS=("$@"); COMP_CWORD=$(($# - 1)); COMP_LINE="$*"; COMP_POINT=${#COMP_LINE}
      "$fn" hive; printf "%s\n" "${COMPREPLY[@]}"' _ "$BASH_COMPLETION" "$T/hive.bash" "$@" 2>/dev/null | sort | tr '\n' ' '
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
  expect_bash '--dry-run --front --help --timer ' hive clean --
  expect_bash 'kafka kestrel ' hive ctx k
  expect_bash 'allow ' hive ctx kafka ''
else
  echo "  skip  bash-completion is not installed"
fi

# A machine without herdr still completes, with only hive on PATH: in a HIVE_DIR hive never used,
# which a Tab must not create, and under a HIVE_FRONT that is gone.
mkdir -p "$T/bare"
ln -s "$SRC/hive" "$T/bare/hive"
got=$(PATH="$T/bare" HIVE_DIR="$T/unused" hive __complete spa 2>"$T/bare.err"
      PATH="$T/bare" HIVE_FRONT=gone hive __complete spa 2>>"$T/bare.err")
if [ "$(grep -c '^spawn' <<<"$got")" = 2 ] && ! grep -qv '^Completion ended with directive' "$T/bare.err" && [ ! -e "$T/unused" ]; then
  ok "completion works without herdr and under a stale front, and creates nothing"
else
  bad "completion works without herdr and under a stale front, and creates nothing" "$got$(cat "$T/bare.err")"
fi

[ -s "$FAKE_HERDR_LOG" ] && bad "completion called herdr" "$(cat "$FAKE_HERDR_LOG")" || ok "completion never calls herdr"

echo "completion: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
