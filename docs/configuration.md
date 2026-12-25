# Configuration

Everything here is optional. Without any of it, `hc-hive` runs opus drones on your default Claude Code account, with no
plugins.

## hive.conf

`~/.hc-hive/hive.conf` holds `KEY=VALUE` lines. `hc-hive` reads the file but never sources it. Every `HIVE_*` key works
there as well as in the environment, except `HIVE_CODEX_VERSION_OK`, which is read from the environment only. An
environment variable that is set, even to an empty string, wins. Within the file, the first line for a key wins. `HIVE_DIR`,
`HIVE_FRONT` and `HIVE_DRONE` describe a process, not the machine, so the file cannot set them.

`HIVE_DIR` names another data directory than `~/.hc-hive`, with a `hive.conf` of its own. What belongs to the machine rather
than to one swarm stays in `~/.hc-hive` all the same: the gate, `accounts.conf` and the measurements, the rule blocks and the
settings for them. `HIVE_SHARED_DIR` names another directory for these.

On a machine that has the classic hive's `~/.herdr-hive`, `hc-hive` uses that directory too, until `hc-hive install`
[takes it over](migrating.md):

- the gate stays there, so that everybody waits in one queue;
- a file `~/.hc-hive` does not have (`accounts.conf`, `rules/`, the coordinator's style files) is read there;
- of the settings, it takes the machine's from there where its own file has no line for them: the gate, the
  accounts and their measurement, and the vocabulary of the rule blocks (`HIVE_RULES_KEYWORDS`,
  `HIVE_RULES_FILE_PREFIXES`, `HIVE_RULES_COMMON`). With `HIVE_RULES_DIR` elsewhere, set the vocabulary in its own
  file. All other settings are its own.

| Setting | Default | What it does |
|---|---|---|
| `HIVE_MODEL` | `opus` | model of Claude Code drones |
| `HIVE_EFFORT` | unset | reasoning effort of Claude Code drones, passed as `--effort`: `low`, `medium`, `high`, `xhigh` or `max`. Unset or empty passes no flag and Claude Code decides (its own `effortLevel` setting). A revived drone keeps the effort it was started at; one started with none stays without. Any other value is refused |
| `HIVE_REVIVE_AGAIN` | 600 s | a drone whose agent dies alone is revived by itself, but not again within this time; the coordinator gets a letter instead. `0` or a value too large takes the default |
| `HIVE_ACCOUNT` | the default account | Claude Code account of new drones (`~/.claude-<name>`); [`accounts.conf`](accounts.md) picks one otherwise |
| `HIVE_ENGINE` | `claude` | engine of new drones: `claude`, `opencode`, `codex` ([engines](engines.md)) |
| `HIVE_PLUGINS` | none | enabled plugins, separated by commas or spaces ([protocol](plugin-protocol.md)) |
| `HIVE_RULES_DIR` | `~/.hc-hive/rules` | [boundary blocks](#boundary-blocks) |
| `HIVE_REPORT_ARCHIVE` | unset | a path where a drone's report is copied to outlive its directory, with `{hive}`, `{front}` and `{drone}` filled in: `{hive}/reports/{front}/{drone}.md`. It is copied as the drone reports |
| `HIVE_NO_RULES` | `0` | `1` lets a brief without boundaries through |
| `HIVE_DRONE_WARN_TOKENS` | `600000` | a drone's soft context limit. A line `Context: large` (no limit) or `Context: 900k` in a brief sets it for that task |
| `HIVE_COORD_DIR` | `~/.hc-hive/coord` | the coordinator's home |
| `HIVE_COORD_MODEL` | `opus` | the coordinator's model on Claude Code; one on codex takes `--model` or the account's own, one on opencode needs `--model` |
| `HIVE_COORD_EFFORT` | unset | the coordinator's reasoning effort, as `HIVE_EFFORT`; a coordinator on codex passes it to codex as it is, one on opencode ignores it |
| `HIVE_COORD_GUARD_MSG` | built in | the context guard's text; `{k}` is the context in thousands. Name the place you keep coordinator state |
| `HIVE_CREED_MODE` | unset | `replace`: the site's `text/coord.creed.md` replaces the built-in rules of the coordinator; what plugins add stays. Without that file the built-in ones hold |
| `HIVE_MAIL_REMIND` | 600 s | before the coordinator is reminded of letters it was told of and has not read; `0` never |
| `HIVE_COORD_GUARD_NOTIFY` | on | `0` keeps the guard off the desktop |
| `HIVE_WORKING_WARN` | 3600 s | before a drone that is in one turn and has no report is reported |
| `HIVE_SWEEP_RENOTIFY` | 3600 s | before the coordinator gets the same letter about a drone again |
| `HIVE_SWEEP_BGWAIT` | 7200 s | before a drone waiting on background shells is reported |
| `HIVE_MAIL_OVERDUE` | 1800 s | before the coordinator hears that a drone has not read a letter |
| `HIVE_UNHEARD_RENOTIFY` | 600 s | between two desktop notices that nobody hears the coordinator's mail |
| `HIVE_USAGE_TIMEOUT` | 45 s | each step of a `/usage` measurement |
| `HIVE_GATE_CAPACITY` | 2 | windows of the [gate](#the-gate) that may be open at once |
| `HIVE_DRONE_DISALLOWED_TOOLS` | `PushNotification` | tools a drone runs without, separated by commas; empty removes none ([engines](engines.md)) |
| `HIVE_SKIP_GATES` | unset | plugins whose check of a brief is passed over, while one is broken |

What is reported when is in [design.md](design.md#how-alerts-reach-you). The settings of the engines are in
[engines.md](engines.md).

`hc-hive clean` reads these ([what goes when](design.md#retention)):

| Setting | Default | What it does |
|---|---|---|
| `HIVE_CLEAN_TIMER` | `on` | what the daily timer does: `on` removes, `dry-run` lists in the journal, `off` does nothing |
| `HIVE_CLEAN_TMP_DAYS` | 7 | days after a finished drone's end before its work and temporary files go; `0` is at once |
| `HIVE_CLEAN_REPORT_DAYS` | 30 | days after its end before its reports, brief and record move to `archive/`; read letters older than this are removed |
| `HIVE_CLEAN_WORKTREES` | unset | a directory whose git worktrees named `<drone>` or `<drone>-*` go with the drone's work files. Unset: none are looked at |

## Boundary blocks

Drones run with skipped permissions, so every brief needs its boundaries. Retyping the same block
into every brief wastes the coordinator's context. Put the blocks in `~/.hc-hive/rules/` and
write one line:

```markdown
# Brief: fix the flaky export test
Rules: repo review
...
```

`hc-hive task` replaces that line with a `## Boundaries (absolute)` section. The section holds
`common.md` first (whenever it exists), then `repo.md` and `review.md`. If the brief already has a
`## Boundaries` section, the blocks go at the top of it. `hc-hive task` refuses a brief that has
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

## The gate

Two full test suites or heavy builds at once slow each other down and fail in ways that look like bugs. The gate is a
small number of windows for the whole machine, for the drones of every coordinator:

- `hc-hive gate enter '<what, ~N min>'` opens one, or is refused (exit 3) while `HIVE_GATE_CAPACITY` windows are open. A
  description is required.
- `hc-hive gate release` closes your own. A dead drone's window is closed with
  `hc-hive gate force-release <drone> '<reason>'`.
- `hc-hive gate status` says whether you could enter now (exit 0 or 3), and who is in.
- `hc-hive gate queue set <names…>`, `pop` and `clear` keep the coordinator's order of who goes next.

A brief that includes a heavy run has to say that it goes through the gate: nothing enforces it.

## The coordinator's style card

Style rules in a `CLAUDE.md` are read once. They end up buried under hundreds of thousands of
tokens of drone reports, and a long session drifts back to the default register. Three optional
files keep your style in front of the coordinator. `hc-hive` looks for each one in
`~/.hc-hive/coord/<front>/` for a named front, then in `~/.hc-hive/coord/`.

| File | Goes to | Limit |
|---|---|---|
| `style.md` | the system prompt (`HIVE_COORD_STYLE` names another file) | 8192 bytes (`HIVE_COORD_STYLE_MAX`); over it, `coord-start` refuses to start |
| `mail-reminder.txt` | appended to every `HIVE-MAIL` wake-up line | first line, 200 characters (`HIVE_COORD_LINE_MAX`) |
| `prompt-reminder.txt` | added to every message you type to the coordinator | first line, 200 characters |

Every start rebuilds the system prompt, and compaction never touches it. So the card survives restarts and compactions
alike.

## Watching outside sources

A coordinator that polls a chat, a tracker or a CI dashboard from a session cron pays for a turn on
every check, and nearly every check finds nothing. Move the polling out of the session. A systemd
user timer runs a script, and the script writes to the coordinator only when something happened:

```bash
hc-hive send coord "CHAT: <who> <first words>" --body "<full text, where it came from>" </dev/null \
  && <move the script's own "seen up to" marker>
```

`hc-hive` ships no such script, but the ones that work have the same shape:

- **Mail only on an event**, never "nothing new". A letter wakes the coordinator, and a silent run
  costs nothing.
- **Move the marker only after a delivered letter.** `hc-hive send` exits non-zero when the letter did
  not reach the mailbox.
- **Count failures and mail the outage once.** After N failed runs, send one `<SOURCE> DOWN` and
  keep a marker. The first good run sends `<SOURCE> OK again`. Otherwise an expired login looks
  just like a quiet day.
- **Read-only.** A headless `claude -p` reader gets an allow-list of read tools and nothing else.
- **With fronts, the script picks the front**: `HIVE_FRONT=<front> hc-hive send coord ...`.

Slack and ClickUp have ready-made plugins: [slack-plugin.md](slack-plugin.md),
[clickup-plugin.md](clickup-plugin.md).
