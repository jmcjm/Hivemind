# Design

Why `hc-hive` works the way it does, how it decides to bother you, what it removes when, and where its files are. How to run
a swarm with it is in `hc-hive guide`.

## Why it is built this way

Each of these came from a drone that burned out or a coordinator that hung. Do not "simplify" them away.

1. **`--dangerously-skip-permissions`, not `acceptEdits`.** With `acceptEdits` a drone stops at the first Bash question and
   the whole swarm waits. The price is that a drone asks about nothing, so the boundaries have to be in the brief. That is
   why `hc-hive task` refuses a brief without them.
2. **Nobody waits in a loop.** A coordinator that waits on a drone hangs with it, and you lose your only interface. It ends
   its turn, and a letter wakes it.
3. **The completion signal is `report.md`, not the agent's status.** `idle` only means "not generating tokens right now".
4. **Nothing is typed into a prompt.** A prompt is shared with a human: an Enter would send whatever they are typing. A new
   drone gets its brief on its command line, everything later is a letter, and `hc-hive` has no code that types into a
   terminal.
5. **Mail is heard through a hook.** An `asyncRewake` hook, the *ear*, waits for mail in the background. A letter makes it
   exit 2, which wakes the session, idle or in the middle of a turn, and the next event arms it again. It says one line per
   burst of letters and never the body, which saves context. It consumes nothing: `hc-hive inbox` reads and archives, so a
   lost wake-up never loses a letter.
6. **Hooks ride with the session.** They are in a settings file passed with `--settings`, not in your
   `~/.claude/settings.json`. A Claude Code you start yourself has nothing to do with the swarm.
7. **The swarm protocol sits in the drone's system prompt, not in the brief.** With the protocol in the brief, drones
   improvised.
8. **Terminals belong to the core.** `hc` keeps them across restarts, knows who started whom, and brings a session back in
   its conversation after a crash. `hc-hive` adds only what `hc` cannot do: briefs, mail, accounts, the watch over drones.

## How alerts reach you

While the coordinator runs, the swarm never pings you: drones report only to the coordinator. When a letter comes for a
coordinator that does not run, you get a desktop notification, at most one per front in `HIVE_UNHEARD_RENOTIFY` (10 min).

A turn a drone ends without a report is "quiet" mail. In practice it is almost always a drone that waits for its own tests
or CI. The letter lands in the mailbox but wakes nobody. A drone that stays that way is reported as stuck.

### Stuck drones

The coordinator's mail listener looks at the front's drones once a minute, by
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

## Retention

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

- **Its own directory.** It runs in `~/.hc-hive/coord/` (`coord/<front>/` in a named front), whose
  short `CLAUDE.md` is yours to edit. A project directory can carry a 100 KB `CLAUDE.md` that the
  coordinator would pay for on every request.
- **Auto-compaction for the coordinator only**, in a 400k window. A `Stop` hook holds one turn end at 330k and asks the
  coordinator to save its state before the compaction summarises it away. On Claude Code both are fixed;
  [on codex and opencode](engines.md) they follow the model's window.
- **Quiet mail, and one line per burst**, as above.

The coordinator's rules are part of its system prompt, which no compaction touches. After one,
a hook prints the state of the swarm read from disk. The longer doctrine (how to write a brief, what to
do about each kind of letter) is `hc-hive guide`, which the coordinator reads when it needs it.

Drones do not compact. Past 600k (`HIVE_DRONE_WARN_TOKENS`) a drone is held once at the end of its turn: it writes a handoff
report and stops. A letter from the coordinator lets it go on. A brief with `Context: large` or `Context: 900k` plans for a
big task.

## Where things land

`hc-hive install` writes:

| Path | What |
|---|---|
| `~/.local/bin/hc-hive`, `hc-hive.prev` | the binary, and the one it replaced |
| `~/.local/share/bash-completion/completions/hc-hive`, `~/.local/share/zsh/site-functions/_hc-hive` | Tab completion; names come from disk at every Tab |
| `~/.config/herdr-app/mods/hive/` | the app's hive panel |
| `~/.config/systemd/user/hc-hive-clean.*`, `hc-hive-<plugin>-<job>.*` | the daily retention, and the jobs of plugins |

Each unit has a first line that marks it as hc-hive's: install removes only units with that line, and leaves a file of yours
under one of these names as it is. An install rewrites its units; change one with `systemctl --user edit`.

The data is in `~/.hc-hive/`:

| Path | What |
|---|---|
| `drones/<drone>/` | `meta.json`, `brief.md`, `report.md`, earlier reports |
| `mail/<recipient>/`, `mail/.archive/` | mailboxes, one file per letter; the letters that were read |
| `coord/` | the coordinator's home: its `CLAUDE.md` and style files are yours |
| `fronts/<front>/` | a named front, laid out like the directory itself; `description` is one line about it |
| `rules/` | boundary blocks for the `Rules:` line |
| `hive.conf`, `accounts.conf` | optional, written by you |
| `text/<slot>.md` | your additions to what drones and coordinator are told ([slots](plugin-protocol.md#text-slots)) |
| `gate.log`, `gate.queue`, `usage-cache.json` | the machine's gate, the last account measurements |
| `coordinator-settings.json`, `drone-settings.json`, `engines/` | hooks and plugins, written anew at every start |
| `plugins/bin/`, `<plugin>/` | plugin executables, and their configuration and state |
| `tmp/<drone>/` | a drone's temporary files |
| `archive/<drone>-<date>/` | reports, brief and record of drones that finished long ago |
| `from/<core id>/` | drones here that belong to a coordinator on [another machine](remote-drones.md) |

`HIVE_DIR` moves the directory as a whole, but for what [belongs to the machine](configuration.md#hiveconf). Set it the same way
for every invocation.
