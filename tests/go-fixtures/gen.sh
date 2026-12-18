#!/usr/bin/env bash
# tests/go-fixtures/gen.sh — writes the bash-made fixtures the Go unit tests compare against:
# letters written by the bash 'hive send', the bash inbox listing and watcher classification of
# them (hand-broken letters included), and meta.json as the bash spawn and meta_set wrote it.
# The Go side must read these exactly as bash did and write the same bytes for the same content,
# so a letter or meta.json crosses between the two implementations unchanged (plan, Review Focus 2).
#
# Usage: tests/go-fixtures/gen.sh   (rewrites internal/mail/testdata/bash and internal/drone/testdata)
# Needs bash, python3 and jq, as the bash hive does; drives skill/hive of this checkout.
set -euo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../.." && pwd)"
HIVE="$ROOT/skill/hive"
MAIL_OUT="$ROOT/internal/mail/testdata/bash"
META_OUT="$ROOT/internal/drone/testdata"

T="$(mktemp -d)"
trap 'rm -rf "$T"' EXIT
export LC_ALL=C.UTF-8 TZ=UTC HOME="$T/home" HIVE_DIR="$T/hive" FAKE_HERDR_LOG="$T/herdr.log"
export PATH="$ROOT/tests/fake-herdr:$PATH"
unset HIVE_FRONT HIVE_DRONE HERDR_PANE_ID KIND HIVE_WATCH_ALL
mkdir -p "$HOME" "$HIVE_DIR"
# A coordinator that registered long ago and has no watcher, so every send to coord would alert:
# a remote coordinator instead keeps the sends quiet (the ssh stand-in fails, the letter stays).
echo coordhost > "$HIVE_DIR/coord.remote"
BOX="$HIVE_DIR/mail/coord"

n=0
send() {  # send <from> <kind> <subject> <body>
  n=$((n + 1))
  HIVE_DRONE="$1" KIND="$2" "$HIVE" send coord "$3" --body "$4" > /dev/null
  local f; f=$(ls -t "$BOX"/*-"$1".json | head -1)
  mv "$f" "$BOX/$(printf '%02d' "$n")-$1.json"
}

send kafka msg   "plain subject" "plain body"
send kafka done  "finished a turn (report: DONE)" "Zażółć gęślą jaźń — ✓ 😀 𝄞"
send sql decision $'tab\there esc\e[1m cr\r del\x7f soh\x01' $'line one\tTAB\nline two\x1b[0m\x7f'
send web  msg    'quotes " and \ and </script> and '"'"'single'"'" $'sep\u2028arator \u00a0nbsp'
send kafka done  "finished a turn (report: no report)" ""
send kafka done  "finished a turn (report: no reporting at all)" "word boundary: loud"
send kafka done  "finished a turn (report: no report_x)" "underscore is a word character: loud"
send ops  msg    "  spaced subject  " $'\n\n  leading blank lines\r\nCRLF line\vVT\fFF\x1c FS\u0085NEL\n\n  trailing  \n\n'
send ops  sweep  "empty body" ""
send "front:coord@host" msg "sender with colon and at" "x"

# Letters bash did not write: what a hand, a full disk or another format leaves behind.
printf '{"ts":"2026-01-02 03:04:05","from":"cut"' > "$BOX/50-truncated.json"
printf '["not","an","object"]' > "$BOX/51-array.json"
printf '{"ts":"2026-01-02 03:04:05","from":"latin\xe9","subject":"not utf-8"}' > "$BOX/52-latin1.json"
printf '\xef\xbb\xbf{"from":"bom","subject":"byte order mark"}' > "$BOX/53-bom.json"
printf '{}' > "$BOX/54-empty-object.json"
printf '{"ts":null,"from":null,"kind":"done","subject":null,"body":null}' > "$BOX/55-nulls.json"
printf '{"ts":20260102,"from":7,"kind":1,"subject":12.50,"body":0}' > "$BOX/56-other-types.json"
printf '{"from":"dup","from":"dup-last","kind":"decision","subject":"duplicate names","subject":"last wins"}' > "$BOX/57-duplicates.json"
printf '{"from":"esc","subject":"\\u017c\\ud83d\\ude00\\u0007\\u001b","body":"a\\/b"}' > "$BOX/58-escapes.json"
printf '' > "$BOX/60-zero-bytes.json"
printf '  \n{"from":"ws","kind":"msg","subject":"surrounding whitespace"}\n\n' > "$BOX/61-whitespace.json"

rm -rf "$MAIL_OUT"; mkdir -p "$MAIL_OUT/letters"
cp -p "$BOX"/*.json "$MAIL_OUT/letters/"

# The inbox listing, without consuming: the path of an unreadable letter is the mailbox's own.
"$HIVE" inbox --keep | sed "s#$BOX#<BOX>#g" > "$MAIL_OUT/inbox.txt"

# The watcher's classification: mail_scan of skill/hive, run on its own.
scan_py="$T/mail_scan.py"
sed -n '/^mail_scan() {/,/^}/p' "$HIVE" | sed -n "/<<'PY'/,/^PY\$/p" | sed '1d;$d' > "$scan_py"
[ -s "$scan_py" ] || { echo "mail_scan not found in $HIVE" >&2; exit 1; }
MAIL_KIND_LABELS='{"decision":"DECISION","done":"finished"}' python3 "$scan_py" "$BOX"/*.json \
  | sed "s#$BOX#<BOX>#g" > "$MAIL_OUT/scan.txt"
MAIL_KIND_LABELS='{"decision":"DECISION","done":"finished"}' HIVE_WATCH_ALL=1 python3 "$scan_py" "$BOX"/*.json \
  | sed "s#$BOX#<BOX>#g" > "$MAIL_OUT/scan-all.txt"

# meta.json: as spawn wrote it (the Python of skill/hive), then after meta_set (its jq program).
rm -rf "$META_OUT"; mkdir -p "$META_OUT"
spawn_py="$T/spawn_meta.py"
sed -n '/^cmd_spawn() {/,/^}/p' "$HIVE" | sed -n "/python3 - \"\$dir\" \"\$name\"/,/^PY\$/p" | sed '1d;$d' > "$spawn_py"
[ -s "$spawn_py" ] || { echo "the meta writer of spawn not found in $HIVE" >&2; exit 1; }
mkdir -p "$T/d1" "$T/d2"
python3 "$spawn_py" "$T/d1" kafka w1 w1:p2 5e55e55e-0000-4000-8000-000000000001 "/home/jmc/Projekty/zażółć" work t3 "$HIVE_DIR/tmp/kafka.Ab12Cd"
python3 "$spawn_py" "$T/d2" sql w9 w9:p1 5e55e55e-0000-4000-8000-000000000002 $'/tmp/odd "dir"\twith\\esc' "" "" "$HIVE_DIR/tmp/sql.Xy34Zw"
sed "s#$HIVE_DIR#/hive#g" "$T/d1/meta.json" > "$META_OUT/spawn-tab.json"
sed "s#$HIVE_DIR#/hive#g" "$T/d2/meta.json" > "$META_OUT/spawn-workspace.json"

meta_set() {  # meta_set <in> <out> <key> <value>... — the jq program of skill/hive's meta_set
  local in="$1" out="$2"; shift 2
  jq --args '. + ([$ARGS.positional as $a | range(0; $a | length; 2) | {($a[.]): $a[. + 1]}] | add // {})' "$@" \
    < "$in" > "$out"
}
grep -qF "jq --args '. + ([\$ARGS.positional as \$a | range(0; \$a | length; 2) | {(\$a[.]): \$a[. + 1]}] | add // {})'" "$HIVE" \
  || { echo "meta_set in $HIVE no longer uses the jq program this script copies" >&2; exit 1; }

# A meta from a newer hive or a plugin: unknown keys of every type, which every rewrite keeps.
printf '{"name":"kafka","pane_id":"w1:p2","plugin_x":{"nested":[1,2.50,"é",null,true]},"adopted":true,"weird":"\\u0001\\u007f\xc5\xbc","empty":{},"list":[],"n":-0.0,"big":123456789012345678901}' > "$META_OUT/unknown.json"

meta_set "$META_OUT/spawn-tab.json" "$META_OUT/set-tab.json" clickup_task 86abc modules "api,web" impact ""
meta_set "$META_OUT/set-tab.json" "$META_OUT/set-tab-again.json" modules "" ctx_limit 600000 name "kafka — ✓"
meta_set "$META_OUT/unknown.json" "$META_OUT/set-unknown.json" pane_id w2:p1 note $'tab\tnl\nesc\x1b del\x7f'
printf '%s\0' clickup_task 86abc modules "api,web" impact "" > "$META_OUT/set-tab.args"
printf '%s\0' modules "" ctx_limit 600000 name "kafka — ✓" > "$META_OUT/set-tab-again.args"
printf '%s\0' pane_id w2:p1 note $'tab\tnl\nesc\x1b del\x7f' > "$META_OUT/set-unknown.args"

echo "fixtures written: $MAIL_OUT, $META_OUT"
