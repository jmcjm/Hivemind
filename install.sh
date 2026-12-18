#!/usr/bin/env bash
# install.sh — installs hivemind (a swarm of Claude Code agents in herdr) on this machine.
# Idempotent: safe to run repeatedly. Never overwrites anything without a backup.
set -euo pipefail

SRC="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SKILL_DST="$HOME/.claude/skills/hivemind"
BIN_DST="$HOME/.local/bin"
STAMP="$(date +%Y%m%d-%H%M%S)"

ok()   { echo "  ✓ $*"; }
warn() { echo "  ! $*" >&2; }
die()  { echo "ERROR: $*" >&2; exit 1; }

echo "== 1/9 Requirements =="
command -v herdr  >/dev/null || die "herdr missing — install from https://herdr.dev and rerun"
command -v claude >/dev/null || die "claude missing (Claude Code CLI)"
command -v python3 >/dev/null || die "python3 missing"
command -v flock  >/dev/null || die "flock missing (util-linux package)"
ok "herdr $(herdr --version 2>/dev/null | awk '{print $2}')"
ok "claude $(claude --version 2>/dev/null | awk '{print $1}')"
# Optional: an account's limits are read from a throwaway tmux session, nothing else uses tmux.
if command -v tmux >/dev/null; then ok "tmux $(tmux -V 2>/dev/null | awk '{print $2}')"
else warn "tmux missing — optional, needed only to read account limits ('hive usage', 'hive accounts')"; fi
HERDR_MAJOR_MINOR=$(herdr --version 2>/dev/null | awk '{print $2}' | cut -d. -f1,2)
case "$HERDR_MAJOR_MINOR" in
  0.8|0.9) : ;;
  0.7) die "herdr 0.7.x will not work with this version (no agent prompt / agent start into an existing pane) — update herdr or use commit 604848c" ;;
  *)   warn "tested on herdr 0.8.x and 0.9.x — on another version check the 'herdr technicalities' section in SKILL.md" ;;
esac
# Updating the herdr client leaves the old server running, and a newer client refuses it
# (protocol_mismatch) — until the server restarts, hive cannot reach a single pane.
# Output captured first: with pipefail, 'grep -q' closing the pipe early could fail herdr's write.
HERDR_SERVER_STATUS=$(herdr status server 2>/dev/null || true)
if grep -q '^status: running' <<<"$HERDR_SERVER_STATUS"; then
  if herdr workspace list >/dev/null 2>&1; then
    ok "herdr server reachable"
  else
    warn "the running herdr server rejects this client (older than the client?) — hive will not work until it restarts: 'herdr server stop' (ends every pane process), then 'herdr'"
  fi
else
  warn "herdr server not running — start it ('herdr') before the smoke test"
fi

echo "== 2/9 Skill files =="
mkdir -p "$SKILL_DST"
for f in hive drone-ping.sh coord-mail-check.sh coord-mail-wake.sh coord-scope.sh coord-creed-inject.sh \
         coord-prompt-reminder.sh coord-compact-brief.sh coord-context-guard.sh coord-creed.md drone-settings.json \
         drone-context-guard.sh ctx_size.py \
         coord-settings.json coord-CLAUDE.md accounts.conf.example SKILL.md \
         clickup.sh clickup-sync.sh clickup.conf.example taxonomy.tsv.example; do
  if [ -e "$SKILL_DST/$f" ] && ! cmp -s "$SRC/skill/$f" "$SKILL_DST/$f"; then
    cp "$SKILL_DST/$f" "$SKILL_DST/$f.bak-$STAMP"
    warn "existing $f archived as $f.bak-$STAMP"
  fi
  cp "$SRC/skill/$f" "$SKILL_DST/$f"
done
chmod +x "$SKILL_DST/hive" "$SKILL_DST/drone-ping.sh" "$SKILL_DST/coord-mail-check.sh" "$SKILL_DST/coord-mail-wake.sh" \
         "$SKILL_DST/coord-creed-inject.sh" "$SKILL_DST/coord-compact-brief.sh" "$SKILL_DST/coord-prompt-reminder.sh" \
         "$SKILL_DST/coord-context-guard.sh" "$SKILL_DST/drone-context-guard.sh" "$SKILL_DST/clickup-sync.sh"
ok "skill in $SKILL_DST"
# Optional: ClickUp task tracking is off until ~/.herdr-hive/clickup/config exists, and needs jq.
if [ -f "$HOME/.herdr-hive/clickup/config" ]; then
  command -v jq >/dev/null && ok "ClickUp task tracking on (~/.herdr-hive/clickup/config)" \
    || warn "ClickUp task tracking is configured but jq is missing — install jq"
else
  ok "ClickUp task tracking off — to turn it on see 'Task tracking in ClickUp' in SKILL.md"
fi

echo "== 3/9 hive in PATH =="
mkdir -p "$BIN_DST"
ln -sf "$SKILL_DST/hive" "$BIN_DST/hive"
ok "symlink $BIN_DST/hive"
case ":$PATH:" in
  *":$BIN_DST:"*) ok "$BIN_DST is in PATH" ;;
  *) warn "$BIN_DST is NOT in PATH — add to ~/.zshrc: export PATH=\"\$HOME/.local/bin:\$PATH\"" ;;
esac
# Tab completion, found by the shells themselves: bash-completion loads its user directory on the
# first Tab after 'hive', compinit autoloads every _<command> file on fpath. Both files only ask
# 'hive _complete' what to offer, so they never need reinstalling when hive or the swarm changes.
DATA_DST="${XDG_DATA_HOME:-$HOME/.local/share}"
mkdir -p "$DATA_DST/bash-completion/completions"
cp "$SRC/completion/hive.bash" "$DATA_DST/bash-completion/completions/hive"
ok "bash completion in $DATA_DST/bash-completion/completions/hive (needs the bash-completion package)"
ZSH_FN_DST="$DATA_DST/zsh/site-functions"
mkdir -p "$ZSH_FN_DST"
cp "$SRC/completion/_hive" "$ZSH_FN_DST/_hive"
if command -v zsh >/dev/null; then
  # Ask the user's own interactive zsh, .zshrc included, for its fpath and its oh-my-zsh paths: the
  # .zshrc oh-my-zsh writes sets ZSH_CUSTOM without exporting it, so this bash cannot see the value
  # zsh uses. Each answer line carries a prefix, which keeps anything .zshrc prints out of it; the
  # leading empty line ends a greeting that does not end in a newline of its own. Whatever arrived
  # before a failure is kept; an empty or partial answer ends in the warnings below. An interactive
  # zsh ignores the SIGTERM timeout sends, so a .zshrc that loops in zsh itself needs -k's SIGKILL.
  # The answer goes to a file, not a pipe: a process .zshrc leaves in the background (nohup daemon &)
  # keeps zsh's stdout open, and a command substitution would wait for that to close forever.
  ZSH_ANSWER_FILE=$(mktemp)
  timeout -k 5 15 zsh -ic 'print -rl -- "" "custom:${ZSH_CUSTOM-}" "omz:${ZSH-}" "${(@)fpath/#/fpath:}"' \
    </dev/null >"$ZSH_ANSWER_FILE" 2>/dev/null || true  # a .zshrc that exits, execs or hangs must not end the install
  ZSH_ANSWER=$(cat "$ZSH_ANSWER_FILE")
  rm -f "$ZSH_ANSWER_FILE"
  ZSH_FPATH=$(sed -n 's/^fpath://p' <<<"$ZSH_ANSWER")
  OMZ_HOME=$(sed -n 's/^omz://p' <<<"$ZSH_ANSWER" | head -n 1)
  OMZ_HOME="${OMZ_HOME:-${ZSH:-$HOME/.oh-my-zsh}}"
  OMZ_CUSTOM=$(sed -n 's/^custom://p' <<<"$ZSH_ANSWER" | head -n 1)
  OMZ_DST="${OMZ_CUSTOM:-$OMZ_HOME/custom}/completions"
  on_fpath() { grep -qxF "$1" <<<"$ZSH_FPATH"; }
  ZSH_FPATH_HINT="add before compinit in ~/.zshrc: fpath=(\"$ZSH_FN_DST\" \$fpath)"
  # A copy an earlier install left in oh-my-zsh is refreshed every time, so it never goes stale.
  [ -f "$OMZ_DST/_hive" ] && cp "$SRC/completion/_hive" "$OMZ_DST/_hive"
  if on_fpath "$ZSH_FN_DST"; then
    ok "zsh completion in $ZSH_FN_DST/_hive"
  elif [ -d "$OMZ_HOME" ]; then
    mkdir -p "$OMZ_DST"
    cp "$SRC/completion/_hive" "$OMZ_DST/_hive"
    if on_fpath "$OMZ_DST"; then
      ok "zsh completion in $OMZ_DST/_hive (oh-my-zsh; $ZSH_FN_DST is not on fpath)"
    else
      warn "zsh completion is in $OMZ_DST/_hive and $ZSH_FN_DST/_hive, but zsh's fpath has neither — $ZSH_FPATH_HINT"
    fi
  else
    warn "zsh completion is in $ZSH_FN_DST/_hive, which is not on fpath — $ZSH_FPATH_HINT"
  fi
fi

echo "== 4/9 herdr ↔ Claude Code integration =="
# The SessionStart hook reports session_id and transcript to herdr — without it `hive revive` does not work.
[ -f "$HOME/.claude/settings.json" ] && cp "$HOME/.claude/settings.json" "$HOME/.claude/settings.json.bak-$STAMP"
herdr integration install claude >/dev/null 2>&1 || die "herdr integration install claude failed"
grep -q '^claude: current' <<<"$(herdr integration status 2>/dev/null || true)" \
  && ok "claude integration active (settings.json backup: settings.json.bak-$STAMP)" \
  || die "claude integration does not report as active"

echo "== 5/9 Alerts for the human =="
# hive alerts the human only when nobody hears coord mail, through the desktop notifier; a herdr
# toast stands in only where there is none. hive never turns herdr toasts on: herdr has no
# per-pane switch, so they would announce every turn every drone ends. Read-only — the config is
# yours. The same lookup herdr does: HERDR_CONFIG_PATH, else the XDG config directory.
HERDR_CONFIG="${HERDR_CONFIG_PATH:-${XDG_CONFIG_HOME:-$HOME/.config}/herdr/config.toml}"
# "<toast delivery> <sound for Claude Code agents: on|off>", herdr's defaults filled in.
HERDR_PINGS=$(python3 "$SRC/lib/herdr-pings.py" "$HERDR_CONFIG" 2>/dev/null) || HERDR_PINGS="unknown unknown"
read -r TOAST SOUND <<<"$HERDR_PINGS"
# A running herdr server keeps the config it started with until told to read it again.
HERDR_RELOAD="then 'herdr server reload-config' for a running server"
case "$TOAST" in
  off)     ok "herdr toasts off — drones end their turns without a desktop notification" ;;
  unknown) warn "could not read [ui.toast] delivery from $HERDR_CONFIG" ;;
  *)       warn "herdr toasts are on ([ui.toast] delivery = \"$TOAST\" in $HERDR_CONFIG): herdr notifies you of every turn every drone ends and cannot exempt drone panes. hive does not need them — set delivery = \"off\" to silence the drones (earlier installers set \"system\" themselves), $HERDR_RELOAD" ;;
esac
case "$SOUND" in
  off)     ok "herdr sounds off for Claude Code agents" ;;
  unknown) : ;;
  *)       warn "herdr plays a sound for every turn every drone ends (background workspaces) — [ui.sound] enabled = false, or [ui.sound.agents] claude = \"off\", in $HERDR_CONFIG silences it, $HERDR_RELOAD" ;;
esac
if NOTIFIER=$(command -v notify-send || command -v osascript); then
  ok "desktop notifier for hive's alerts: $NOTIFIER"
else
  warn "no desktop notifier (notify-send or osascript) — the alert for mail nobody hears can only be a herdr toast, which herdr shows inside the terminal at best and drops when [ui.toast] delivery is \"off\". Install libnotify (notify-send)"
fi

echo "== 6/9 Coordinator hooks =="
# Four hooks, all self-scoping to the registered coordinator session (drones and unrelated
# sessions exit instantly), so they are safe to install into the user's global settings:
#   Stop         - cannot end a turn while unread mail sits in mail/coord
#   SessionStart - after a compaction, re-injects the creed and the board read from disk
#   Stop, StopFailure, UserPromptSubmit, PostToolUse, PostToolUseFailure, SessionStart
#                - the mail listener: waits in the background and wakes the session for a letter
#   PreCompact   - tells the summarizer which coordination state must survive
SETTINGS="$HOME/.claude/settings.json"
[ -f "$SETTINGS" ] && cp "$SETTINGS" "$SETTINGS.bak-hook-$STAMP"
HOOK_RESULT=$(python3 - "$SETTINGS" <<'HOOKPY'
import json, os, sys
path = sys.argv[1]
# The command uses $HOME rather than an expanded path: settings.json stays portable and the
# skill is always installed under the user's home.
def cmd(script):
    return 'bash "$HOME/.claude/skills/hivemind/%s"' % script

WANTED = [
    ("Stop",         "*",                        cmd("coord-mail-check.sh"),    15),
    ("SessionStart", "compact|resume|clear|fork", cmd("coord-creed-inject.sh"),  10),
    ("PreCompact",   "auto|manual",              cmd("coord-compact-brief.sh"), 10),
]
# The mail listener runs in the background until a letter comes (asyncRewake), so its timeout is a
# week: one that runs out is re-armed by the next event.
WAKE = cmd("coord-mail-wake.sh")
WANTED = [w + ({},) for w in WANTED] + [
    (event, matcher, WAKE, 604800, {"asyncRewake": True})
    for event, matcher in (("Stop", "*"), ("StopFailure", "*"), ("UserPromptSubmit", "*"),
                           ("PostToolUse", "*"), ("PostToolUseFailure", "*"), ("SessionStart", "startup|resume|clear|compact|fork"))
]

data = {}
if os.path.exists(path):
    with open(path) as f:
        data = json.load(f)

added, present = [], []
hooks = data.setdefault("hooks", {})
for event, matcher, command, timeout, extra in WANTED:
    entries = hooks.setdefault(event, [])
    if any(h.get("command") == command for grp in entries for h in grp.get("hooks", [])):
        present.append(event)
        continue
    entries.append({"matcher": matcher,
                    "hooks": [dict({"type": "command", "timeout": timeout, "command": command}, **extra)]})
    added.append(event)

if added:
    with open(path, "w") as f:
        json.dump(data, f, indent=2)
        f.write("\n")
print("added: %s | already there: %s" % (", ".join(added) or "none", ", ".join(present) or "none"))
HOOKPY
) || die "failed to update $SETTINGS (backup: $SETTINGS.bak-hook-$STAMP)"
ok "coordinator hooks - $HOOK_RESULT (backup: settings.json.bak-hook-$STAMP)"

echo "== 7/9 Reconciliation sweep timer =="
# The wake-up path is event-driven and every event can be lost; `hive sweep` is the
# level-triggered floor (retries lost wake-ups, reminds about overdue mail, surfaces
# silent drones). A systemd user timer runs it every 5 minutes.
if command -v systemctl >/dev/null 2>&1 && systemctl --user show-environment >/dev/null 2>&1; then
  mkdir -p "$HOME/.config/systemd/user"
  cp "$SRC/systemd/hive-sweep.service" "$SRC/systemd/hive-sweep.timer" "$HOME/.config/systemd/user/"
  systemctl --user daemon-reload
  if systemctl --user enable --now hive-sweep.timer >/dev/null 2>&1; then
    ok "hive-sweep.timer active (every 5 min)"
  else
    warn "could not enable hive-sweep.timer — run: systemctl --user enable --now hive-sweep.timer"
  fi
  # The ClickUp sync's safety net: a report is applied the moment it is written, the timer catches
  # what failed. Without the ClickUp config the sync does nothing.
  cp "$SRC/systemd/hive-clickup-sync.service" "$SRC/systemd/hive-clickup-sync.timer" "$HOME/.config/systemd/user/"
  systemctl --user daemon-reload
  if systemctl --user enable --now hive-clickup-sync.timer >/dev/null 2>&1; then
    ok "hive-clickup-sync.timer active (every 15 min; a no-op without ~/.herdr-hive/clickup/config)"
  else
    warn "could not enable hive-clickup-sync.timer — run: systemctl --user enable --now hive-clickup-sync.timer"
  fi
  # Retention: dead drones keep only report/brief/meta, old temp files and archives go, clean
  # worktrees of dead drones are removed. HIVE_CLEAN_TIMER=dry-run in ~/.herdr-hive/hive.conf makes
  # the timer only list what it would remove; 'hive clean --dry-run' shows it any time.
  cp "$SRC/systemd/hive-clean.service" "$SRC/systemd/hive-clean.timer" "$HOME/.config/systemd/user/"
  systemctl --user daemon-reload
  if systemctl --user enable --now hive-clean.timer >/dev/null 2>&1; then
    ok "hive-clean.timer active (daily; settings in ~/.herdr-hive/hive.conf)"
  else
    warn "could not enable hive-clean.timer — run: systemctl --user enable --now hive-clean.timer"
  fi
else
  # cron starts its jobs without the session bus, and without it notify-send cannot reach the
  # desktop: every alert of the sweep would end as NOT delivered.
  warn "no systemd user session — schedule the sweep yourself. On Linux give it the session bus, or its alerts cannot reach the desktop: */5 * * * * DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/$(id -u)/bus $SKILL_DST/hive sweep"
fi

echo "== 8/9 CLAUDE.md entry =="
CMD_FILE="$HOME/.claude/CLAUDE.md"
MARKER="## Hivemind — commanding a swarm of agents in herdr"
MARKER_PL="## Hivemind — dowodzenie rojem agentów w herdr"   # pre-translation installs
if [ -f "$CMD_FILE" ] && { grep -qF "$MARKER" "$CMD_FILE" || grep -qF "$MARKER_PL" "$CMD_FILE"; }; then
  if ! grep -qF 'Monitor(command: "hive watch"' "$CMD_FILE"; then
    ok "Hivemind section already present — skipping"
  else
    warn "the Hivemind section in $CMD_FILE still arms a Monitor, which is no longer needed — update it from CLAUDE-md-snippet.md (install.sh never rewrites it)"
  fi
else
  [ -f "$CMD_FILE" ] && cp "$CMD_FILE" "$CMD_FILE.bak-$STAMP"
  { [ -f "$CMD_FILE" ] && echo; cat "$SRC/CLAUDE-md-snippet.md"; } >> "$CMD_FILE"
  ok "Hivemind section appended to $CMD_FILE"
fi

echo "== 9/9 Verification =="
bash -n "$SKILL_DST/hive"                || die "hive: syntax error"
bash -n "$SKILL_DST/drone-ping.sh"       || die "drone-ping.sh: syntax error"
bash -n "$SKILL_DST/coord-mail-wake.sh"     || die "coord-mail-wake.sh: syntax error"
bash -n "$SKILL_DST/coord-mail-check.sh"    || die "coord-mail-check.sh: syntax error"
bash -n "$SKILL_DST/coord-scope.sh"         || die "coord-scope.sh: syntax error"
bash -n "$SKILL_DST/coord-creed-inject.sh"  || die "coord-creed-inject.sh: syntax error"
bash -n "$SKILL_DST/coord-compact-brief.sh" || die "coord-compact-brief.sh: syntax error"
bash -n "$SKILL_DST/coord-prompt-reminder.sh" || die "coord-prompt-reminder.sh: syntax error"
bash -n "$SKILL_DST/coord-context-guard.sh" || die "coord-context-guard.sh: syntax error"
python3 -c "import json;json.load(open('$SKILL_DST/drone-settings.json'))" || die "drone-settings.json: invalid JSON"
python3 -c "import json;json.load(open('$SKILL_DST/coord-settings.json'))" || die "coord-settings.json: invalid JSON"
"$SKILL_DST/hive" >/dev/null        || die "hive does not start"
ok "syntax and JSON valid"
# Homes written before the mail listener tell the coordinator to arm a Monitor. They are the user's.
for f in "$HOME/.herdr-hive/coord/CLAUDE.md" "$HOME"/.herdr-hive/coord/*/CLAUDE.md; do
  [ -f "$f" ] && grep -q 'Monitor(command: "hive' "$f" \
    && warn "$f still tells the coordinator to arm a Monitor for mail — remove those lines, mail wakes it by itself now"
done
mkdir -p "$HOME/.herdr-hive/drones" "$HOME/.herdr-hive/mail" "$HOME/.herdr-hive/rules" "$HOME/.herdr-hive/coord"
ok "swarm directories ready"
# The coordinator's own directory (hive coord-start) gets a short CLAUDE.md to start from — once:
# after that the file is the user's.
if [ -e "$HOME/.herdr-hive/coord/CLAUDE.md" ]; then
  ok "coordinator CLAUDE.md already present — left as it is"
else
  cp "$SKILL_DST/coord-CLAUDE.md" "$HOME/.herdr-hive/coord/CLAUDE.md"
  ok "coordinator CLAUDE.md template in $HOME/.herdr-hive/coord/"
fi

cat <<EOF

Installed. Smoke test (requires a running herdr server):

  hive coord
  hive spawn testdrone
  hive task testdrone - <<'BRIEF'
  # Brief: testdrone
  Count the files in the home directory and report the number.
  ## Boundaries
  Read-only: change nothing.
  BRIEF
  # do not poll — wait for the HIVE-MAIL wake-up, then:
  hive inbox && hive report testdrone && hive kill testdrone --purge

For daily use start the coordinator itself with 'hive coord-start' in a plain herdr pane: its own
directory, auto-compaction and the context guard (README, "The coordinator session").

Full manual and traps: $SKILL_DST/SKILL.md
EOF
