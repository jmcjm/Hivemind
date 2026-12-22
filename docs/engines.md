# Engines

A drone runs Claude Code unless `--engine` (or `HIVE_ENGINE`) says otherwise. The swarm around it
stays the same for every engine: the tab, `brief.md` and `report.md`, mail, `hive status`,
`hive wait`, `revive`, `move` and `kill`. An engine other than Claude Code needs a model:
`--model`, or `HIVE_<ENGINE>_MODEL` in `hive.conf`.

In `hc-hive` the coordinator can run on codex too: [A coordinator on codex](#a-coordinator-on-codex).

opencode and codex drones get the swarm protocol, your rules and the project's `CLAUDE.md` files
as instructions. Your rules are `~/.claude/CLAUDE.md` unless `HIVE_OPENCODE_RULES` or
`HIVE_CODEX_RULES` names other files (comma separated). Both also get a deny list that refuses
`git push`, pull request edits and destructive git in the shell. `HIVE_OPENCODE_DENY` and
`HIVE_CODEX_DENY` add glob patterns. The deny list is a safety net. The brief's boundaries still
apply.

In `hc-hive`, `HIVE_DRONE_DISALLOWED_TOOLS` works for Claude Code drones as in hive: a comma list,
passed as `--disallowedTools`. Unset it is `PushNotification`; an empty value in `hive.conf` removes
no tool. The list is recorded with the drone. `hc-hive revive` keeps it and adds the current one when
that differs, so a tool comes back only with a new start (`hc kill`, then `task`). A
`--disallowedTools` of your own after `--` adds to the setting and cannot undo it.

## opencode

```bash
hive spawn review --engine opencode --model opencode/deepseek-v4.1-flash-free   # <provider>/<model>
```

- `opencode` 2.5.1 or newer on PATH. 2.5.x is the verified line, and a newer one runs with a
  warning.
- `hive install` writes the hive-drone plugin to `$HIVE_DIR/engines/opencode/hive-drone`. spawn
  refuses to start when the plugin is missing or comes from another hive version.
- The drone uses your opencode providers and credentials, layered under a per-drone config. Your
  opencode config is never written.
- No accounts, no `adopt`, nothing for `unblock` to answer, and no context guard yet. Don't pile
  task after task on one opencode drone.

Details and traps:
[SKILL.md, opencode drones](../skill/SKILL.md#opencode-drones--a-second-engine).

### In hc-hive

```bash
hc-hive task review brief.md --engine opencode --model <provider>/<model>
```

`HIVE_ENGINE` and `HIVE_OPENCODE_MODEL` in hc-hive's own `hive.conf` set the defaults, and
`HIVE_OPENCODE_RULES`, `HIVE_OPENCODE_DENY` and `HIVE_DRONE_DISALLOWED_TOOLS` work as above. Without
a model nothing starts. A model opencode does not know is reported to the coordinator, and the brief
does not run on another one.

- The drone behaves like a Claude Code drone: it nests under the coordinator, opencode reports its
  status itself, and it comes back in its conversation after a core restart, a crash or
  `hc-hive revive`. A turn that was cut short does not go on by itself: tell the drone to carry on.
  The coordinator gets a letter for a turn's end, for a failed turn (with the reason) and for a
  drone that ended without a report for its brief, or [is stuck](design.md#stuck-drones-in-hc-hive).
- Nothing is typed into its prompt. A plugin in the drone's opencode hands over the brief, once,
  whatever restarts in between. It announces loud letters in the session with a message of its own,
  also in the middle of a turn: one line for all that arrived together, and possibly a second time
  after a crash. Quiet letters wait in the mailbox, as for a Claude Code drone.
- `hc-hive task` records the three settings above with the drone, from its environment or
  `hive.conf`, and they hold for every later start of it. opencode takes them only at its start: a
  task that finds them changed while the drone runs is refused. `hc kill` the drone, then give the
  task again. Lists are compared by their entries; order counts only for the rules. A setting that
  was unset, and is in `hive.conf` when the drone starts again, is used and recorded.
- A drone whose brief did not get in (an unknown model, say) reports it. `hc-hive revive` tries the
  same again; for another model or brief, `hc kill` it and give it the task anew.
- `hc-hive task` for a drone that ended keeps its engine and model unless `--engine` says otherwise.
  A running drone's model cannot be changed: another `--model` is refused.
- `hc-hive task` and `hc-hive revive` write hc-hive's plugins to `$HIVE_DIR/engines/opencode/`; there
  is no install step. A core restart starts the drone with the plugins as they are.
- `--account`, `--force` and `--remote-control` belong to Claude Code: hc-hive says that it ignores
  them. Arguments after `--` are refused.

## codex

```bash
hive spawn review --engine codex --model <codex model slug>
```

- `codex` 0.179.x on PATH, with `--dangerously-bypass-hook-trust`. Without that flag codex skips
  the drone's hooks silently, and the coordinator would hear nothing. A newer minor version is
  refused until it has been checked. `HIVE_CODEX_VERSION_OK=1` in the environment (not in
  `hive.conf`) overrides that.
- The drone runs in YOLO mode (`--dangerously-bypass-approvals-and-sandbox`), codex's counterpart
  to skipped permissions. Everything hive adds goes into a profile of its own,
  `$CODEX_HOME/hive-<drone>.config.toml`, selected with `-p` and removed at `kill`. Your
  `config.toml` is never written.
- The profile carries the instructions, folder trust for the drone's directory, codex's
  notifications turned off, and the hooks. The hooks record the thread id, mail the end of a turn
  or a needed decision, and apply the deny list.
- Accounts are codex homes: `~/.codex` for the default account, `~/.codex-<name>` for
  `--account <name>`. In `accounts.conf`, mark them with `engine=codex`. Their limits come from
  codex's app-server, so measuring them needs no tmux.
- `HIVE_CODEX_EFFORT` sets `model_reasoning_effort`. `hive ctx` and the soft context limit read
  the context from codex's rollout. `revive` resumes the thread. `adopt` takes a codex started
  outside hive, given `--account` when it runs on a named one.

### In hc-hive

```bash
hc-hive task review brief.md --engine codex [--model <codex model slug>] [--account <name>]
```

`HIVE_ENGINE`, `HIVE_CODEX_MODEL` and `HIVE_CODEX_ACCOUNT` set the defaults (the account in the shared
`~/.herdr-hive/hive.conf`, the others in hc-hive's own `hive.conf`). `HIVE_CODEX_EFFORT`, `HIVE_CODEX_RULES`,
`HIVE_CODEX_DENY`, the version check and the accounts work as above. Without a model the drone runs on
the account's own default.

- The drone behaves like a Claude Code drone: it nests under the coordinator, codex reports its status
  itself, and it comes back on its thread after a core restart, a crash or `hc-hive revive`. The
  coordinator gets a letter for every turn's end, a failed turn (with the reason), a drone that died and one that
  [is stuck](design.md#stuck-drones-in-hc-hive).
  The soft context limit works as for a Claude Code drone.
- Nothing is typed into its prompt. The drone's terminal runs `hc-hive drone-run`, which starts a codex
  app-server for this drone alone and codex's TUI on it (`--remote unix://…`). Letters go to the
  thread through that server: they start a turn, or join the one that runs. The launcher, the server
  and the TUI end together, so the death of any one is a drone that died, and is revived. A command
  that still runs when the drone is killed, its core stops or its TUI ends is ended too.
- `HIVE_CODEX_EFFORT`, `HIVE_CODEX_RULES`, `HIVE_CODEX_DENY` and `HIVE_DRONE_DISALLOWED_TOOLS` are
  recorded by `hc-hive task` and hold for every later start, as for opencode: a task that finds them
  changed while the drone runs is refused. The context limit is read at each turn's end.
- codex cannot take a tool away: `HIVE_DRONE_DISALLOWED_TOOLS` may hold only `PushNotification`. With
  another name in it a codex drone is refused.
- A thread keeps the instructions it began with: a changed `HIVE_CODEX_RULES`, or a changed rules
  file, does not reach a drone that comes back on its thread. `HIVE_CODEX_RULES` new in `hive.conf` is
  then not recorded either. For other rules, `hc kill` the drone and give it the task anew. A
  `HIVE_CODEX_EFFORT` new in `hive.conf` does apply when the drone comes back, but only if the drone has
  no effort on record yet.
- No profile file is written. The drone's settings go to its app-server on the command line, except
  the instructions, which other users could read there: they go over its socket. The sockets and the
  server's log (`codex-server.log`) are in the drone's directory.
- After a `/new` typed in its terminal, letters still go to the old thread until the new one has had
  its first prompt.
- `revive --account <name>` works for an account that shares `sessions/` with the drone's own.
- `--remote-control` belongs to Claude Code: hc-hive says that it ignores it. Arguments after `--` are
  refused.

### A coordinator on codex

```bash
hc-hive coord-start --engine codex [--model <codex model slug>]
```

Nobody has tried this on a real codex account yet. It is tested with the real codex 0.179 against a
stand-in API, in short sessions.

It does what the coordinator on Claude Code does: its place in the app, the rules and the style card,
the reminder lines, letters that wake it or join the turn that runs, drones of any engine under it, the
watch over them, and its conversation back after a core restart or a crash. Letters leave a draft in
the prompt alone and go to the thread on the screen, also after `/new` and `/resume`. Nothing is denied
to it: it runs in YOLO mode, as Claude Code's runs with skipped permissions.

- **Which engine.** `--engine` takes `claude` (the default) or `codex`. A lost coordinator comes back on
  its own engine without the flag. With another `--engine` it starts a new conversation and says so.
  After `hc kill`, a `coord-start` without the flag starts Claude Code. `HIVE_ENGINE` is for drones only.
- **Settings.** Without `--model` it runs on the account's default model; `HIVE_COORD_MODEL` is for
  Claude Code. `HIVE_COORD_EFFORT` is passed to codex as it is, and `HIVE_CODEX_RULES` names the owner's
  rules. The version check is the drones'. The account is `~/.codex`; `accounts.conf` is not consulted.
- **Context.** Past 80% of the model's window the end of a turn is held once, to have the state saved.
  `HIVE_COORD_WARN_TOKENS` in `hive.conf` sets another limit, in tokens. codex compacts at 90%, unless
  your codex config sets a lower limit: then lower the first one too. After a compaction the
  coordinator gets its rules and the board again.

What it lacks beside the coordinator on Claude Code:

- Remote Control: `--remote-control` is ignored with a message. Coordinators on other computers cannot
  write to it either.
- Arguments after `--` are refused.
- Claude Code's skills, plugins and MCP servers. It has what your codex config gives it.
- Control over the summary of a compaction. OpenAI's own provider compacts on its side and takes no
  instructions, so what must survive has to be saved when the turn is held. With any other provider
  codex asks the model for the summary, and hc-hive's list of what to keep goes into that request. The
  list is read when the coordinator starts.
- The board of a new coordinator beside running drones comes with its first prompt or letter, not at the
  start.
- A letter looks like a message of yours on the screen (`› HIVE-MAIL …`).
