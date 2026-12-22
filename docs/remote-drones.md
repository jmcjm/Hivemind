# Drones on another machine

A coordinator on `hc-hive` can run Claude Code drones on another machine and work with them as with
its own: briefs, letters, reports, the tree in `hc ls` and the app.

**Connect only a machine you trust as your own account.** `hc` lets a machine that runs a terminal of
the coordinator's read the coordinator's screen and write into its prompt, and that holds for every
program there, not for the drone alone. The other way, a drone has all the rights of the account that
`hc machine add` reaches, and runs with `--dangerously-skip-permissions`.

## Start one

```bash
hc machine add box                                   # once; an ssh target
hc exec --on box git clone https://github.com/you/repo work/repo
hc-hive task fixer brief.md --on box --cwd /home/you/work/repo
```

`--cwd` is a full path on that machine. The machine is remembered: the next `hc-hive task fixer …`
and `hc-hive send fixer …` need no `--on`. To `hc` the drone is `box/fixer` (`hc read box/fixer`,
`hc kill box/fixer`). A drone stays on its machine; elsewhere it is a new drone with a new name.

The machine needs:

- Linux on the same architecture, and `hc` 0.1.23 or newer;
- Claude Code in PATH, past its onboarding, and logged in on the account the drone gets;
- the repository and every file the brief names. `hc-hive` copies neither, and no credentials.

`task` checks these and refuses before it changes a brief or a report. It warns when the machine has no
global `CLAUDE.md`, and when its programs end at logout. It brings its own binary along (about 3 MB)
and renews it after an update here.

What belongs to the machine is taken from the machine: the accounts (`--account`, `HIVE_ACCOUNT`,
`accounts.conf`), PATH, the global `CLAUDE.md`, the build gate. Model, effort, the context limit, the
tools taken away and the boundary blocks come from here.

## Mail and reports

The other machine never calls this one. While the coordinator listens for mail, `hc-hive` exchanges
letters and reports with it through `hc`; `send` and `task` do so at once. A letter that arrives twice
is delivered once, and the side that wrote it keeps it until the other has it on disk. The report is
copied to the drone's directory here before the letter about it comes. A letter and a report may each
have up to 1 MB. Plugins run here only.

When the machine does not answer:

- the drone goes on working, and letters wait on both sides;
- `hc-hive state` and the panel show it as `unknown`, not `dead`;
- after two minutes the coordinator gets a letter, and another when the machine is back. A machine
  removed from `hc` is reported at once;
- `task` for a drone there is refused.

A line that is dead without being broken takes `hc` up to 45 seconds to notice.

## Not there yet

- `hc-hive revive`, and the revive by itself after a crash: the coordinator gets a letter, and
  `hc-hive task <drone> <brief>` starts the drone afresh.
- opencode and codex drones.

## On the other machine

The drones' files are in `~/.hc-hive/from/<id of the coordinator's core>/`, laid out as `~/.hc-hive`
is. They do not mix with an `hc-hive` the machine has for itself. Once no drone of that coordinator
runs there, the directory can be deleted.
