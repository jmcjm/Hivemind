# hive-clickup — ClickUp task tracking as an external plugin

`hive-clickup` is the Go form of the bash `skill/clickup.sh` and `skill/clickup-sync.sh`. It is a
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
   manifest. It replaces the bash era's unit of the same name.

Every file under `$HIVE_DIR/clickup/` keeps its format: `registry.tsv`, `registry.full`,
`sync.state`, `sync.failed`, `sync.retry`, `sync.log`, `sync.lock`, `decision.last`,
`decision.lock`, `decision-info.state`, `starts/`. A bash and a Go version can take turns on one
machine. One new item: `gate/<front>.<drone>.json`, the gate's hand-over to the start writes (see
below), removed as the start writes begin.

## What the plugin does

| Where | What |
|---|---|
| brief gate (`hive task`) | the brief's `ClickUp:`, `Modules:`, `Impact:` and `Collision checked:` lines; the task must exist, be open, belong to the front and have one area; collisions with tasks in progress and with the drones at work; ClickUp down = pass with a warning; `HIVE_NO_CLICKUP=1` passes on purpose. A read-only brief (its `Rules:` name a `read_only_rules` block, as hive parsed them) skips collisions. |
| `task.assigned` | the start writes: modules, early status → `status_start`, the start comment, a note on each task collided with; what ClickUp does not take within the gate's 10 s budget goes to `starts/` for the sync. |
| `drone.turn_ended` | the sync, then `ClickUp <outcome>` in the turn letter's subject. |
| `drone.moved` | the task's front tag follows the drone, with a comment. |
| job `sync` | `hive plugin run clickup sync`: the bash `clickup-sync.sh`. |
| `hive ct …` | every bash subcommand, `decision` included. |

The gate and the start writes run in two processes (`brief-check`, then `task.assigned` once hive
installed the brief): a check hive itself refuses afterwards (boundaries) must leave no comment on
ClickUp. The gate therefore writes its result to `clickup/gate/<front>.<drone>.json` (the task as
it read it, the settled collisions and the end of the budget), and the event takes it. A record that
does not match the drone's new `meta.json` or is older than 5 minutes is not used.

## Configuration keys added in the Go version

| Key / variable | Where | Meaning |
|---|---|---|
| `desc_sections` | `clickup/config` | the sections a task's description is written in, `\|`-separated; default `Problem\|Findings\|Next step\|Report`. fkwt: `Problem\|Ustalenia\|Następny krok\|Raport` (replaces `clickup.sh.patch`). |
| `HIVE_REPORT_ARCHIVE` | `hive.conf` | when set, a report comment names the archived path and the live one: `report: <archive> (until archived: <live>)` (replaces `clickup-sync.sh.patch`). |
| `HIVE_CLICKUP_API` | environment | the API's base URL; default `https://api.clickup.com/api/v2`. Tests point it at the fake. |
| `HIVE_TEST_TODAY` | environment | tests only: the date of a decision's "Coordinator's addition" heading. |

The `Rules:` keyword (fkwt: `Granice:`) is no longer the plugin's business: hive parses the brief's
boundary blocks with the machine's own vocabulary and hands the names to the gate.

## Tests

- `tests/clickup/test-clickup.sh` runs against the bash skill (default) or a Go stage
  (`tests/clickup/run-go.sh`, or `HIVE_SKILL_DIR=<stage>`): in Go mode it builds `hive-clickup` and
  the fake ClickUp server `tests/clickup/fakecu` (`internal/clickupfake`, the port of
  `fake-bin/curl`) and drives the same assertions.
- `plugins/clickup/parity_*_test.go`: the library-level cases the bash suite reached by sourcing
  `clickup.sh` (the retry guard, the catch-up racing a slow full refresh).
