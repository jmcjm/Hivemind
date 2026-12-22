# Hive panel for the Herdr app

A read-only panel that shows both hives on this machine: hc-hive (`~/.hc-hive`) and today's
TUI hive (`~/.herdr-hive`).

- **Accounts**: every enabled account from `accounts.conf` with its weekly usage and reset from
  `usage-cache.json`, under it each per-model weekly limit (`model_weeks`, e.g. `week (Fable)`)
  with its reset when that differs from the all-models week, the age of that measurement (red when older than `max_age`), and `next:`,
  the account a spawn would take. The pick is the row `hive accounts` marks SELECTED, so it is the
  same ranking; `hive accounts` without flags reads the cache and never measures.
- **Fronts**: for each front of both hives, the coordinator's unread letters (files in
  `mail/coord/`) and its drones with their report state (no report, DONE, BLOCKED, FAILED, from
  the STATUS line of `report.md`).
  - hc-hive drones come from `hc-hive state --json`, with the live status taken from the core's
    terminals. A dead drone shows `killed` when hc-hive marked it so, `gone` when it ended after
    writing a report, `crashed` when it ended without one. Click a live drone to focus it.
  - TUI drones come from their files only (`.killed`, `report.md`): their live status would need
    `hive state --json`, which asks the TUI about every pane and takes seconds.
  - Finished drones stay listed for two hours; killed ones are counted on one line.
- **Gate** (right under Accounts): open windows (a who whose last `gate.log` record is ENTER) against
  `HIVE_GATE_CAPACITY` from `hive.conf`, and the queue from `gate.queue`.

It reloads when a coordinator mailbox or an hc-hive drone folder changes, when a drone terminal
starts or ends, and every 30 s while the window is visible. It writes nothing, sends no mail and
starts or kills nothing.

## Install

`hc-hive install` writes the panel to `~/.config/herdr-app/mods/hive`, if the app has been started
once, and leaves files you edited as they are. By hand, from a clone:

```sh
cp -r app/hive ~/.config/herdr-app/mods/hive
herdr-app check ~/.config/herdr-app/mods/hive
```

`mod.json` docks nothing by itself. Open it from the command palette ("Hive panel"), or give it
a place in a personal layout: clone the shipped one and add a block, for example under the
agents list in the sidebar:

```sh
herdr-app do layout.clone '{"name":"main","as":"hive"}'
```

then, in `~/.config/herdr-app/layouts/hive.json`, append to the `sidebar-lists` column's children:

```json
{ "id": "hive", "type": "block", "size": { "weight": 1 }, "content": { "mod": "hive" } }
```

## Remove

Switch back to the old layout (`ctrl-shift-l` or `herdr-app do layout.switch '{"name":"main"}'`),
then delete `~/.config/herdr-app/layouts/hive.json` and `~/.config/herdr-app/mods/hive`.
