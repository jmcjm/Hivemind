# Hive panel for the Herdr app

A read-only panel that shows both hives on this machine: hc-hive (`~/.hc-hive`) and today's
TUI hive (`~/.herdr-hive`).

- **Accounts**: every enabled account from `accounts.conf`, three lines each, from `usage-cache.json`:
  - the name, a `next` badge on the account a spawn would take, and the weekly usage. The pick is the
    row `hc-hive accounts` marks SELECTED, so it is the same ranking; `hc-hive accounts` without flags reads
    the cache and never measures. When the pick is unknown there is no badge, and a failed
    `hc-hive accounts` shows its reason in the error row at the bottom;
  - a usage bar, with a tick at `week_threshold` when that is below 100%;
  - the weekly reset, `full until …`, `over its N% threshold` or `never measured`, then
    `refresh failed` when the last measurement failed; on the right the per-model weekly limits
    (`model_weeks`, e.g. `Fable 3%`).

  Red marks only a full account, one over its threshold, and a model at 100%. A limit whose reset has
  passed since the measurement counts as 0%, as in `hc-hive accounts`. The header shows the age of the
  measurements, or the `oldest` one when they differ; it turns yellow from 24 hours, or when an
  account's last measurement failed.
- **Fronts**: for each front of both hives, the coordinator's unread letters (files in
  `mail/coord/`) and its drones with their report state (no report, DONE, BLOCKED, FAILED, from
  the STATUS line of `report.md`).
  - hc-hive drones come from `hc-hive state --json`, with the live status taken from the core's
    terminals. A dead drone shows `killed` when hc-hive marked it so, `gone` when it ended after
    writing a report, `crashed` when it ended without one. One on another machine (`task --on`) has the
    machine beside its name, and is `unknown` while that does not answer. Click a live drone to focus it.
  - TUI drones come from their files only (`.killed`, `report.md`): their live status would need
    `hive state --json`, which asks the TUI about every pane and takes seconds.
  - Finished drones stay listed for two hours; killed ones are counted on one line.
- **Gate** (right under Accounts): open windows (a who whose last `gate.log` record is ENTER) against
  `HIVE_GATE_CAPACITY` from `hive.conf`, and the queue from `gate.queue`.

Accounts, gate and settings are read from `~/.hc-hive`, or from `~/.herdr-hive` while
[they are still there](../../docs/migrating.md).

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
