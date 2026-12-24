# hive plugin protocol, version 1

hive is extended by plugins. A plugin is either compiled into the `hive` binary or an external
executable named `hive-<name>`. Both kinds implement the same internal interfaces
(`internal/plugin`), so the core never knows which kind it talks to. This document is the reference
for external plugins: the exec protocol, the events, the jobs and the text slots.

A plugin written in Go imports `github.com/jmcjm/Hivemind/pkg/hiveplugin`: it holds every message
type below and `Serve`, which answers the ops. The package depends on the standard library only.
Any other language works as well: the protocol is JSON on stdin and stdout.
`tests/plugins/hive-echo` is a complete plugin in 90 lines of POSIX shell.

## Enabling a plugin

```
# $HIVE_DIR/hive.conf
HIVE_PLUGINS=clickup,slack
```

A name resolves to a compiled-in plugin first, then to an executable `$HIVE_DIR/plugins/bin/hive-<name>`,
then to `hive-<name>` on `PATH`. A plugin name is `[a-z][a-z0-9_-]{0,31}`.

Only plugins named in `HIVE_PLUGINS` take part in brief gates, events, jobs and text slots. Any other
`hive-<x>` found in `$HIVE_DIR/plugins/bin` or on `PATH` is reachable as the command `hive x`
(git style) and receives nothing else. A stray binary on `PATH` never sees a brief or an event.

`hive plugin list` shows the enabled plugins, what each offers, the ones that failed to load, and
the command-only executables. `hive plugin manifest <name>` prints a manifest as the plugin answers
it now.

## Invocation

hive runs an external plugin as

```
hive-<name> hive-plugin <op> [arg]
```

- **stdin**: one JSON object, the request of the op.
- **stdout**: one JSON object, the reply (raw text for `text`; nothing for `job`).
- **exit status 0**: the reply is valid. Any other status is a failed op. The first line of stderr
  is quoted in hive's message.
- **environment**: hive's own, plus
  - `HIVE_DIR`: the swarm's directory;
  - `HIVE_BIN`: the running hive binary, for calls back (`$HIVE_BIN send`, `$HIVE_BIN state --json`);
  - `HIVE_PLUGIN`: the plugin's name;
  - `HIVE_PLUGIN_PROTOCOL`: `1`;
  - `HIVE_JOB`: the job's name (op `job` only).
- **process group**: each op runs in a process group of its own. When an op runs out of time, hive
  sends SIGTERM to the whole group, then SIGKILL 2 s later.
- Unknown members in a request must be ignored: later minor additions add members, never change
  them. A change that breaks a plugin raises the protocol number.

Every first argument other than `hive-plugin` is a command line typed by a human (see
[Commands](#commands)).

## Ops

| Op | Request (stdin) | Reply (stdout) | Timeout: default / cap |
|---|---|---|---|
| `manifest` | `{"protocol":1}` | Manifest | 5 s |
| `brief-check` | BriefCheck | BriefVerdict | 15 s / 15 s |
| `event` | Event | EventReply | 30 s / 120 s |
| `job <name>` | `{"protocol":1,"job":"<name>"}` | — (output goes to the journal) | the job's `timeout`, default 15 min |
| `text <slot>` | TextRequest | raw text | 5 s / 10 s |

A plugin sets its own timeouts in its manifest (`timeouts`), as Go durations; hive caps them.

### manifest

```json
{
  "protocol": 1,
  "name": "slack",
  "version": "2.0.1",
  "capabilities": ["command", "gate", "event", "job", "text"],
  "commands": ["slack"],
  "jobs": [{"name": "watch", "calendar": ["Mon..Fri *-*-* 07..15:00/10:00"], "timeout": "6m"}],
  "events": ["task.assigned", "drone.turn_ended", "drone.moved"],
  "text_slots": ["coord.creed", "skill.doc"],
  "mail_labels": {"SLACK:": "SLACK"},
  "timeouts": {"gate": "12s", "event": "120s", "text": "3s"},
  "gate_failure": "refuse"
}
```

| Member | Meaning |
|---|---|
| `protocol` | must be `1`; a plugin naming another protocol is not loaded |
| `name` | must equal the name hive resolved it by |
| `capabilities` | `command`, `gate`, `event`, `job`, `text`; a capability not listed is never used |
| `commands` | top-level commands the plugin provides; default: its own name |
| `jobs` | periodic jobs: `name`, systemd `calendar` expressions, `timeout` |
| `events` | the events it wants; it receives no others |
| `text_slots` | the slots it contributes to |
| `mail_labels` | subject prefix of its letters → the label the coordinator's doctrine knows it by |
| `timeouts` | `gate`, `event`, `text` |
| `gate_failure` | what a failed brief check means: `refuse` (default) or `warn` |

hive keeps the manifest in `$HIVE_DIR/plugins/cache/<name>.json` and asks again only when the
executable's size or mtime changes, so an ordinary hive command runs no plugin process.

### brief-check (gate)

`hive task <drone> <brief>` asks every gate before it installs the brief, in `HIVE_PLUGINS` order.

Request:

```json
{
  "protocol": 1,
  "drone": "kafka",
  "front": "default",
  "brief": "# Fix the consumer\nRules: repo review\nClickUp: 86c1abc\nModules: billing\n…",
  "rules": ["repo", "review"],
  "meta": {"name": "kafka", "pane_id": "w1:p5", "clickup_task": "86c0zzz"}
}
```

- `brief` is the text as the coordinator wrote it: boundary blocks not yet expanded, reporting
  protocol not yet appended.
- `rules` are the block names its directive lines name, parsed by hive with the machine's own
  vocabulary (`Rules:`, or `Granice:` where `HIVE_RULES_KEYWORDS` says so). No plugin parses
  directives itself.
- `meta` is the drone's `meta.json`.

Reply:

```json
{
  "verdict": "pass",
  "message": "",
  "meta": {"clickup_task": "86c1abc", "modules": "billing", "impact": "none"},
  "report_protocol": "## ClickUp\ntask: 86c1abc\nstatus: <done|testing|…>\n…"
}
```

| `verdict` | Effect |
|---|---|
| `pass` | installed |
| `warn` | installed; `task: warning — <message>` on stderr |
| `refuse` | not installed: `hive: brief refused: <message>`, exit 1; the drone keeps its current brief |

- The first refusal ends the check; later gates are not asked.
- `meta` keys are written into `meta.json` once the brief is installed. Keys are top-level strings.
  Keys hive writes itself (`name`, `pane_id`, `session_id`, `transcript_path`, `cwd`, `account`,
  `tmp`, `tab_id`, `home_workspace_id`, `workspace_id`, `adopted`, `engine`, `model`, `ctx_limit`)
  are never taken from a plugin: each is dropped with a warning (`Host.MetaSet` refuses them).
  A new plugin prefixes its keys with `<name>_`; keys that already live on machines (`clickup_task`,
  `modules`, `impact`) stay as they are.
- `report_protocol` is appended after hive's reporting protocol. `{report}` in it becomes the path
  of the drone's `report.md`.
- A check that fails (exit status ≠ 0, no answer within the timeout, an unreadable reply, an unknown
  verdict) refuses the brief: `plugin <name> could not check the brief: … (HIVE_SKIP_GATES=<name>
  tasks without it)`. With `"gate_failure":"warn"` the brief is installed with a warning instead.
  A plugin that must pass when its own backend is down (ClickUp unreachable) answers `warn` itself
  and keeps `gate_failure` at `refuse`: a crashed gate then still stops briefs.
- An enabled plugin that does not load refuses every brief while it may be a gate (its last cached
  manifest lists `gate`, or no manifest was ever cached).
- `HIVE_SKIP_GATES=<name>[,<name>]` in the environment or `hive.conf` skips those gates: the way out
  for a coordinator who must task a drone while a plugin is broken.

### event

Request:

```json
{
  "protocol": 1,
  "event": "drone.turn_ended",
  "front": "default",
  "drone": {"name": "kafka", "front": "default", "dir": "/home/u/.herdr-hive/drones/kafka",
            "meta": {"name": "kafka", "clickup_task": "86c1abc"}},
  "report": {"path": "/home/u/.herdr-hive/drones/kafka/report.md", "exists": true,
             "mtime": 1797644152, "status": "DONE", "written": true},
  "data": {"kind": "done", "subject": "finished a turn (report: DONE)"}
}
```

- `report.status` is the word of the report's first `^STATUS:` line; `report.written` is true when
  the report is newer than `brief.md`, so it answers the current task.
- Members are serialised in a stable order (map keys sorted).

Reply: `{"note":"<text>","warning":"<text>"}`, both optional. Only `drone.turn_ended` uses the note;
whitespace in it is folded to single spaces. An empty reply (`{}` or nothing) adds no note. The
warning is for a handler that did its work only in part (ClickUp queues the start writes it had no
time for): a command prints each of its lines as `hive: plugin <n>: <line>` on stderr, a hook drops
it. stderr of a successful op is never shown, so this is the way to tell the user.

A failed handler is a warning on stderr in a command (`hive: plugin <n>: event <e>: …`) and silent in
a hook. An event never fails or delays the command that reported it beyond the handler's timeout.

## Events

| Event | When | `data` |
|---|---|---|
| `drone.spawned` | `spawn`, `revive`, and the restart inside `move`, after the agent started | `resumed`, `engine`, `cwd`, `account` |
| `task.assigned` | `task`, once `brief.md` is installed and before the task is typed into the drone | `brief` (path), `title` |
| `drone.turn_ended` | the drone's Stop hook, every engine (`hive hook drone-ping done`, `hive hook drone-event turn`) | `kind`, `subject` |
| `drone.decision` | the drone's Notification hook (a dialog that needs an answer) | `message` |
| `drone.moved` | `move`, once the drone's files are in the new front | `from`, `to`, `live` |
| `drone.killed` | `kill`; `prune` for each dead drone it removes | `state`, `purged`, `report_archive` (kill), `pruned` (prune) |
| `drone.renamed` | `rename` | `old`, `new` |
| `mail.read` | `inbox` consumed a letter that asked for a receipt (`"receipt"` other than `none`/false/empty) | `mailbox`, `path` (in the archive), `letter` (the whole letter) |

`drone.killed` carries the drone as it was before it was closed: for a dead or purged drone its
directory is already gone when the plugin runs. `mail.read` has no `drone` and no `report`.

### The turn letter

A drone's Stop hook must return at once. When any enabled plugin wants `drone.turn_ended`, the hook
starts a detached follow-up (`hive hook _drone-turn`, a session of its own). The follow-up runs every
plugin's handler side by side, all within 120 s, then sends the turn letter with the notes inside its
subject's parenthesis, in `HIVE_PLUGINS` order:

```
finished a turn (report: DONE, ClickUp 86c1abc → done ✓, slack posted)
```

Without such a plugin the letter goes out from the hook itself, as before. The subject's start is
a protocol the coordinator's watcher reads (`kind` done with `(report: no report` is quiet mail),
so notes are only ever appended.

A decision's letter (`needs a decision`) is sent at once; `drone.decision` reaches the plugins from a
detached follow-up afterwards, and its notes are not used. A muted drone (`.mute`) sends nothing and
tells no plugin.

## Jobs

A job is a periodic task of a plugin: a watcher that mails the coordinator, a sync.

- `hive install` renders `hive-<plugin>-<job>.service` and `.timer` into the user's systemd directory
  for every job of every enabled plugin, and enables the timers. The service runs
  `%h/.claude/skills/hivemind/hive plugin run <plugin> <job>`. Each unit's first line is
  `# hive plugin job <plugin> <job>`; a later install removes the units of a job that is gone (its
  plugin disabled, the job dropped from its manifest), but keeps those of a plugin that merely
  failed to load.
- `hc-hive install` does the same for the plugins in hc-hive's own `hive.conf`, with units named
  `hc-hive-<plugin>-<job>` that run `%h/.local/bin/hc-hive plugin run <plugin> <job>` and start with
  `# hc-hive plugin job <plugin> <job>`. A plugin enabled for both hives runs its jobs twice.
- `HIVE_JOB_<PLUGIN>_<JOB>_CALENDAR` (upper case, `-` as `_`) overrides a job's calendar on a
  machine; several expressions are separated by `;`.
- `hive plugin run <plugin> <job>`:
  - takes `flock -n` on `$HIVE_DIR/<plugin>/.job-<job>.lock` (the directory is created mode 700); a
    run that finds it held prints `plugin run: <plugin> <job> is still running — this run skipped`
    and exits 0;
  - runs `hive-<plugin> hive-plugin job <job>` with stdout and stderr going to the journal;
  - ends it after its `timeout` (SIGTERM to its process group, SIGKILL 2 s later) and exits 124;
  - otherwise exits with the job's own status.
- A job mails through `hive send` (`HIVE_DRONE=<identity> $HIVE_BIN send coord <subject> --body
  <body>`, or `hiveplugin.Send`). `hive send` exits non-zero when any target was not delivered: a
  job advances its own markers only after a successful send, so a failed one is retried next run.
- A job keeps its state under `$HIVE_DIR/<plugin>/`, mode 700 where it holds message text.

## Text slots

A slot is text hive puts in front of a drone or the coordinator. Each slot is the core text, the
site's file `$HIVE_DIR/text/<slot>.md` (chezmoi-managed per machine profile), then each enabled
plugin's text, in `HIVE_PLUGINS` order, separated by blank lines.

| Slot | Where it goes |
|---|---|
| `drone.system_prompt` | appended to every drone's swarm protocol at spawn |
| `drone.disallowed_tools` | tools (comma or line separated) added to the drone's deny list at spawn |
| `brief.report_protocol` | appended after the reporting protocol of every brief (`{report}` = the report path); the site file replaces hive's own block instead |
| `brief.footer` | appended after the footer of every brief |
| `coord.creed` | appended to the coordinator's rules on SessionStart re-injection; `HIVE_CREED_MODE=replace` lets the site file replace hive's rules; the closing order to re-read the owner's `CLAUDE.md` names the first rule of the creed in force that names `CLAUDE.md`. In `hc-hive` the rules are part of the coordinator's system prompt, and are printed after a compaction only when they changed since the session started |
| `coord.compact_brief` | appended to what the coordinator's PreCompact hook asks the summary to keep |
| `skill.doc` | written by `hive install` to `SKILL.local.md` next to `SKILL.md`; in `hc-hive`, the end of `hc-hive guide` |

Request: `{"protocol":1,"slot":"<slot>","drone":"<name>","front":"<front>"}` (`drone` and `front`
where the text is for one). Reply: the text, raw, on stdout. A failed or empty answer contributes
nothing.

## Commands

`hive <command> args…` runs the plugin providing `<command>` with its stdin, stdout and stderr, and
exits with its exit status:

- when `<command>` is the plugin's own name: `hive-<name> args…` (git style);
- otherwise: `hive-<name> <command> args…`, so one executable can serve several commands.

hive parses none of the arguments after the command name: `--front` there belongs to the plugin.
`hive --front <f> <command> …` is hive's: the front is resolved as for any command and exported in
`HIVE_FRONT`, and the plugin's arguments start after the command name. A plugin command never shadows a built-in one.

Tab completion is forwarded as cobra's request: `hive-<name> __completeNoDesc <args…> <word>`.
The plugin prints one candidate per line, then `:<directive>` (cobra's
`ShellCompDirective`, `4` = no file completion). Anything else, or no answer within 5 s, offers no
candidates.

## Reading the swarm

`hive state --json` (`hiveplugin.State` in Go) prints every front, its coordinator pane and
description, and every drone with its `meta.json`, live status, mute and kill markers, brief
(path, mtime, title) and report (path, mtime, `STATUS:` word, written). `herdr_reachable` false means
herdr could not be asked: every drone then reads as dead, and a plugin must not act on that.

## Compiled-in plugins

A compiled-in plugin implements `plugin.Plugin` (`Name`, `Manifest`) and the capability interfaces
of `internal/plugin` (`Commander`, `BriefGate`, `EventSink`, `JobRunner`, `TextSource`), and registers
itself with `plugin.Register` from an `init` function. It still has to be listed in `HIVE_PLUGINS`.
It gets the core through `plugin.Host`: `Send`, `State`, `MetaSet`, `Config` (its file
`$HIVE_DIR/<name>/config`), `Paths`, `Log`.
