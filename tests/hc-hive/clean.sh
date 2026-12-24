# tests/hc-hive/clean.sh — section 22 of test-hc-hive.sh (sourced): retention (hc-hive clean). The core
# dates the end of a terminal itself, so the days are not waited out: they are set to 0.
echo "=== 22. clean: finished drones shrink to their reports, and nothing else is touched"
ctask() { # ctask <drone> <shell command> [task options]
  local n=$1; printf '# Brief %s\nRules: sandbox\n## Task\nFAKE-RUN: %s\n' "$n" "$2" >"$SB/work/$n.md"; shift 2
  sb hc-hive "${FRONT[@]}" task "$n" "$SB/work/$n.md" "$@"
}
report() { echo "printf 'STATUS: DONE\\n' > $1/drones/$2/report.md; echo x > \"\$TMPDIR/scratch\""; }
D=$H/drones W=$H/fronts/web FRONT=()
check "a coordinator comes up" coord_up
for d in cdone clive cmail crepo; do check "task $d, which reports" ctask "$d" "$(report "$H" "$d")"; done
check "task cnone, which does not" ctask cnone 'echo x > "$TMPDIR/scratch"'
check "a second front's coordinator" sb hc-hive --front web coord-start
check "  is up" wait_for 60 idle hive-coord-web
FRONT=(--front web)
check "task cweb in it, which reports" ctask cweb "$(report "$W" cweb)"
for d in cdone clive cmail crepo; do check "$d has reported, and the coordinator has answered" eval "wait_for 90 acked $d && wait_for 60 idle $d && wait_for 60 mailbox_empty $d"; done
check "cweb too" eval 'wait_for 90 acked_in "$W" cweb && wait_for 60 idle cweb && wait_for 60 mailbox_empty_in "$W" cweb'
check "cnone is idle" wait_for 60 idle cnone
check "a drone's temporary files are its own, on disk" test -s "$H/tmp/cdone/scratch" -a "$(envof cdone CLAUDE_CODE_TMPDIR)" = "$H/tmp/cdone"

g() { git -c user.name=t -c user.email=t@example.invalid -c init.defaultBranch=main -c protocol.file.allow=always "$@" >/dev/null 2>&1; }
one() { g -C "$1" commit --allow-empty -m "on no remote"; }
O=$SB/origin R=$D/crepo
g init --bare "$O"; g clone "$O" "$SB/repo"; g -C "$SB/repo" commit --allow-empty -m one; g -C "$SB/repo" push -u origin HEAD
mkdir "$SB/trees"
for w in cdone-a cdone-dirty cdone-ahead clive-a cnone-a; do g -C "$SB/repo" worktree add "$SB/trees/$w"; done
echo new >"$SB/trees/cdone-dirty/new"; one "$SB/trees/cdone-ahead"
g -C "$SB/repo" worktree add "$D/cdone/wt"
for d in cdone clive cmail cnone; do mkdir -p "$D/$d/work/cache"; echo big >"$D/$d/work/cache/f"; done
chmod 500 "$D/cdone/work/cache"
echo old >"$D/cdone/report.20260101-000000.md"; echo more >"$D/cdone/findings.md"; echo jar >"$D/cdone/out.jar"

# What must stay: each kind in an entry of its own in crepo's directory.
KEEP="nowhere untracked detached tagged stashed bare submodule linked unreadable holder rebasing"
for k in untracked detached tagged stashed holder rebasing pushed; do g clone "$O" "$R/$k"; done
g init "$R/nowhere"; one "$R/nowhere"
echo x >"$R/untracked/new"
g -C "$R/detached" checkout --detach; one "$R/detached"; g -C "$R/detached" checkout -b x origin/main; g -C "$R/detached" checkout --detach HEAD@{1}
one "$R/tagged"; g -C "$R/tagged" tag t; g -C "$R/tagged" reset --hard origin/main
echo x >"$R/stashed/f"; g -C "$R/stashed" add f; g -C "$R/stashed" stash
# Paused on a pushed commit, with the only copy of a change set aside by --autostash.
echo 1 >"$SB/repo/f"; g -C "$SB/repo" add f; g -C "$SB/repo" commit -m two; g -C "$SB/repo" push; g -C "$R/rebasing" pull
echo 2 >"$R/rebasing/f"; GIT_SEQUENCE_EDITOR='sed -i 1ibreak' g -C "$R/rebasing" rebase -i --autostash HEAD~1
check "a rebase is paused, and nothing shows" test -s "$R/rebasing/.git/rebase-merge/autostash" -a -z "$(git -C "$R/rebasing" status --porcelain)"
g clone --bare "$O" "$R/bare"
g clone "$O" "$SB/super"; g -C "$SB/super" submodule add "$O" sub; g -C "$SB/super" commit -m sub; g -C "$SB/super" push origin HEAD:super
g clone -b super --recurse-submodules "$O" "$R/submodule"
g -C "$R/submodule/sub" checkout -b mine; one "$R/submodule/sub"; g -C "$R/submodule/sub" checkout --detach origin/main
g -C "$SB/repo" worktree add --detach "$R/linked"; one "$R/linked"
mkdir "$R/unreadable"; g clone "$O" "$R/unreadable/r"; chmod 0 "$R/unreadable"
g -C "$R/holder" worktree add "$SB/held" # a worktree elsewhere, which needs its repository
mkdir "$H/tmp/crepo/scratchpad"; cp -r "$R/nowhere" "$H/tmp/crepo/scratchpad/r"
for d in cdone cmail crepo cnone; do check "hc kill $d" sb hc kill "$d"; done
check "hc kill cweb" sb hc kill cweb

# as <drone> <record>: a finished drone like cdone, with these changes in its record.
as() {
  mkdir -p "$D/$1"; cp "$D/cdone/"*.md "$D/$1/"
  python3 -I -c 'import json,sys; d=json.load(open(sys.argv[1])); d.update(json.loads(sys.argv[3]), name=sys.argv[2].split("/")[-2]); json.dump(d, open(sys.argv[2],"w"))' \
    "$D/cdone/meta.json" "$D/$1/meta.json" "$2"
}
as cfar '{"machine": "box", "machine_id": "b0", "terminal": "box/t1"}'; as ccore '{"core_id": "c0"}'
for d in cfar ccore; do echo jar >"$D/$d/out.jar"; mkdir "$H/tmp/$d"; done
as cself '{}'; g init "$D/cself"; echo x >"$D/cself/a.go"
as cused '{}'; g clone "$O" "$D/cused/repo"; sb_trust "$D/cused/repo"
FRONT=()
check "a live drone works in the clone of a finished one" ctask cheir "$(report "$H" cheir)" --cwd "$D/cused/repo"
check "  and is idle" eval 'wait_for 90 acked cheir && wait_for 60 idle cheir && wait_for 60 mailbox_empty cheir && wait_for 60 idle hive-coord'
check "a letter that cmail will not read" sb hc-hive send cmail 'unread' --body x
mkdir "$H/tmp/gone"; touch -d '9 days ago' "$H/tmp/gone"
mkdir "$H/mail/gone"; touch -d '9 days ago' "$H/mail/gone"

tree() { (cd "$H" && find drones fronts/web/drones mail fronts/web/mail tmp ! -name '.reminded' ! -name '.ear*' ! -name '.stuck' -printf '%p %s\n' | sort); }
before=$(tree)
check "clean says what it would remove" eval 'sb hc-hive clean >"$SB/clean.txt" && grep -q "would remove .*$H/tmp/gone" "$SB/clean.txt"'
check "  nothing of a drone that ended today" eval '! grep -q "cdone/work" "$SB/clean.txt"'
check "  and removes nothing" test "$(tree)" = "$before"
echo "HIVE_CLEAN_TMP_DAYS=999999" >"$H/hive.conf"
check "a huge number of days is no small one" eval 'sb hc-hive clean >"$SB/clean.txt" && ! grep -q "cdone" "$SB/clean.txt"'
printf 'HIVE_CLEAN_TMP_DAYS=0\nHIVE_CLEAN_REPORT_DAYS=60d\n' >"$H/hive.conf"
check "with a setting that is no number the timer only lists" eval 'sb hc-hive clean --timer >"$SB/clean.txt" 2>&1 && grep -q "is not a number of days" "$SB/clean.txt" && [ "$(tree)" = "$before" ]'
printf 'HIVE_CLEAN_TMP_DAYS=0\nHIVE_CLEAN_WORKTREES=%s\nHIVE_CLEAN_TIMER=dry-run\n' "$SB/trees" >"$H/hive.conf"
check "the timer only lists with HIVE_CLEAN_TIMER=dry-run" eval 'sb hc-hive clean --timer >"$SB/clean.txt" && grep -q "would remove .*cdone/work" "$SB/clean.txt" && [ "$(tree)" = "$before" ]'
sed -i 's/dry-run/on/' "$H/hive.conf"
check "the timer's run" eval 'sb hc-hive clean --timer >"$SB/clean.txt"'
left() { (cd "$1" && ls | tr '\n' ' '); }
check "a finished drone keeps its reports, texts and record" test "$(left "$D/cdone")" = "brief.md findings.md meta.json prompt.md report.20260101-000000.md report.md "
check "  its temporary files are gone, and those of no drone" test ! -e "$H/tmp/cdone" -a ! -e "$H/tmp/gone" -a ! -e "$H/mail/gone"
check "  the worktree in its directory is off the repository's list" eval '! git -C "$SB/repo" worktree list | grep -q "$D/cdone/wt"'
check "  its clean worktree elsewhere is gone, those with a new file or commit are not" test ! -e "$SB/trees/cdone-a" -a -e "$SB/trees/cdone-dirty/new" -a -e "$SB/trees/cdone-ahead"
check "the other front's is cleaned too" test ! -e "$H/tmp/cweb" -a -s "$W/drones/cweb/report.md"
for k in $KEEP; do check "git work stays: $k" eval 'test -e "$R/$k" && grep -q "kept $R/$k " "$SB/clean.txt"'; done
check "  in temporary files too" test -d "$H/tmp/crepo/scratchpad/r/.git"
check "  a clone that is pushed goes" test ! -e "$R/pushed"
check "a drone's directory that is a repository stays whole" test -s "$D/cself/a.go" -a -d "$D/cself/.git"
check "the clone a live drone works in stays" test -d "$D/cused/repo/.git"
check "a live drone keeps all" test -s "$D/clive/work/cache/f" -a -s "$H/tmp/clive/scratch" -a -d "$SB/trees/clive-a"
check "  so does one without a report" test -s "$D/cnone/work/cache/f" -a -s "$H/tmp/cnone/scratch" -a -d "$SB/trees/cnone-a"
check "  one on another machine" test -s "$D/cfar/out.jar" -a -d "$H/tmp/cfar"
check "  and one of another core" test -s "$D/ccore/out.jar" -a -d "$H/tmp/ccore"
check "the coordinator is told of the git work that was kept" wait_for 60 test "$(letter_in clean msg cdone-dirty):$(letter_in clean msg crepo/nowhere)" = 1:1
check "  once" eval 'sb hc-hive clean --timer >/dev/null && [ "$(letter_in clean msg cdone-dirty)" = 1 ]'
chmod 700 "$R/unreadable"
check "revive brings cdone back in its conversation" sb hc-hive revive cdone
check "  with a directory for its temporary files" eval 'wait_for 60 back cdone && test -d "$H/tmp/cdone"'
check "hc kill cdone" sb hc kill cdone

mkdir -p "$SB/outside" "$D/cmail/mnt/in"; echo x >"$SB/outside/f"
check "what is mounted in a drone's directory stays" eval 'sb unshare -rm sh -c "mount --bind $SB/outside $D/cmail/mnt/in && hc-hive clean --apply" >"$SB/clean.txt"; test -s "$SB/outside/f" && grep -q "something is mounted at" "$SB/clean.txt"'
# cbefore comes first, and git takes its time there.
mkdir -p "$SB/slow" "$D/cdone/work"; echo x >"$D/cdone/work/f"; as cbefore '{"terminal": "t999"}'; g clone "$O" "$D/cbefore/repo"
printf '#!/bin/sh\ntouch %s/slow/at; while [ ! -e %s/slow/go ]; do sleep 0.1; done; exec /usr/bin/git "$@"\n' "$SB" "$SB" >"$SB/slow/git"; chmod +x "$SB/slow/git"
sb env PATH="$SB/slow:$SB/bin:/usr/bin:/bin" hc-hive clean --apply >"$SB/clean.txt" 2>&1 & slow=$!
check "while clean is held up at an earlier drone" wait_for 30 test -e "$SB/slow/at"
check "  cdone is revived" sb hc-hive revive cdone
touch "$SB/slow/go"; wait $slow
check "  and keeps its files" test -s "$D/cdone/work/f" -a -d "$H/tmp/cdone"
check "hc kill cdone again" sb hc kill cdone

echo "HIVE_CLEAN_REPORT_DAYS=0" >>"$H/hive.conf"
exec 9>>"$D/cdone/.task.lock"; flock 9
check "a drone that a task or revive has in hand is left alone" eval 'sb hc-hive clean --apply 9>&- >"$SB/clean.txt"; grep -q "cdone is left alone: a task or revive" "$SB/clean.txt" && test -s "$D/cdone/report.md"'
exec 9>&-
check "clean --apply after HIVE_CLEAN_REPORT_DAYS" sb hc-hive clean --apply
A=$(echo "$H"/archive/cdone-*)
check "moves the drone to the archive with every report" test "$(left "$A")" = "brief.md findings.md meta.json prompt.md report.20260101-000000.md report.md " -a ! -e "$D/cdone"
check "  and removes its mailbox" test -d "$H/mail/cnone" -a ! -e "$H/mail/cdone"
check "  in the other front's own archive" test -s "$(echo "$W"/archive/cweb-*)/report.md"
check "a drone with an unread letter stays, and so does the letter" eval 'test -s "$D/cmail/report.md" && grep -q unread "$H/mail/cmail/"*.json'
check "the live one and the one without a report stay" test -s "$D/clive/report.md" -a -s "$D/cnone/work/cache/f" -a -d "$H/mail/clive"
check "the coordinators' mailboxes stay" test -d "$H/mail/coord" -a -d "$W/mail/coord"
check "a second clean leaves the archive as it is" eval 'sb hc-hive clean --apply >/dev/null && test -s "$A/report.md"'

check "hc server stop" sb hc server stop
before=$(tree)
check "without a core nobody can tell who lives: clean does nothing" \
  eval 'sb hc-hive clean --apply >"$SB/clean.txt" && grep -q "nothing done" "$SB/clean.txt" && [ "$(tree)" = "$before" ]'
: >"$H/hive.conf"
