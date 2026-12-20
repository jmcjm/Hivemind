#!/usr/bin/env bash
# tests/site/parity.sh — does a site's configuration still make hive say what it said when recorded?
#
# A site configures hive (other boundary keywords, more tools taken from drones, a longer brief
# footer, its own creed, coordinator settings of its own) through hive.conf keys, $HIVE_DIR/text/*.md
# and coord-settings.local.json. This runs hive through one session under that configuration and
# diffs what drones and the coordinator would be given against a recording of the same session:
#
#   - every brief of <cases>/briefs/ sent with 'hive task' to one drone: the output and exit code of
#     the command, and the drone's brief.md afterwards (a refused brief leaves the one before);
#   - the launch of that drone ('hive spawn'): every herdr call, each argument whole, among them the
#     command line Claude Code is started with;
#   - 'hive gate enter' until the gate is full, then 'hive gate status' (the capacity);
#   - 'hive coord-start' (dry run, then for real with a stand-in claude): the command line, and the
#     settings file it names, as JSON with sorted keys (the path differs by design and is masked;
#     members appended by a deep merge come last, and Claude Code does not read the order);
#   - the coordinator's SessionStart hook after a compaction: the creed and the board.
#
# Usage: tests/site/parity.sh --go <dir> --site <dir> --cases <dir> --expected <dir> [--keep <dir>]
#   --go        a stage of 'hive install --stage <dir>'
#   --site      files laid into HIVE_DIR (hive.conf, text/, coord-settings.local.json, clickup/...)
#   --cases     rules/ (the boundary blocks) and briefs/*.md
#   --expected  the recording to compare with; to make one, run with --keep and copy what it wrote
#   --keep      also copy this run's recording there
# Exit 0 when the recording is the expected one, 1 with the diff when it differs, 2 on bad arguments.
set -uo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../.." && pwd)"
. "$ROOT/tests/lib/env.sh"

GO_SKILL="" SITE="" CASES="" EXPECTED="" KEEP=""
while [ $# -gt 0 ]; do
  case "$1" in
    --go) GO_SKILL="$2"; shift 2 ;;
    --site) SITE="$2"; shift 2 ;;
    --cases) CASES="$2"; shift 2 ;;
    --expected) EXPECTED="$2"; shift 2 ;;
    --keep) KEEP="$2"; shift 2 ;;
    *) echo "usage: tests/site/parity.sh --go <dir> --site <dir> --cases <dir> --expected <dir> [--keep <dir>]" >&2; exit 2 ;;
  esac
done
for v in GO_SKILL SITE CASES EXPECTED; do
  [ -n "${!v}" ] || { echo "parity: --$(tr 'A-Z_' 'a-z\n' <<<"$v" | head -1) is required" >&2; exit 2; }
done
GO_SKILL="$(hive_skill_dir "$ROOT" "$GO_SKILL")" || exit 2
SITE="$(readlink -f "$SITE")" && CASES="$(readlink -f "$CASES")" && EXPECTED="$(readlink -f "$EXPECTED")" || exit 2
[ -d "$CASES/briefs" ] && [ -d "$CASES/rules" ] || { echo "parity: $CASES needs briefs/ and rules/" >&2; exit 2; }
[ -d "$EXPECTED" ] || { echo "parity: no recording in $EXPECTED" >&2; exit 2; }

umask 022
W="$(mktemp -d)"
trap 'rm -rf "$W"' EXIT

# record <side> <skill-dir> — one session against that hive, into $W/<side>/out.
record() {
  local side="$1" skill="$2"
  local T="$W/$side"
  local OUT="$T/out"
  mkdir -p "$OUT" "$T/home/work" "$T/hive"
  (
    export HOME="$T/home" HIVE_DIR="$T/hive" FAKE_HERDR_LOG="$T/herdr.log"
    export HIVE_COORD_DIR="$T/coord" HIVE_CLEAN_WORKTREES="$T/worktrees"
    export HIVE_WATCH_COALESCE=0 HIVE_DISK_WARN_PCT=100 HIVE_SPAWN_RETRY_SLEEP=0
    export PATH="$ROOT/tests/fake-herdr:$PATH"
    cp -a "$SITE/." "$HIVE_DIR/"
    rm -rf "$HIVE_DIR/rules"; cp -a "$CASES/rules" "$HIVE_DIR/rules"
    mkdir -p "$HIVE_COORD_DIR"; printf '# coordinator\n' > "$HIVE_COORD_DIR/CLAUDE.md"
    : > "$FAKE_HERDR_LOG"
    echo "w1:p1" > "$HIVE_DIR/coord.pane"
    cd "$T" || exit 2
    local hive="$skill/hive"

    mask() {
      sed -E \
        -e "s#$skill#<SKILL>#g" \
        -e "s#$T#<T>#g" \
        -e 's#[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}#<UUID>#g' \
        -e 's#[0-9]{4}-[0-9]{2}-[0-9]{2}[ T][0-9]{2}:[0-9]{2}(:[0-9]{2}(\.[0-9]+)?([+-][0-9]{2}:[0-9]{2}|Z)?)?#<TIME>#g' \
        -e 's#\b[0-9]{19}-#<NS>-#g' \
        -e 's#(<T>/hive/(fronts/[a-z0-9_-]+/)?tmp/[A-Za-z0-9_.-]+)\.[A-Za-z0-9]{6}\b#\1.<RAND>#g'
    }
    n=0
    step() {  # step <name> <command...> — stdout, stderr and exit code of one command, masked
      local name="$1"; shift
      n=$((n + 1))
      "$@" > "$T/.stdout" 2> "$T/.stderr" < /dev/null
      local rc=$?
      { printf -- '--- stdout\n'; cat "$T/.stdout"
        printf -- '--- stderr\n'; cat "$T/.stderr"
        printf -- '--- exit %s\n' "$rc"
      } | mask > "$(printf '%s/%02d-%s.txt' "$OUT" "$n" "$name")"
    }

    step spawn "$hive" spawn kafka --cwd "$T/home/work"
    mask < "$FAKE_HERDR_LOG.jsonl" > "$OUT/spawn-herdr-calls.jsonl"
    : > "$FAKE_HERDR_LOG.jsonl"

    local b base
    for b in "$CASES"/briefs/*.md; do
      base="$(basename "$b" .md)"
      # The stand-in reports the drone working once its log holds a prompt: each task starts idle.
      : > "$FAKE_HERDR_LOG"
      step "task-$base" env FAKE_STATUS_AFTER_PROMPT=working "$hive" task kafka "$b"
      if [ -f "$HIVE_DIR/drones/kafka/brief.md" ]; then
        mask < "$HIVE_DIR/drones/kafka/brief.md"
      else
        echo "(no brief)"
      fi > "$OUT/$(printf '%02d' "$n")-task-$base.brief.md"
    done

    local i
    for i in 1 2 3 4 5 6 7; do
      step "gate-enter-$i" env HIVE_DRONE="g$i" "$hive" gate enter "suite $i"
    done
    step gate-status "$hive" gate status

    # coord-start for real, with a stand-in claude on PATH that records where it runs, its command
    # line and the settings file that names, as JSON with sorted keys. The settings file is the
    # shipped one merged with coord-settings.local.json into HIVE_DIR: its path is masked and its
    # content compared.
    mkdir -p "$T/bin"
    cat > "$T/bin/claude" <<'CLAUDE'
#!/usr/bin/env bash
printf 'claude ran in %s\n' "$PWD"
printf 'HIVE_FRONT=%s\n' "${HIVE_FRONT-<unset>}"
printf 'arg: %s\n' "$@"
prev=""
for a in "$@"; do
  if [ "$prev" = --settings ]; then
    python3 -c 'import json,sys; print(json.dumps(json.load(open(sys.argv[1], encoding="utf-8")), indent=1, sort_keys=True, ensure_ascii=False))' "$a" > "$CLAUDE_SETTINGS_OUT"
  fi
  prev="$a"
done
CLAUDE
    chmod +x "$T/bin/claude"
    step coord-start-dry-run env HERDR_PANE_ID=w1:p1 "$hive" coord-start --dry-run
    step coord-start env PATH="$T/bin:$PATH" CLAUDE_SETTINGS_OUT="$T/settings.json" HERDR_PANE_ID=w1:p1 "$hive" coord-start -- --continue
    mask < "$T/settings.json" > "$OUT/coord-settings.json"
    sed -i -E 's#(--settings |^arg: )<T>/hive/coord-settings\.merged\.json$#\1<SETTINGS>#; s#(--settings )<T>/hive/coord-settings\.merged\.json#\1<SETTINGS>#' \
      "$OUT"/*-coord-start*.txt

    mkdir -p "$T/claude"; printf 'owner\n' > "$T/claude/CLAUDE.md"
    echo '{"session_id":"S1","source":"compact"}' \
      | CLAUDE_CONFIG_DIR="$T/claude" HERDR_PANE_ID=w1:p1 FAKE_SESSION_ID=S1 "$skill/coord-creed-inject.sh" \
      2>&1 | mask > "$OUT/creed-inject.txt"
  )
}

record go "$GO_SKILL"

if [ -n "$KEEP" ]; then
  mkdir -p "$KEEP" && rm -rf "$KEEP/go" && cp -a "$W/go/out" "$KEEP/go"
fi
if diff -r -u "$EXPECTED" "$W/go/out" > "$W/diff"; then
  echo "parity: $(ls "$W/go/out" | wc -l) recordings match (expected $EXPECTED, hive $GO_SKILL)"
  exit 0
fi
sed -e "s#$W/##g" "$W/diff"
echo "parity: the recordings differ"
exit 1
