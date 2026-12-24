# Configuration

Everything here is optional. Without any of it, hive runs opus drones on your default Claude Code
account, with no plugins.

## hive.conf

`~/.herdr-hive/hive.conf` holds `KEY=VALUE` lines. hive reads the file but never sources it. Every
`HIVE_*` key works there as well as in the environment, except `HIVE_CODEX_VERSION_OK`, which
hive reads from the environment only. An environment variable that is set, even
to an empty string, wins. Within the file, the first line for a key wins. `HIVE_DIR`, `HIVE_FRONT`
and `HIVE_DRONE` describe a process, not the machine, so the file cannot set them.

`hc-hive` has a file of its own, `~/.hc-hive/hive.conf` (`hive.conf` in its `HIVE_DIR`).

What belongs to the machine rather than to one swarm is in `~/.hc-hive` whatever `HIVE_DIR` says: the gate,
`accounts.conf` and the measurements, the rule blocks and the settings for them. On a machine that has the
classic hive's `~/.herdr-hive`, `hc-hive` uses that directory too, until `hc-hive install`
[takes it over](migrating.md):

- the gate stays there, so that everybody waits in one queue;
- a file `~/.hc-hive` does not have (`accounts.conf`, `rules/`, the coordinator's style files) is read there;
- of the settings, it takes the machine's from there where its own file has no line for them: the gate, the
  accounts and their measurement, and the vocabulary of the rule blocks (`HIVE_RULES_KEYWORDS`,
  `HIVE_RULES_FILE_PREFIXES`, `HIVE_RULES_COMMON`). With `HIVE_RULES_DIR` elsewhere, set the vocabulary in its own
  file. All other settings (`HIVE_MODEL`, `HIVE_EFFORT`, `HIVE_PLUGINS` and so on) are its own.

`HIVE_SHARED_DIR` names another directory for all of this.

| Setting | Default | What it does |
|---|---|---|
| `HIVE_MODEL` | `opus` | model of Claude Code drones |
| `HIVE_EFFORT` | unset | reasoning effort of Claude Code drones, passed as `--effort`: `low`, `medium`, `high`, `xhigh` or `max`. Unset or empty passes no flag and Claude Code decides (its own `effortLevel` setting). Recorded in the drone's `meta.json`, so a revived drone keeps the effort it was started at; one started with none takes the current `HIVE_EFFORT` at revive. Any other value is refused at spawn. `hc-hive` reads it too, from `~/.hc-hive/hive.conf`, when it starts a drone: `hc-hive revive` reuses the command line the drone was started with, so one started with none stays without |
| `HIVE_REVIVE_AGAIN` | 600 s | `hc-hive` only, set in `~/.hc-hive/hive.conf`: a drone whose Claude Code dies alone is revived by itself, but not again within this time; the coordinator gets a letter instead. `0` or a value too large takes the default |
| `HIVE_ACCOUNT` | the default account | Claude Code account of new drones (`~/.claude-<name>`); `accounts.conf` picks one otherwise |
| `HIVE_ENGINE` | `claude` | engine of new drones: `claude`, `opencode`, `codex` ([engines](engines.md)) |
| `HIVE_DRONE_LAYOUT` | `tab` | `workspace` gives every drone a workspace of its own |
| `HIVE_PLUGINS` | none | enabled plugins, separated by commas or spaces ([protocol](plugin-protocol.md)) |
| `HIVE_RULES_DIR` | `~/.herdr-hive/rules` | boundary blocks |
| `HIVE_REPORT_ARCHIVE` | unset | a path where a drone's report is copied to outlive its directory, with `{hive}`, `{front}` and `{drone}` filled in: `{hive}/reports/{front}/{drone}.md`. `hc-hive` copies it as the drone reports, hive as it kills the drone |
| `HIVE_NO_RULES` | `0` | `1` lets a brief without boundaries through |
| `HIVE_DRONE_WARN_TOKENS` | `600000` | a drone's soft context limit. A line `Context: large` (no limit) or `Context: 900k` in a brief sets it for that task |
| `HIVE_COORD_DIR` | `~/.herdr-hive/coord` | the coordinator's home |
| `HIVE_COORD_MODEL` | `opus` | the coordinator's model on Claude Code; one on codex takes `--model` or the account's own, one on opencode needs `--model` |
| `HIVE_COORD_EFFORT` | unset | the coordinator's reasoning effort, as `HIVE_EFFORT` (`hive coord-start` and `hc-hive coord-start`); a coordinator on codex passes it to codex as it is, one on opencode ignores it |
| `HIVE_COORD_GUARD_MSG` | built in | the context guard's text; `{k}` is the context in thousands. Name the place you keep coordinator state |
| `HIVE_CREED_MODE` | unset | `replace`: the site's `text/coord.creed.md` replaces the built-in rules of the coordinator; what plugins add stays. Without that file the built-in ones hold |
| `HIVE_MAIL_REMIND` | 600 s | before the coordinator is reminded of letters it was told of and has not read; `0` never |
| `HIVE_COORD_GUARD_NOTIFY` | on | `0` keeps the guard off the desktop |
| `HIVE_WATCH_ALL` | off | `1` makes quiet letters loud again |
| `HIVE_WATCH_COALESCE`, `HIVE_WATCH_COALESCE_MAX` | 3 s, 15 s | how long a burst of letters is gathered into one line |
| `HIVE_WORKING_WARN` | 3600 s | before a drone that works without a report is reported; `hc-hive` counts one turn, hive all of its work on the brief |
| `HIVE_SWEEP_RENOTIFY` | 3600 s | before the sweep, or `hc-hive`, repeats the same alert |
| `HIVE_SWEEP_BGWAIT` | 7200 s | before a drone waiting on background shells is reported, in `hc-hive` too |
| `HIVE_SWEEP_NOSCAN` | 6 | failed `/proc` scans in a row before the coordinator hears the sweep cannot tell |
| `HIVE_USAGE_TIMEOUT` | 45 s | each step of a `/usage` measurement |

The alert thresholds are in [design.md](design.md#how-alerts-reach-you). Retention (`HIVE_CLEAN_*`,
`HIVE_DISK_*`) is in [SKILL.md](../skill/SKILL.md#retention-hive-clean). `hive-clean.timer` stays
off until `hive.conf` exists. `HIVE_CLEAN_TIMER=dry-run` makes it only list what it would delete.

`hc-hive clean` reads these from `~/.hc-hive/hive.conf` ([what goes when](design.md#retention-in-hc-hive)):

| Setting | Default | What it does |
|---|---|---|
| `HIVE_CLEAN_TIMER` | `on` | what the daily timer does: `on` removes, `dry-run` lists in the journal, `off` does nothing |
| `HIVE_CLEAN_TMP_DAYS` | 7 | days after a finished drone's end before its work and temporary files go; `0` is at once |
| `HIVE_CLEAN_REPORT_DAYS` | 30 | days after its end before its reports, brief and record move to `archive/`; read letters older than this are removed |
| `HIVE_CLEAN_WORKTREES` | unset | a directory whose git worktrees named `<drone>` or `<drone>-*` go with the drone's work files. Unset: none are looked at |

`hc-hive` has no disk alarm: `HIVE_DISK_*` is hive's alone.

The coordinator's compaction window and guard threshold live in the `env` block of
`coord-settings.json`, not in `hive.conf` (see [design.md](design.md#the-coordinators-context)).
`hive install` overwrites the shipped file, so put overrides in
`~/.herdr-hive/coord-settings.local.json`. `hive coord-start` deep-merges that file over the
shipped one.

## Boundary blocks

Drones run with skipped permissions, so every brief needs its boundaries. Retyping the same block
into every brief wastes the coordinator's context. Put the blocks in `~/.herdr-hive/rules/` and
write one line:

```markdown
# Brief: fix the flaky export test
Rules: repo review
...
```

`hive task` replaces that line with a `## Boundaries (absolute)` section. The section holds
`common.md` first (whenever it exists), then `repo.md` and `review.md`. If the brief already has a
`## Boundaries` section, the blocks go at the top of it. `hive task` refuses a brief that has
neither the line nor the section, and a brief that names a block that does not exist. A refused
brief never replaces the drone's current one. Lines inside code fences are text. Any other line
starting with `Rules:` is a directive, list items included.

A starting `common.md`:

```markdown
- Work only in your own clone or worktree; other repositories and other drones' directories are read-only.
- Commits on your branch only. No push, PR, merge or tag unless this brief says so.
- No writes to production, no production credentials.
- Delete only literal paths or "${VAR:?}", never a bare variable.
- Never quote passwords, tokens or keys in a report.
```

## The coordinator's style card

Style rules in a `CLAUDE.md` are read once. They end up buried under hundreds of thousands of
tokens of drone reports, and a long session drifts back to the default register. Three optional
files keep your style in front of the coordinator. hive looks for each one in
`~/.herdr-hive/coord/<front>/` for a named front, then in `~/.herdr-hive/coord/`.

| File | Goes to | Limit |
|---|---|---|
| `style.md` | the system prompt, through `claude --append-system-prompt` (`HIVE_COORD_STYLE` names another file) | 8192 bytes (`HIVE_COORD_STYLE_MAX`); over it, `coord-start` refuses to start |
| `mail-reminder.txt` | appended to every `HIVE-MAIL` wake-up line | first line, 200 characters (`HIVE_COORD_LINE_MAX`) |
| `prompt-reminder.txt` | added to every message you type to the coordinator | first line, 200 characters |

Every start rebuilds the system prompt, and compaction never touches it. So the card survives
`hive coord-start -- --continue` and compactions alike.

## Accounts

A drone can run on another Claude Code login: `hive spawn <name> --account alt` uses
`~/.claude-alt`. With `~/.herdr-hive/accounts.conf`, hive picks the account with room for every
spawn. Copy `~/.claude/skills/hivemind/accounts.conf.example` to get started.
`hive accounts --refresh` measures the accounts and `hive accounts --pick` says which one a spawn
would take; `hc-hive accounts` is the same command for `hc-hive`. How to set up an account directory, the selection rules and the traps are all in
[SKILL.md](../skill/SKILL.md#several-claude-code-accounts--spreading-the-swarm-over-subscriptions).

## Watching outside sources

A coordinator that polls a chat, a tracker or a CI dashboard from a session cron pays for a turn on
every check, and nearly every check finds nothing. Move the polling out of the session. A systemd
user timer runs a script, and the script writes to the coordinator only when something happened:

```bash
hive send coord "CHAT: <who> <first words>" --body "<full text, where it came from>" </dev/null \
  && <move the script's own "seen up to" marker>
```

hive ships no such script, but the ones that work have the same shape:

- **Mail only on an event**, never "nothing new". A letter wakes the coordinator, and a silent run
  costs nothing.
- **Move the marker only after a delivered letter.** `hive send` exits non-zero when the letter did
  not reach the mailbox.
- **Count failures and mail the outage once.** After N failed runs, send one `<SOURCE> DOWN` and
  keep a marker. The first good run sends `<SOURCE> OK again`. Otherwise an expired login looks
  just like a quiet day.
- **Read-only.** A headless `claude -p` reader gets an allow-list of read tools and nothing else.
- **With fronts, the script picks the front**: `HIVE_FRONT=<front> hive send coord ...`.

Slack and ClickUp have ready-made plugins: [slack-plugin.md](slack-plugin.md),
[clickup-plugin.md](clickup-plugin.md).
