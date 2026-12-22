# Drone engines

A drone runs Claude Code unless `--engine` (or `HIVE_ENGINE`) says otherwise. The swarm around it
stays the same for every engine: the tab, `brief.md` and `report.md`, mail, `hive status`,
`hive wait`, `revive`, `move` and `kill`. An engine other than Claude Code needs a model:
`--model`, or `HIVE_<ENGINE>_MODEL` in `hive.conf`.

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
  drone that ended without a report for its brief.
- Nothing is typed into its prompt. A plugin in the drone's opencode hands over the brief, once,
  whatever restarts in between. It announces loud letters in the session with a message of its own,
  also in the middle of a turn: one line for all that arrived together, and possibly a second time
  after a crash. Quiet letters wait in the mailbox, as for a Claude Code drone.
- `hc-hive task` records the three settings above with the drone, from its environment or
  `hive.conf`, and they hold for every later start of it. opencode takes them only at its start: a
  task that finds them changed while the drone runs is refused. `hc kill` the drone, then give the
  task again.
- A drone whose brief did not get in (an unknown model, say) reports it. `hc-hive revive` tries the
  same again; for another model or brief, `hc kill` it and give it the task anew.
- `hc-hive task` for a drone that ended keeps its engine and model unless `--engine` says otherwise.
  A running drone's model cannot be changed: another `--model` is refused.
- `hc-hive task` and `hc-hive revive` write hc-hive's plugins to `$HIVE_DIR/engines/opencode/`; there
  is no install step. A core restart starts the drone with the plugins as they are.
- `--account`, `--force` and `--remote-control` belong to Claude Code: hc-hive says that it ignores
  them. Arguments after `--` are refused.
- hc-hive has no codex drones yet.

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
