# Hivemind

One Claude Code session coordinates a swarm of other Claude Codes, each running in its own
[herdr](https://herdr.dev) tab. You talk to the coordinator and nobody else. The drones work from
brief files, write report files and send mail when they finish. You never read their terminals,
unless you want to.

## What it does

- **Drones in tabs**: `hive spawn` starts an interactive Claude Code with skipped permissions in a
  new tab of the coordinator's herdr workspace. You can open any tab and take the drone over.
- **Files, not terminals**: a brief goes to `brief.md` with the reporting protocol appended, and
  the result comes back in `report.md`. Whether `report.md` exists decides if a task is done. The
  agent status does not, because a drone stuck on a dialog is "idle" too.
- **Mail instead of polling**: drone hooks write to a mailbox directory. A hook in the
  coordinator's session wakes it with one `HIVE-MAIL` line per burst of letters. Nothing is typed
  into its prompt, so you can keep talking to it while drones report in.
- **Boundaries in every brief**: drones ask about nothing, so `hive task` refuses a brief without a
  `Rules:` line or a `## Boundaries` section. Reusable blocks live in `~/.herdr-hive/rules/`.
- **A coordinator that lasts**: `hive coord-start` runs it in a directory of its own, with
  auto-compaction and a guard that asks it to save its state before a compaction. Drones keep
  compaction off and stop with a handoff report when they pass a soft context limit.
- **Recovery**: `hive revive` brings back a dead drone with its full conversation. `hive unblock`
  answers the dialog a drone is stuck on. A five-minute sweep timer reports drones that went quiet.
- **Fronts**: several coordinators on one machine, each with its own drones, mail and alerts. The
  machine gate, accounts and rule blocks stay shared.
- **Several accounts and engines**: drones can run on other Claude Code logins, and `hive` picks
  the one with room left in its weekly limit. They can also run on opencode or codex.
- **Plugins**: ClickUp task tracking, Slack, and mail between the coordinators of two machines,
  all off until `hive.conf` turns them on.

## How a task flows

```
coordinator ── hive task ──▶ brief.md ──▶ drone works ──▶ report.md
     ▲                                                       │
     └── HIVE-MAIL ◀── watcher ◀── mailbox ◀── Stop hook ◀────┘
```

The coordinator reads the letter with `hive inbox`, the result with `hive report`, and gives you
one answer. If a drone hangs, the sweep mails the coordinator. If nobody reads the mail, you get a
desktop notification.

## Stack

Go (one static binary, `hive`) · herdr's socket API · Claude Code hooks · systemd user timers

## Requirements

- Linux. Release binaries are linux/amd64; on another architecture, build from source.
- [herdr](https://herdr.dev) 0.8 or 0.9, with its server running (`herdr status`). herdr 0.7 is
  refused.
- Claude Code (`claude`) on PATH, logged in.
- Optional: `tmux` (only for reading account limits), `notify-send` (alerts), `opencode` or
  `codex` (other drone engines).

## Install

From the latest release:

```bash
curl -fsSLO https://github.com/jmcjm/Hivemind/releases/latest/download/hive_linux_amd64
curl -fsSLO https://github.com/jmcjm/Hivemind/releases/latest/download/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
chmod +x hive_linux_amd64
./hive_linux_amd64 install
```

From source (Go version as in `go.mod`):

```bash
git clone https://github.com/jmcjm/Hivemind.git
cd Hivemind
go build -o bin/hive ./cmd/hive
./bin/hive install
```

`hive install` copies the binary to `~/.claude/skills/hivemind/hive` and links it from
`~/.local/bin/hive`. It writes the skill files and hook shims, bash and zsh completion and the
systemd user timers. It runs `herdr integration install claude`, wires the coordinator hooks into
`~/.claude/settings.json` and adds a Hivemind section to `~/.claude/CLAUDE.md`. Skill files, hook
shims, `settings.json` and `CLAUDE.md` are backed up as `*.bak-<timestamp>` before they are
replaced, and running it again is safe.
`hive install --managed` leaves `settings.json` and `CLAUDE.md` alone, for machines where a
dotfile manager owns them. The installed files are listed in [docs/design.md](docs/design.md#where-things-land).

### hc-hive

`hc-hive` runs the swarm in herdr-core (`hc`) and the Herdr app instead of the herdr TUI. It needs
`hc` 0.1.23 or newer and Claude Code on PATH, and works beside `hive` or without it.

```bash
curl -fsSLO https://github.com/jmcjm/Hivemind/releases/latest/download/hc-hive_linux_amd64
curl -fsSLO https://github.com/jmcjm/Hivemind/releases/latest/download/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
chmod +x hc-hive_linux_amd64
./hc-hive_linux_amd64 install
hc-hive coord-start
```

`hc-hive coord-start --engine codex` runs the coordinator on codex instead of Claude Code:
[what differs](docs/engines.md#a-coordinator-on-codex). `--engine opencode --model <provider>/<model>`
runs it [on opencode](docs/engines.md#a-coordinator-on-opencode).

From source: `go build -o bin/hc-hive ./cmd/hc-hive && ./bin/hc-hive install`.

`hc-hive install` puts the binary in `~/.local/bin/hc-hive` and keeps the one it replaces as
`hc-hive.prev`; `hc-hive.prev install` goes back to it. It writes bash and zsh completion and, where
the Herdr app has been started once, the [hive panel](app/hive/README.md); panel files you edited
stay as they are. It creates `~/.herdr-hive`, which holds what both hives share, if there is none. It
touches no Claude Code settings and no `CLAUDE.md`, so a dotfile manager can
run it as it is. Running it again is safe.

It also writes and enables systemd user timers, all named `hc-hive-*`: a daily `hc-hive clean`, and the
jobs of the [plugins](docs/plugin-protocol.md) that `HIVE_PLUGINS` in `~/.hc-hive/hive.conf` names. Run it
again after a change there. Without a systemd user session it prints the commands for you to schedule.

`hc-hive clean` lists what finished drones left behind and may go; `hc-hive clean --apply` removes it. The
daily run removes too: a drone's work and temporary files a week after its end. Reports are kept for good.
`HIVE_CLEAN_TIMER=dry-run` or `off` in `~/.hc-hive/hive.conf` stops that for good; a timer switched off with
`systemctl --user disable` is on again after the next install
([what goes when](docs/design.md#retention-in-hc-hive)).

`hc-hive guide` prints how to run a swarm: writing briefs, reading the letters, what to do when something is
stuck. The coordinator is told to read it before its first brief.

While the coordinator runs, a drone that ends without a report, or runs and gets nowhere, sends it a
letter that wakes it ([when](docs/design.md#stuck-drones-in-hc-hive)).

`hc-hive task <drone> <brief> --on <machine> --cwd <directory there>` starts a drone on another
machine connected to `hc`: [docs/remote-drones.md](docs/remote-drones.md).

### After a herdr update

After a herdr update, restart its server (`herdr server stop`, which ends every pane process, then
`herdr`). Then run `hive install` again. Until then the new client refuses the old server and every
drone reads as `dead`.

## First swarm

In a plain shell pane inside herdr:

```bash
hive coord-start
```

That pane becomes the coordinator: Claude Code starts in `~/.herdr-hive/coord/` with the
coordinator settings.

Both `hive coord-start` and `hc-hive coord-start` turn on Claude Code's
[Remote Control](https://code.claude.com/docs/en/remote-control): claude.ai/code and the Claude app
list the session as `hive-coord`, or `hive-coord-<front>` in a named front.
`-- --remote-control NAME` picks another name. An account without Remote Control gets a normal
session. Coordinators on different computers can also write to each other through it:
[docs/remote-control.md](docs/remote-control.md).

Ask the coordinator to delegate something, or drive the swarm yourself from another pane:

```bash
hive spawn testdrone
hive task testdrone - <<'BRIEF'
# Brief: testdrone
Count the files in the home directory and report the number.
## Boundaries
Read-only: change nothing.
BRIEF
```

`hive task` should say `attempt 1`. Don't poll. Within half a minute the coordinator wakes with
`HIVE-MAIL testdrone [finished] ...`. Then:

```bash
hive inbox
hive report testdrone
hive kill testdrone --purge
```

`hive status` shows the swarm and whether the coordinator's mail watcher is listening.
`hive --help` lists the rest.

## Configuration

Settings are `HIVE_*` variables, either in the environment or as `KEY=VALUE` lines in
`~/.herdr-hive/hive.conf`. The environment wins. The common ones are `HIVE_MODEL` (drone model,
default `opus`), `HIVE_ACCOUNT`, `HIVE_ENGINE` and `HIVE_PLUGINS`. Rule blocks go in
`~/.herdr-hive/rules/`, and the account list goes in `~/.herdr-hive/accounts.conf`. Without these
files hive runs with its defaults.

## Documentation

- [skill/SKILL.md](skill/SKILL.md): the coordinator's doctrine and the full command reference,
  including [fronts](skill/SKILL.md#fronts--several-independent-coordinators),
  [accounts](skill/SKILL.md#several-claude-code-accounts--spreading-the-swarm-over-subscriptions),
  [remote fleets](skill/SKILL.md#remote-fleet--drones-on-another-machine) and
  [herdr technicalities](skill/SKILL.md#herdr-technicalities-082-091)
- [docs/design.md](docs/design.md): why it is built this way, how alerts reach you, and where
  every file lands
- [docs/configuration.md](docs/configuration.md): `hive.conf` settings, rule blocks, the
  coordinator's style card, watching outside sources
- [docs/remote-control.md](docs/remote-control.md): the coordinator from a phone or a browser, and
  messages between coordinators on different computers
- [docs/engines.md](docs/engines.md): opencode and codex drones, and a coordinator on either
- [docs/troubleshooting.md](docs/troubleshooting.md): symptoms, causes and fixes
- Plugins: [ClickUp](docs/clickup-plugin.md), [Slack](docs/slack-plugin.md),
  [peers](docs/peers.md), [plugin protocol](docs/plugin-protocol.md)

## Known limitations

- **Linux only.** Release binaries are linux/amd64. The sweep reads `/proc`, and the timers are
  systemd user units.
- **The completion signal is a file.** A drone that ends its turn without writing `report.md` is
  reported as stalled, not as done, so somebody still has to ask it for the report.
- **opencode drones have no context guard.** Don't pile task after task on one.
- **The codex engine is pinned to one minor version** (0.179.x). A newer codex is refused until it
  has been checked.
- **No live end-to-end test in CI.** The suites run against a fake herdr. A real spawn needs a
  herdr server and a logged-in Claude Code account.

## License

[MIT](LICENSE)
