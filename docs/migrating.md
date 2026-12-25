# From the classic hive to hc-hive

The classic `hive` ran the swarm in the herdr TUI. `hc-hive` runs it in herdr-core (`hc`) and the Herdr app, and is the only
program of this repository now. **v0.1.14 is the last release with both**: `hive_linux_amd64` is there, and so is the `peers`
plugin, which has no successor.

`hc-hive` works beside a classic hive that is still installed, so you can try it first: [README](../README.md#install). This
page moves a machine over for good.

Update `hc-hive` on every machine connected with `hc machine add` before you start.

## 1. End the classic swarm

1. Let the drones finish. A drone's conversation cannot go on in `hc-hive`: start a new drone from its report.
2. Have each coordinator save its state, then end it.

## 2. Remove the classic hive

1. Stop its timers, and delete their units:

   ```bash
   systemctl --user list-unit-files 'hive-*.timer'          # what there is
   systemctl --user disable --now hive-sweep.timer hive-clean.timer   # and every other one of them
   rm -f ~/.config/systemd/user/hive-{sweep,clean,clickup-sync,slack-watch,peers-sync}.{service,timer}   # and every other one
   systemctl --user daemon-reload
   ```

   The jobs of plugins (`hive-clickup-sync`, `hive-slack-watch`) come back as `hc-hive-…` timers by themselves. A
   `hive schedule` job (`hive-schedule-…`) does not: write it as a timer of your own that runs a script calling
   `hc-hive send coord`. While one of the old units is left, the install in step 3 takes no data over.
2. Take the `hive hook …` lines out of `~/.claude/settings.json`, and out of the settings of your other accounts. Do this
   before the next step, or every Claude Code session calls a program that is gone. Take the Hivemind section out of
   `~/.claude/CLAUDE.md`.
3. Delete the program:

   ```bash
   rm -r ~/.claude/skills/hivemind
   rm ~/.local/bin/hive ~/.local/share/bash-completion/completions/hive ~/.local/share/zsh/site-functions/_hive
   ```
4. Change your own scripts and timers from `hive send …` to `hc-hive send …`.
5. If you used the `peers` plugin, delete its restricted line from `authorized_keys` on the other machine, and its key.
   Coordinators on two machines write to each other through [Remote Control](remote-control.md).

If a dotfile manager writes any of this, change it there. The same goes for files it keeps in `~/.herdr-hive`: move them to
`~/.hc-hive`, or it makes the old directory again. What you change there after the takeover has no effect where `~/.hc-hive`
has the file or the setting itself. `hc-hive coord-start` warns of such a directory; the next `hc-hive install` takes over
what is new in it, names what differs, and renames it like the first one.

## 3. Install

Download the current release and run its `install`, as in the [README](../README.md#install), also where `hc-hive` is
installed already: that one would install itself again, and one of v0.1.13 or older takes nothing over.

```bash
./hc-hive_linux_amd64 install
```

It finds the classic hive gone and copies what it left in `~/.herdr-hive` to `~/.hc-hive`: `accounts.conf`, the rule blocks,
`text/`, the coordinators' files with those of every front, the descriptions of the fronts, the plugins with their
configuration and state, and the gate with its open windows. A file `~/.hc-hive` has already stays. The settings of the old
`hive.conf` that yours lacks are added to it, and every line is printed.

Paths into `~/.herdr-hive` in `hive.conf`, `clickup/config` and `slack-watch.conf` become paths into `~/.hc-hive`, also in the
ones you have there already, and the files they name are copied too. Not copied, but named in a warning: what is in a drone's directory, the mail or the archives, and the
worktrees under `HIVE_CLEAN_WORKTREES` (move those yourself, then run `git worktree repair <path>` in their repository). A link
is not copied as one: `~/.hc-hive` gets a copy of what it points to, and the install names it.

`coord-settings.local.json` is not taken over: `hc-hive` has nothing like it. On Claude Code its
coordinator's compaction window and guard threshold are fixed.

The old directory is then called `~/.herdr-hive.retired-<date>`. It keeps the classic drones with their reports, the mail and
the archives. Delete it when you need none of that.

While something of the classic hive is still installed, `install` says what, and leaves the data where it is. Both programs
then go on sharing the gate. Hooks left in a `settings.json` and classic drones that still run do not hold it up: it warns
of them.

The new binary is in place before the takeover. If the takeover fails, the old directory stays in use as it was: do what the
message says and run `hc-hive install` again.

To go back, rename the retired directory to `~/.herdr-hive`. If this machine had an older `hc-hive`, run `hc-hive.prev install`
too; after a first install there is none. The gate is then as it was at the takeover: a window that was open then is open again.
Look with `gate status`, and close it with `gate force-release <drone> '<reason>'`.

## 4. After it

- Read the warnings of the install. A coordinator's `CLAUDE.md` probably names `hive` commands. `hc-hive guide` has the
  new ones.
- Check `~/.hc-hive/hive.conf`.
- Start each front's coordinator: `hc-hive coord-start`, `hc-hive --front <front> coord-start`.

## What the commands are called now

| hive | hc-hive |
|---|---|
| `spawn` and `task` | `task`, which starts the drone too |
| `say` | `send`: letters only, nothing is typed into a drone |
| `status`, `fronts` | `hc ls`, `hc-hive state`, the panel of the app |
| `peek`, `kill` | `hc read <drone>`, `hc kill <drone>` |
| `report` | the file the letter names |
| `wait` | `hc wait <drone> --timeout N` |
| `unblock` | answer the dialog in the drone's terminal |
| `sweep` | nothing to run: the coordinator gets `stuck` and `died` letters |
| `prune`, `clean` | `clean` |
| `ctx allow` | a letter telling the drone to go on; for a task planned big, `Context: 900k` in its brief |
| `coord --remote` | `task --on <machine>` |
| `move` | `move`, for a drone on this machine. It refuses one that is in a turn, at a dialog or waiting for background work (`--force`). For one on another machine: a new drone in the other front, from its report |
| `adopt` | `adopt <name> <terminal>`, for a Claude Code in a terminal of herdr-core. The session is ended and goes on at once in its conversation, as a drone. For one that runs elsewhere: end it, resume it in a terminal of `hc run`, then adopt that |
| `rename` | `rename`, also for a drone that runs. As `move`, it refuses one that is in a turn, at a dialog or waiting for background work, and one on another machine |
| `mute` | nothing: a turn without a report wakes nobody |
| `schedule` | a systemd timer of your own that runs a script calling `hc-hive send coord` |
| `front add` | `hc-hive --front <name> coord-start` makes the front |
| `front describe` | write the one line into `~/.hc-hive/fronts/<name>/description` |
| `front rm` | `hc kill` its drones and coordinator, then delete `~/.hc-hive/fronts/<name>` |
| `peer …` | nothing: coordinators on two computers write to each other through [Remote Control](remote-control.md) |
| `ct`, `slack`, `gate`, `inbox`, `revive`, `accounts`, `coord-start` | the same |

What replaces the skill in `~/.claude/skills/hivemind`: the coordinator has its rules in its system prompt, and the longer text
is `hc-hive guide`.

Settings with the same name and meaning: the rule blocks (`HIVE_RULES_*`), `HIVE_DRONE_DISALLOWED_TOOLS`, `HIVE_GATE_CAPACITY`,
`HIVE_ACCOUNT`, `HIVE_REPORT_ARCHIVE` (the copy is made as the drone reports, not as it is killed), `HIVE_CREED_MODE` and
`HIVE_JOB_<PLUGIN>_<JOB>_CALENDAR`. `HIVE_CLEAN_*` differs in detail: [configuration.md](configuration.md).
