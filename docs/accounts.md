# Accounts

A swarm burns an account's limits in hours. Drones can run on several Claude Code logins, and `hc-hive` picks the
one with room.

## Set up another account

An account is a config directory of its own, `~/.claude-<name>`. A drone on it gets that directory as
`CLAUDE_CONFIG_DIR`. It holds the account's login (`.credentials.json`) and its `.claude.json` (onboarding, folder trust,
MCP servers). Link everything else to `~/.claude`, so that all accounts have the same instructions, skills and
plugins, and share the transcripts:

```bash
mkdir -m 700 ~/.claude-alt
for f in CLAUDE.md settings.json skills plugins projects; do ln -s ~/.claude/$f ~/.claude-alt/$f; done
CLAUDE_CONFIG_DIR=~/.claude-alt claude --dangerously-skip-permissions   # once: onboarding, /login, accept the mode
```

- `hc-hive task <drone> <brief> --account alt` starts a new drone on that account. `HIVE_ACCOUNT=alt` makes it the
  default; `default` is the `~/.claude` account.
- `hc-hive revive <drone> --account other` brings a drone back on another account, conversation included. That needs a
  shared `projects/`: an account that does not see the transcript is refused before anything is ended.
- An account that is not logged in, or never finished onboarding, is refused.

codex accounts are codex homes: [engines.md](engines.md#codex). opencode has none.

## Let hc-hive pick: accounts.conf

`~/.hc-hive/accounts.conf` lists the accounts in your order of preference. Start from
[docs/examples/accounts.conf.example](examples/accounts.conf.example):

```
max_age = 10                                    # minutes a measurement stays good for a new drone
account alt      prio=1  week_threshold=80      # lower prio = preferred; "alt" is ~/.claude-alt
account default  prio=2  week_threshold=60  hard       # hard: never taken over its threshold
account spare    prio=3  disabled                      # never taken, never measured
```

Without the file a drone runs on the default account. With it, a new drone without `--account` and without `HIVE_ACCOUNT`
gets the first account by `prio` that is under its threshold.

- **Thresholds are for the weekly limit.** `week_threshold=80` means "up to 80% of its week" (default 90). A week at
  100% is `UNAVAILABLE`. Claude Code no longer has a 5-hour limit; with an older one whose `/usage` still shows a session,
  `session_threshold` counts too (default 100).
- **When every account is over its threshold**, the first one not marked `hard` is taken as a last resort, and the output
  says so. When none is left, nothing starts. The message lists what blocks each account and which one gets room first.
- **`--account` beats `HIVE_ACCOUNT`, which beats the pick.** A named account without room is refused; `--force` takes it.
- **A revived drone stays on its account** as long as that has room. It moves when the account is over its threshold,
  full, logged out or `disabled`, and only to one that sees its transcript. An account that could not be measured, or is
  not in the file, is no reason to move.
- **A broken file** refuses new drones without `--account`, with the line number.
- **The pick goes by priority, not by load**: five drones started in one minute land on one account.

## See the limits

```
$ hc-hive accounts
usage from 4 min ago
ACCOUNT  ENGINE  PRIO  THRESHOLD      EMAIL            WEEK  WEEK RESET    STATUS
alt      claude  1     week 80%       alt@example.com  98%   Oct 14 14:00  over threshold: week
default  claude  2     week 60% hard  me@example.com   11%   Oct 15 09:00  available <- SELECTED
spare    claude  3     week 90%       s@example.com    -     -             disabled
```

It reads the last measurement only. `--refresh` measures every enabled account now, `--refresh <account>…` only those named,
also one the file does not list. `--pick` prints what a new drone would take, and why.

A `WEEK (<model>)` column shows a weekly limit of a single model. It is for you to read: nothing is picked by it.

## How it measures

A Claude Code account is measured by opening a throwaway session in `tmux` and reading its `/usage` panel. So `tmux`
has to be installed; without it every account is taken blind. A codex account is asked through codex's app-server.

- A measurement older than `max_age` is repeated before a pick, once for all drones that start at that moment. Each step
  has `HIVE_USAGE_TIMEOUT` seconds (45), so an account that hangs delays a start by up to twice that.
- An account that cannot be measured is taken after every measured one; the reason starts with `BLIND`. It is tried again
  after `max_age`. The status in the table names the failure.
- A window whose reset has passed counts as 0%.
- A panel that is not understood is refused, not guessed, and kept in `~/.hc-hive/usage-panel-<account>.txt`.
- The sessions run in `~/.hc-hive/usage-cwd`, an empty directory that `hc-hive` marks as trusted in the measured account.
  They are called `hive-usage-<pid>-<account>`; one left by a killed process is ended by the next measurement.
