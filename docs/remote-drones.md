# Drones on another machine

A coordinator on `hc-hive` can run drones on another machine and work with them as with its own:
briefs, letters, reports, revives, the tree in `hc ls` and the app. They run on Claude Code, opencode
or codex.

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
- the drone's agent in PATH: Claude Code, on the account the drone gets past its onboarding, logged in
  and with its bypass permissions mode accepted (run `claude --dangerously-skip-permissions` there once,
  with that account's `CLAUDE_CONFIG_DIR`, and say yes: `hc-hive` never does that for you); or
  codex, in a [version hc-hive takes](engines.md#codex) and logged in; or opencode with your providers in
  its config there;
- the repository and every file the brief names. `hc-hive` copies neither, and no credentials.

An acceptance that `task` does not find, such as one given with `-- --settings` or in the
`settings.local.json` of a repository whose subdirectory or worktree the drone gets, is refused too: put
`"skipDangerousModePermissionPrompt": true` into the account's `settings.json`.

`task` checks these and refuses before it changes a brief or a report. Only a login of opencode's is not
checked: a model it cannot use is reported by letter. `task` warns when the machine has no global
`CLAUDE.md`, and when its programs end at logout. It brings its own binary along (about 3 MB)
and renews it after an update here.

What belongs to the machine is taken from the machine: the accounts (`--account`, `HIVE_ACCOUNT`,
`HIVE_CODEX_ACCOUNT`, `accounts.conf`), PATH, the global `CLAUDE.md`, the build gate. Engine, model,
effort, the context limit, the tools taken away, the deny lists and the boundary blocks come from here.
So do `HIVE_OPENCODE_RULES` and `HIVE_CODEX_RULES`, but the files they name are read there.

## Bring one back

`hc-hive revive fixer` brings the drone back in its conversation, on its machine: after `hc kill`, a
crash, or onto another account there (`--account`). One whose agent died alone is revived by itself, as
here. It is refused when the machine does not answer, and before anything is ended. A revive that is cut
short, or whose answer is lost, starts no second drone: `hc-hive` finds the one that started once the
machine answers, or a letter says that none did, and the next revive goes on in the same conversation.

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
- `task` and `revive` for a drone there are refused.

`hc-hive move` and `rename` do not take a drone there: start a new one from its report. `adopt` takes sessions here only.

A drone that stops at a dialog there, from its start or later, is reported by letter after two to three
minutes, as one here.

A line that is dead without being broken takes `hc` up to 45 seconds to notice.

## On the other machine

The drones' files are in `~/.hc-hive/from/<id of the coordinator's core>/`, laid out as `~/.hc-hive`
is. They do not mix with an `hc-hive` the machine has for itself. Once no drone of that coordinator
runs there, the directory can be deleted; its drones can then not be revived. `hc-hive clean` leaves these
files alone, on both machines.
