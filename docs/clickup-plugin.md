# hive-clickup — ClickUp task tracking as an external plugin

`hive-clickup` is hive's ClickUp task tracking (`skill/SKILL.md`, "Task tracking in ClickUp"). It is a
plugin executable speaking exec protocol v1 (`docs/plugin-protocol.md`), built from
`cmd/hive-clickup` and released as its own artifact (`hive-clickup_linux_amd64`); it is never linked
into `hive`.

## Enabling it on a machine

1. Put the binary where hive finds it: `$HIVE_DIR/plugins/bin/hive-clickup`, or `hive-clickup` on
   `PATH`.
2. Name it in `$HIVE_DIR/hive.conf`: `HIVE_PLUGINS=clickup` (with other plugins: comma separated).
3. Keep `$HIVE_DIR/clickup/config` and `taxonomy.tsv` as they are. Tracking is on once the config
   exists; without it the plugin answers as off (a brief needs no `ClickUp:` line, `hive ct` says
   tracking is off, the sync does nothing).
4. `hive install` renders `hive-clickup-sync.service/.timer` (every 15 min) from the plugin's
   manifest, over an older unit of the same name.

Every file under `$HIVE_DIR/clickup/` keeps its format: `registry.tsv`, `registry.full`,
`sync.state`, `sync.failed`, `sync.retry`, `sync.log`, `sync.lock`, `decision.last`,
`decision.lock`, `decision-info.state`, `starts/`: the formats of the bash-era scripts, so state
written by them is taken over as it is. One item of the plugin's own: `gate/<front>.<drone>.json`, the gate's hand-over to the start writes (see
below), removed as the start writes begin.

## What the plugin does

| Where | What |
|---|---|
| brief gate (`hive task`) | the brief's `ClickUp:`, `Modules:`, `Impact:` and `Collision checked:` lines; the task must exist, be open, belong to the front and have one area; collisions with tasks in progress and with the drones at work; ClickUp down = pass with a warning; `HIVE_NO_CLICKUP=1` passes on purpose. A read-only brief (its `Rules:` name a `read_only_rules` block, as hive parsed them) skips collisions. |
| `task.assigned` | the start writes: modules, early status → `status_start`, the start comment, a note on each task collided with; what ClickUp does not take within the gate's 10 s budget goes to `starts/` for the sync. |
| `drone.turn_ended` | the sync, then `ClickUp <outcome>` in the turn letter's subject. |
| `drone.moved` | the task's front tag follows the drone, with a comment. |
| `drone.moved`, `drone.renamed` | the sync goes on knowing the drone's report, so it is not applied twice. |
| job `sync` | `hive plugin run clickup sync`: reports to their tasks, the queued start writes replayed before them, and the full cache refresh when it is due. |
| slot `coord.creed` | under `hc-hive`: how the coordinator works with tasks and decisions (the classic hive has it in its own rules) |
| `hive ct …` | every subcommand of `skill/SKILL.md`, `decision` included. |

The gate and the start writes run in two processes (`brief-check`, then `task.assigned` once hive
installed the brief): a check hive itself refuses afterwards (boundaries) must leave no comment on
ClickUp. The gate therefore writes its result to `clickup/gate/<front>.<drone>.json` (the task as
it read it, the settled collisions and the end of the budget), and the event takes it. A record that
does not match the drone's new `meta.json` or is older than 5 minutes is not used.

Under `hc-hive` every command is `hc-hive ct …`, and the texts of the plugin say so.

## Configuration keys of the plugin

| Key / variable | Where | Meaning |
|---|---|---|
| `desc_sections` | `clickup/config` | the sections a task's description is written in, `\|`-separated; default `Problem\|Findings\|Next step\|Report`; a site writing in Polish sets `Problem\|Ustalenia\|Następny krok\|Raport`. |
| `HIVE_REPORT_ARCHIVE` | `hive.conf` | when set, a report comment names the archived path and the live one: `report: <archive> (until archived: <live>)`. |
| `HIVE_CLICKUP_API` | environment | the API's base URL; default `https://api.clickup.com/api/v2`. Tests point it at the fake. |
| `HIVE_TEST_TODAY` | environment | tests only: the date of a decision's "Coordinator's addition" heading. |

The `Rules:` keyword (or a site's own, e.g. `Granice:`) is not the plugin's business: hive parses the brief's
boundary blocks with the machine's own vocabulary and hands the names to the gate.

## Tests

- `tests/clickup/test-clickup.sh` runs against a stage (`tests/run-all.sh clickup`, or
  `HIVE_SKILL_DIR=<stage>`): it builds `hive-clickup` and the fake ClickUp server
  `tests/clickup/fakecu` (`internal/clickupfake`) and drives hive and the plugin through them.
- `plugins/clickup/parity_*_test.go`: the library-level cases that need no binary (the retry guard,
  the catch-up racing a slow full refresh).
