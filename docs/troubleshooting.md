# Troubleshooting

The coordinator's table (dialogs, dead drones, revive, fronts) is in
[SKILL.md, Diagnostics](../skill/SKILL.md#diagnostics). This page covers what lands on your desk
rather than the coordinator's.

| Symptom | Cause | Fix |
|---|---|---|
| every drone `dead` right after a herdr update | new client, old server (`protocol_mismatch`) | `herdr status` says `restart_needed: yes`. When no drone is working, run `herdr server stop` (it ends every pane process), then start `herdr`, then run `hive install` again |
| no `HIVE-MAIL` wake-ups | the coordinator pane is not registered, or the coordinator hooks are missing from `~/.claude/settings.json` | `hive status` says `watch: NOT LISTENING`. Run `hive coord` in the coordinator's session, or `hive install` if the hooks are missing, then restart the session and run `hive inbox` |
| the unwatched-mail alert never shows | no desktop notifier, so the alert became a herdr toast that herdr dropped; or the notifier cannot reach a desktop session | install `notify-send` (libnotify). The alert waits `HIVE_UNWATCHED_GRACE` (5 min) first. `journalctl --user -u hive-sweep` shows each alert and says `NOT delivered` when the notifier failed |
| a desktop ping for every drone turn | herdr's own toasts or sounds | `[ui.toast] delivery = "off"` and `[ui.sound] enabled = false` in herdr's `config.toml`, then `herdr server reload-config` |
| the coordinator never compacts at 400k, or its guard never warns | it was started without `coord-settings.json`, for example by a bare `claude --resume` after a reboot | `/exit`, then run the command the `coord-start-alarm` warning printed: `hive --front <front> coord-start -- --resume <session id>` |
| `hive task` refuses: `brief has no boundaries` or `no boundary block for` | no `Rules:` line and no `## Boundaries` section, or a block missing from `~/.herdr-hive/rules/` | add the line or the section; the message lists the blocks that exist. See [configuration.md](configuration.md#boundary-blocks) |
| a drone waiting on its tests is reported as idle | the `/proc` scan worked but found no background shells: the tests run in the foreground or detached from the drone's Claude Code, or the drone runs another engine (no scan) | `hive peek <drone>`. `journalctl --user -u hive-sweep` says `waits on N background shell(s)` when shells are found. A failing scan never reports a drone idle: it keeps the state and, after `HIVE_SWEEP_NOSCAN` passes, mails `cannot scan /proc` |
| `hive revive` loses the history | herdr's Claude Code integration is missing | `herdr integration status` must report claude as current. If it doesn't, run `hive install` |
| `hive accounts` shows `no data — measurement failed: …` | tmux missing, Claude Code slower than `HIVE_USAGE_TIMEOUT`, or a `/usage` panel the parser does not know | the status names the cause and the path where an unknown panel was saved. `hive accounts --refresh <account>` tries again |
| spawn refuses: `no account is selectable` | every listed account is full, over a `hard` threshold, or `disabled` | wait for the reset the message names (`hive accounts`) |
| spawn refuses: `account NAME has no room` | the account from `--account` or `HIVE_ACCOUNT` is full or over its threshold | wait, pick another account, or pass `--force` |
