# Design

Why hive works the way it does, how it decides to bother you, and what `hive install` puts where.
The coordinator's own view of the same machinery (commands, mail, fronts, cleanup) is in
[skill/SKILL.md](../skill/SKILL.md).

## Why it is built this way

Each of these came from a drone that burned out or a coordinator that hung. Do not "simplify" them
away.

1. **`--dangerously-skip-permissions`, not `acceptEdits`.** With `acceptEdits` a drone stops at the
   first Bash question and the whole swarm waits. The price is that a drone asks about nothing, so
   the boundaries have to be in the brief. That is why `hive task` refuses a brief without them.
2. **No blocking wait without a limit.** When a drone gets stuck, a coordinator waiting on it hangs
   too, and you lose your only interface. `hive wait` has a hard timeout (300 s by default) and
   also ends when a drone goes `blocked` or `dead`.
3. **The completion signal is `report.md`, not the agent status.** `idle` only means "not
   generating tokens right now". A drone waiting at a dialog is `idle` too.
4. **Swarm variables enter through `tab create --env`** (or `workspace create --env`). `herdr agent
   start` starts the agent in an existing pane and has no `--env` of its own. That is how a drone
   gets `HIVE_DRONE`.
5. **A fresh drone loses its first input.** `SessionStart` hooks clear the prompt, and a prompt
   sent through herdr is not proof that a turn started. `hive task` confirms delivery by waiting
   for the status to change to `working`, and retries up to three times.
6. **The prompt is shared with a human.** Sending Enter would also send whatever you are typing in
   that pane right now. `hive task`, `hive say` and drone wake-ups check for typed text and refuse.
   The coordinator's prompt is never typed into at all (point 10).
7. **Ghost text is not human text.** Claude Code suggests prompts as dimmed text. A naive detector
   takes them for input and blocks every idle drone. hive reads the pane with ANSI attributes and
   counts only characters outside dim runs.
8. **The swarm protocol sits in the drone's system prompt, not in the brief.** When the protocol
   was in the brief, drones improvised and used `hive say` instead of `hive send`, which bypassed
   the mailbox. herdr refuses agent arguments that span lines, so the protocol is passed as one
   line.
9. **One drone wake-up per batch, under a lock.** Without it, five drones finishing at once all
   type into one prompt and the result is mush.
10. **The coordinator hears mail through a hook, not through its prompt.** An `asyncRewake` hook
    (`hive hook coord-mail-wake`) waits for mail in the background. A letter makes it exit 2,
    which wakes the session, and the next hook event arms it again. The watcher prints one pointer
    line per burst of letters and never the body, which saves context. It consumes nothing:
    `hive inbox` reads and archives, so a lost notification never loses a letter. A `Stop` hook
    and the unwatched-mail alert catch a listener that has died.

## How alerts reach you

While the coordinator is listening, the swarm never pings you. Drones report only to the
coordinator. `drone-settings.json` turns off Claude Code's own notifications, and the drone hooks
send no desktop notifications.

You hear from hive only when nobody hears the swarm:

| Condition | Default | Setting |
|---|---|---|
| coordinator mail and no live watcher | 5 min | `HIVE_UNWATCHED_GRACE` |
| mail unread while the coordinator is not working | 30 min | `HIVE_MAIL_OVERDUE` |
| mail unread while the coordinator has been "working" for that long (stuck) | 2 h | `HIVE_MAIL_OVERDUE_BUSY` |
| the watcher reminds the coordinator itself first | 10 min | `HIVE_MAIL_REMIND` |

All four take whole seconds. Alerts go through `notify-send`, or `osascript` if that is missing or
fails. Only a machine with neither gets a herdr toast instead.

A turn a drone ends without a report is "quiet" mail. In practice it is almost always a drone
waiting on its own tests or CI. It lands in the mailbox but wakes nobody. A drone that stays stuck
that way is the sweep's job to report, again every `HIVE_SWEEP_RENOTIFY` (1 h) while it lasts. The sweep also finds drones that still run background
shells (through `/proc`) and counts them as waiting, not stalled.

herdr's own notifications cannot be limited to the coordinator's pane. With `[ui.toast] delivery`
on or `[ui.sound]` enabled (herdr's default), herdr announces every turn every drone ends.
`hive install` checks the herdr config and warns. Turn both off and run
`herdr server reload-config`.

### Stuck drones in hc-hive

hc-hive has no sweep. The coordinator's mail listener looks at the front's drones once a minute, by
the status they report to the core, and writes the coordinator a loud `stuck` letter about one that
has a brief, no report for it, and

| State | Letter after | Setting |
|---|---|---|
| has reported no state since its start: probably a dialog before its first turn | 2 min | |
| waits on a dialog (`blocked`; codex and opencode drones run without any) | 2 min | |
| ended its turn (`idle`, `done`) | 2 min | |
| ended its turn, and its background shells still run (Claude Code only) | 2 h | `HIVE_SWEEP_BGWAIT` |
| is in one turn | 1 h | `HIVE_WORKING_WARN` |

codex and opencode do not say that a background shell still runs: such a drone reads as idle and is
reported after 2 minutes, with a hint to look for the shell first. opencode wakes its drone when the
shell ends; codex does not, so a codex drone would wait for good.

A Claude Code drone that ended its turn and waits for a subagent in the background reads as working in
one turn, and is reported after `HIVE_WORKING_WARN`. Look before you `hc kill` it: that ends the
subagent too.

The letter says since when and what to do. There is one per drone and state; the next comes when the
drone left the state and came back to it, got a new brief, or after `HIVE_SWEEP_RENOTIFY` (1 h). A drone that got a
brief, or has a letter it has not read, less than two minutes ago is left alone. One that was killed
sends a `died` letter instead.

The listener also reminds the coordinator of letters it was told of and has not read for
`HIVE_MAIL_REMIND` (10 min).

Nobody looks while no coordinator listens. What was told is kept beside the drone, so the next
listener repeats nothing, and reports at its first look whoever is blocked or idle by then. Of a time
without looks (no coordinator, a suspended machine) at most 15 minutes count as work or as a wait on
background shells.

### Retention in hc-hive

`hc-hive clean` covers every front. The timer `hc-hive-clean` runs it once a day; by hand it only lists,
unless you add `--apply`. A drone is finished when its terminal has ended and `report.md` answers its
current brief. Its end is the latest of that, the report and the last change of its record.

| What | When it goes |
|---|---|
| everything in a finished drone's directory but the files below | `HIVE_CLEAN_TMP_DAYS` (7) after its end |
| its temporary files, `~/.hc-hive/tmp/<drone>/` | the same |
| its git worktrees under `HIVE_CLEAN_WORKTREES` | the same |
| `*.md` at the top of its directory (`report.md`, earlier reports, the brief) and `meta.json` | never; `HIVE_CLEAN_REPORT_DAYS` (30) after its end they move to `archive/<drone>-<date>/` |
| its mailbox | with that move |
| read letters (`mail/.archive/`) | `HIVE_CLEAN_REPORT_DAYS` after they were written |

Until the move, `hc-hive revive` still brings the drone back, without its work files.

Never touched:

- a drone that lives, has no report for its brief, runs on another machine, was started on another core, or
  has a task or revive under way; the output says which, except for those that live;
- unread letters, and a drone that has some is not moved to the archive;
- a directory that a live terminal, or a drone that is not finished, was started in or below;
- git work, unless it is proven to be elsewhere. That takes a clean tree (untracked files count; ignored ones,
  and changes hidden with `skip-worktree` or `assume-unchanged`, do not), no rebase or merge under way, and every commit of `HEAD`, branches, tags and stash on a remote-tracking branch. It holds for
  every repository, bare one, submodule and worktree in the files that would go;
- a repository with a worktree outside those files, a worktree that is locked or has submodules, a drone's directory
  that is a repository itself, and anything with a mount or an unreadable directory in it;
- everything, while the core does not answer: then nobody can tell who lives. With a setting that is no number
  of days clean only lists.

The rule is the same for work files, temporary files and worktrees. What it keeps stays with everything beside it in
the same entry of the drone's directory, and that drone is not moved to the archive. The coordinator gets a letter that names what git, a
mount or an unreadable directory kept, again only when the list changes. A worktree whose name fits two drones
(`a-b-x` for `a` and `a-b`) stays until one of them is in the archive.

A drone's `TMPDIR` and `CLAUDE_CODE_TMPDIR` are `~/.hc-hive/tmp/<drone>/`. `hc kill` ends the terminal and
removes no files; they wait there for clean, so a revived drone finds them. Drones started by an older
hc-hive, and those on [another machine](remote-drones.md), use that machine's `/tmp`. The path is longer than
`/tmp`, and a unix socket's may have 107 bytes: a tool that makes sockets deep below `TMPDIR` can run out of them in
a drone with a long name. Give such a tool a short `TMPDIR` in the brief.

## The coordinator's context

The coordinator's context runs out first. Every notification, every report and every `CLAUDE.md`
costs it something on every turn. Three things keep it small:

- **Its own directory.** `hive coord-start` runs Claude Code in `~/.herdr-hive/coord/`, whose
  short `CLAUDE.md` is yours to edit. A project directory can carry a 100 KB `CLAUDE.md` that the
  coordinator would pay for on every request.
- **Auto-compaction for the coordinator only.** `coord-settings.json` sets a 400k window in its
  `env` block. That block beats a `CLAUDE_CODE_AUTO_COMPACT_WINDOW` inherited from the herdr
  server's environment, which in turn beats the `autoCompactWindow` key. A `Stop` hook holds one
  turn end at 330k (`HIVE_COORD_WARN_TOKENS`) and asks the coordinator to save its state before
  the compaction summarises it away.
- **Quiet mail and coalescing**, as above.

In hc-hive the coordinator's rules are part of its system prompt, which no compaction touches. After one,
a hook prints the state of the swarm read from disk. The longer doctrine (how to write a brief, what to
do about each kind of letter) is `hc-hive guide`, which the coordinator reads when it needs it.

A coordinator started without those settings, such as a bare `claude --resume` after a reboot,
gets a warning at session start from the `coord-start-alarm` hook. The warning includes the exact
`hive --front <front> coord-start -- --resume <id>` that fixes it.

Drones keep auto-compaction off. Past 600k (`HIVE_DRONE_WARN_TOKENS`) a drone writes a handoff
report and stops. `hive ctx <drone> allow [N|off]` lets it go on. A brief with `Context: large` or
`Context: 900k` plans for a big task.

## Where things land

| Path | What |
|---|---|
| `~/.claude/skills/hivemind/hive` | the binary; `~/.local/bin/hive` links to it, so drones have it on PATH |
| `~/.claude/skills/hivemind/SKILL.md` | the coordinator's doctrine, loaded as a Claude Code skill |
| `~/.claude/skills/hivemind/coord-creed.md` | the coordinator's rules, re-injected when its session resumes, clears, forks or compacts |
| `~/.claude/skills/hivemind/drone-settings.json` | drone hooks (`Stop`, `Notification`), compaction and notifications off; passed with `--settings` to drones only |
| `~/.claude/skills/hivemind/coord-settings.json` | the coordinator's compaction window, context guard and prompt reminder; loaded by `hive coord-start` |
| `~/.claude/skills/hivemind/*.sh` | hook shims, each one line: `exec ~/.local/bin/hive hook <name>` |
| `~/.claude/skills/hivemind/coord-CLAUDE.md`, `accounts.conf.example` | templates; never read at run time |
| `~/.claude/settings.json` | herdr's integration hook and the coordinator hooks (`hive hook ...`); each coordinator hook exits at once outside the registered coordinator session |
| `~/.claude/CLAUDE.md` | the Hivemind section (not with `--managed`) |
| `~/.local/share/bash-completion/completions/hive`, `~/.local/share/zsh/site-functions/_hive` | Tab completion; names come from disk at every Tab |
| `~/.config/systemd/user/hive-sweep.*` | the sweep, every 5 minutes |
| `~/.config/systemd/user/hive-clean.*` | daily retention; enabled only once `hive.conf` exists |
| `~/.herdr-hive/drones/<name>/` | `meta.json`, `brief.md`, `report.md` |
| `~/.herdr-hive/mail/<recipient>/` | mailboxes, one file per letter |
| `~/.herdr-hive/coord/` | the coordinator's home and its `CLAUDE.md` (written once, never overwritten) |
| `~/.herdr-hive/rules/` | boundary blocks for the `Rules:` line |
| `~/.herdr-hive/engines/opencode/hive-drone` | the opencode drone plugin |
| `~/.herdr-hive/hive.conf`, `accounts.conf` | optional, written by you |
| `~/.herdr-hive/archive/` | tarballs of pruned drones |

What `hc-hive install` writes is in the [README](../README.md#hc-hive). Its units are
`~/.config/systemd/user/hc-hive-clean.*` and `hc-hive-<plugin>-<job>.*`, each with a first line that marks it as
hc-hive's: install removes only units with that line, and leaves a file of yours under one of these names
as it is. They run beside the `hive-*` units of a hive on the same machine. An install rewrites its units; change
one with `systemctl --user edit`. The data is in `~/.hc-hive/`, laid out as above, with `tmp/<drone>/` and
`archive/<drone>-<date>/`.

`HIVE_DIR` moves `~/.herdr-hive` as a whole. Set it the same way for every invocation.
