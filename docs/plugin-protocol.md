# The plugin protocol of hc-hive, version 1

`hc-hive` is extended by plugins: executables named `hive-<name>`. This document is the reference for writing one: the
exec protocol, the events, the jobs and the text slots.

A plugin written in Go imports `github.com/jmcjm/Hivemind/pkg/hiveplugin`: it holds every message
type below and `Serve`, which answers the ops. The package depends on the standard library only.
Any other language works as well: the protocol is JSON on stdin and stdout.
`tests/plugins/hive-echo` is a complete plugin in 90 lines of POSIX shell. Two plugins come with `hc-hive`:
[ClickUp](clickup-plugin.md) and [Slack](slack-plugin.md).

## Enabling a plugin

```
# $HIVE_DIR/hive.conf
HIVE_PLUGINS=clickup,slack
```

A name resolves to the executable `$HIVE_DIR/plugins/bin/hive-<name>`, then to `hive-<name>` on `PATH`. A plugin name is
`[a-z][a-z0-9_-]{0,31}`. A `hive-<x>` that `HIVE_PLUGINS` does not name is never run. `hive-<name> hive-plugin manifest`
prints what a plugin offers.

## Invocation

hc-hive runs a plugin as

```
hive-<name> hive-plugin <op> [arg]
```

- **stdin**: one JSON object, the request of the op.
- **stdout**: one JSON object, the reply (raw text for `text`; nothing for `job`).
- **exit status 0**: the reply is valid. Any other status is a failed op. The first line of stderr
  is quoted in hc-hive's message.
- **environment**: hc-hive's own, plus
  - `HIVE_DIR`: the swarm's directory;
  - `HIVE_BIN`: the running hc-hive, for calls back (`$HIVE_BIN send`, `$HIVE_BIN state --json`);
  - `HIVE_PLUGIN`: the plugin's name;
  - `HIVE_PLUGIN_PROTOCOL`: `1`;
  - `HIVE_JOB`: the job's name (op `job` only).
- **process group**: each op runs in a process group of its own. When an op runs out of time, hc-hive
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

A plugin sets its own timeouts in its manifest (`timeouts`), as Go durations; hc-hive caps them.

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
  "timeouts": {"gate": "12s", "event": "120s", "text": "3s"},
  "gate_failure": "refuse"
}
```

| Member | Meaning |
|---|---|
| `protocol` | must be `1`; a plugin naming another protocol is not loaded |
| `name` | must equal the name hc-hive resolved it by |
| `capabilities` | `command`, `gate`, `event`, `job`, `text`; a capability not listed is never used |
| `commands` | top-level commands the plugin provides; default: its own name |
| `jobs` | periodic jobs: `name`, systemd `calendar` expressions, `timeout` |
| `events` | the events it wants; it receives no others |
| `text_slots` | the slots it contributes to |
| `timeouts` | `gate`, `event`, `text` |
| `gate_failure` | what a failed brief check means: `refuse` (default) or `warn` |

hc-hive keeps the manifest in `$HIVE_DIR/plugins/cache/<name>.json` and asks again only when the
executable's size or mtime changes, so an ordinary hc-hive command runs no plugin process.

### brief-check (gate)

`hc-hive task <drone> <brief>` asks every gate before it installs the brief, in `HIVE_PLUGINS` order.

Request:

```json
{
  "protocol": 1,
  "drone": "kafka",
  "front": "default",
  "brief": "# Fix the consumer\nRules: repo review\nClickUp: 86c1abc\nModules: billing\n…",
  "rules": ["repo", "review"],
  "meta": {"name": "kafka", "role": "drone", "clickup_task": "86c0zzz"}
}
```

- `brief` is the text as the coordinator wrote it: boundary blocks not yet expanded, reporting
  protocol not yet appended.
- `rules` are the block names its directive lines name, parsed by hc-hive with the machine's own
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
| `refuse` | not installed: `hc-hive: brief refused: <message>`, exit 1; the drone keeps its current brief |

- The first refusal ends the check; later gates are not asked.
- `meta` keys are written into `meta.json` once the brief is installed. Keys are top-level strings.
  Keys hc-hive writes itself, or a classic hive wrote (`name`, `session_id`, `transcript_path`, `cwd`, `account`, `engine`,
  `model`, `effort`, `role`, `terminal`, `argv`, `prompt`, `task`, `pane_id`, `ctx_limit` and more), are never taken from a
  plugin.
  A new plugin prefixes its keys with `<name>_`; keys that already live on machines (`clickup_task`,
  `modules`, `impact`) stay as they are.
- `report_protocol` is appended after hc-hive's reporting protocol. `{report}` in it becomes the path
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
  "drone": {"name": "kafka", "front": "default", "dir": "/home/u/.hc-hive/drones/kafka",
            "meta": {"name": "kafka", "clickup_task": "86c1abc"}},
  "report": {"path": "/home/u/.hc-hive/drones/kafka/report.md", "exists": true,
             "mtime": 1797644152, "status": "DONE", "written": true},
  "data": {"kind": "done", "subject": "turn ended (report: DONE)"}
}
```

- `report.status` is the word of the report's first `^STATUS:` line; `report.written` is true when
  the report is newer than `brief.md`, so it answers the current task.
- Members are serialised in a stable order (map keys sorted).

Reply: `{"note":"<text>","warning":"<text>"}`, both optional. Only `drone.turn_ended` uses the note;
whitespace in it is folded to single spaces. An empty reply (`{}` or nothing) adds no note. The
warning is for a handler that did its work only in part (ClickUp queues the start writes it had no
time for): a command prints each of its lines as `hc-hive: plugin <n>: <line>` on stderr, a hook drops
it. stderr of a successful op is never shown, so this is the way to tell the user.

A failed handler is a warning on stderr in a command (`hc-hive: plugin <n>: event <e>: …`) and silent in
a hook. An event never fails or delays the command that reported it beyond the handler's timeout.

## Events

| Event | When | `data` |
|---|---|---|
| `drone.spawned` | after a drone's agent started: `task`, `revive`, `adopt`, and the restart inside `move` and `rename` | `resumed`, `engine`, `cwd`, `account` |
| `task.assigned` | `task`, once `brief.md` is installed | `brief` (path), `title` |
| `drone.turn_ended` | the end of a drone's turn, on every engine | `kind`, `subject` |
| `drone.moved` | `move`, once the drone's files are in the new front | `from`, `to`, `live` |
| `drone.renamed` | `rename`, once the drone has its new name | `old`, `new`, `live` |

### The turn letter

A drone's Stop hook must return at once. When any enabled plugin wants `drone.turn_ended`, the hook
starts a detached follow-up, a session of its own. The follow-up runs every plugin's handler side by side, all within
120 s, then sends the turn letter with the notes inside its subject's parenthesis, in `HIVE_PLUGINS` order:

```
turn ended (report: DONE, ClickUp 86c1abc → done ✓, slack posted)
```

Without such a plugin the letter goes out from the hook itself. The subject's start is a protocol the coordinator's ear
reads (`kind` done with `(report: no report` is quiet mail), so notes are only ever appended.

## Jobs

A job is a periodic task of a plugin: a watcher that mails the coordinator, a sync.

- `hc-hive install` renders `hc-hive-<plugin>-<job>.service` and `.timer` into the user's systemd directory
  for every job of every enabled plugin, and enables the timers. The service runs
  `%h/.local/bin/hc-hive plugin run <plugin> <job>`. Each unit's first line is
  `# hc-hive plugin job <plugin> <job>`; a later install removes the units of a job that is gone (its
  plugin disabled, the job dropped from its manifest), but keeps those of a plugin that merely
  failed to load.
- `HIVE_JOB_<PLUGIN>_<JOB>_CALENDAR` (upper case, `-` as `_`) overrides a job's calendar on a
  machine; several expressions are separated by `;`.
- `hc-hive plugin run <plugin> <job>`:
  - takes `flock -n` on `$HIVE_DIR/<plugin>/.job-<job>.lock` (the directory is created mode 700); a
    run that finds it held prints `plugin run: <plugin> <job> is still running — this run skipped`
    and exits 0;
  - runs `hive-<plugin> hive-plugin job <job>` with stdout and stderr going to the journal;
  - ends it after its `timeout` (SIGTERM to its process group, SIGKILL 2 s later) and exits 124;
  - otherwise exits with the job's own status.
- A job mails through `hc-hive send` (`HIVE_DRONE=<identity> $HIVE_BIN send coord <subject> --body
  <body>`, or `hiveplugin.Send`). `hc-hive send` exits non-zero when any target was not delivered: a
  job advances its own markers only after a successful send, so a failed one is retried next run.
- A job keeps its state under `$HIVE_DIR/<plugin>/`, mode 700 where it holds message text.

## Text slots

A slot is text hc-hive puts in front of a drone or the coordinator. Each slot is the core text, the
site's file `$HIVE_DIR/text/<slot>.md`, then each enabled
plugin's text, in `HIVE_PLUGINS` order, separated by blank lines.

| Slot | Where it goes |
|---|---|
| `drone.system_prompt` | appended to every drone's swarm protocol when it starts |
| `brief.report_protocol` | appended after the reporting protocol of every brief (`{report}` = the report path); the site file replaces hc-hive's own block instead |
| `brief.footer` | appended after the footer of every brief |
| `coord.creed` | appended to the coordinator's rules, which are part of its system prompt; they are printed after a compaction only when they changed since the session started. `HIVE_CREED_MODE=replace` lets the site file replace hc-hive's rules |
| `coord.compact_brief` | appended to what the coordinator is asked to keep in the summary of a compaction |
| `skill.doc` | the end of `hc-hive guide` |

Request: `{"protocol":1,"slot":"<slot>","drone":"<name>","front":"<front>"}` (`drone` and `front`
where the text is for one). Reply: the text, raw, on stdout. A failed or empty answer contributes
nothing.

## Commands

`hc-hive <command> args…` runs the plugin providing `<command>` with its stdin, stdout and stderr, and
exits with its exit status:

- when `<command>` is the plugin's own name: `hive-<name> args…` (git style);
- otherwise: `hive-<name> <command> args…`, so one executable can serve several commands.

hc-hive parses none of the arguments after the command name: `--front` there belongs to the plugin.
`hc-hive --front <f> <command> …` is hc-hive's: the front is resolved as for any command and exported in
`HIVE_FRONT`, and the plugin's arguments start after the command name. A plugin command never shadows a built-in one.

## Reading the swarm

`hc-hive state --json` (`hiveplugin.State` in Go) prints every front, its coordinator's terminal and
description, and every drone with its `meta.json`, live status, whether it was killed, brief
(path, mtime, title) and report (path, mtime, `STATUS:` word, written). `herdr_reachable` false means that herdr-core could
not be asked: every drone then reads as dead, and a plugin must not act on that. `muted` is always false.
