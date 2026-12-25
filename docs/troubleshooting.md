# Troubleshooting

What the coordinator does about its letters is in `hc-hive guide`. This page is for what lands on your desk.

| Symptom | Cause | Fix |
|---|---|---|
| a letter does not wake the coordinator | it was started by hand, not by `hc-hive coord-start`, so it has no hooks; or it does not run | `hc-hive coord-start`. It resumes a lost coordinator in its conversation, and leaves one that runs alone |
| a desktop notice `no coordinator hears front …` | a drone wrote while no coordinator of that front runs | `hc-hive coord-start`, with `--front <front>` for a named one |
| after a crash or a reboot a terminal shows a shell where a session was | the core does not resume a program that was lost within 10 s of its start | the coordinator: `hc-hive coord-start`. A drone: `hc-hive revive <drone>` |
| `task` refuses: `brief has no boundaries` or `no boundary block for` | no `Rules:` line and no `## Boundaries` section, or a block missing from `~/.hc-hive/rules/` | add the line or the section; the message lists the blocks that exist. See [configuration.md](configuration.md#boundary-blocks) |
| `task` refuses: a plugin `did not load, and it may be a brief gate` | an enabled plugin is missing or broken | fix it, or give this task with `HIVE_SKIP_GATES=<plugin>` |
| a drone that waits for its tests is reported as `stuck` | the tests run detached, or the drone is on codex or opencode, which do not say that a background shell runs | `hc read <drone>`. See [stuck drones](design.md#stuck-drones) |
| `hc-hive accounts` shows `no data — measurement failed: …` | `tmux` is missing, Claude Code is slower than `HIVE_USAGE_TIMEOUT`, or the `/usage` panel is not understood | the status names the cause, and the file with a panel it does not know. `hc-hive accounts --refresh <account>` tries again |
| `task` refuses: `no account for …` | every listed account is full, over a `hard` threshold, or `disabled` | wait for the reset the message names, or `--account NAME --force` |
| `task` refuses: `account NAME has no room` | the account from `--account` or `HIVE_ACCOUNT` is full or over its threshold | wait, pick another account, or pass `--force` |
| `task` refuses: codex `is newer than the versions` | codex changes its hooks and screens between minor versions | install the version named, or set `HIVE_CODEX_VERSION_OK=1` in the environment and watch the first drone |
| no `hc-hive-*` timers | `install` found no systemd user session that reads `~/.config/systemd/user` | it printed the commands: run them from a scheduler of your own |
