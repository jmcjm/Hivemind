# Hivemind

One Claude Code session coordinates a swarm of other Claude Codes, each in a terminal of its own under
[herdr-core](https://herdr.dev) (`hc`) and the Herdr app. You talk to the coordinator and nobody else. The drones work
from brief files, write report files and send mail when they finish. You never have to read their terminals.

The program is called `hc-hive`.

## What it does

- **Drones in terminals**: `hc-hive task` starts an interactive Claude Code with skipped permissions, nested under the
  coordinator in the app and in `hc ls`. You can open any of them and take the drone over.
- **Files, not terminals**: a brief goes to `brief.md` with the reporting protocol appended, and the result comes back in
  `report.md`. Whether `report.md` exists decides if a task is done. The agent's status does not: a drone stuck on a dialog
  is not working either.
- **Mail instead of polling**: drones and coordinator write letters into mailbox directories. A hook in the recipient's
  session wakes it with one `HIVE-MAIL` line. Nothing is ever typed into a prompt, so you can keep typing while letters
  arrive.
- **Boundaries in every brief**: drones ask about nothing, so a brief without a `Rules:` line or a `## Boundaries` section
  is refused. Reusable blocks live in `~/.hc-hive/rules/`.
- **A coordinator that lasts**: it runs in a directory of its own, with auto-compaction, and saves its state before one.
  Drones do not compact: past a soft context limit they stop with a handoff report.
- **Recovery**: sessions come back in their conversation after a crash or a reboot. A drone that dies without a report, or
  runs and gets nowhere, is [reported](docs/design.md#stuck-drones) to the coordinator, and `hc-hive revive` brings it back.
- **Fronts**: several coordinators on one machine, each with its own drones and mail. The machine's gate for heavy builds,
  the accounts and the rule blocks are shared.
- **Several accounts and engines**: `hc-hive` picks the Claude Code login with room left in its
  [weekly limit](docs/accounts.md). Drones and the coordinator can also run on [codex or opencode](docs/engines.md).
- **Other machines**: `hc-hive task --on <machine>` runs a drone on [another computer](docs/remote-drones.md).
- **Plugins**: ClickUp task tracking and a Slack watch, off until `hive.conf` turns them on.

## How a task flows

```
coordinator ── hc-hive task ──▶ brief.md ──▶ drone works ──▶ report.md
     ▲                                                          │
     └───── HIVE-MAIL ◀── ear (hook) ◀── mailbox ◀── Stop hook ◀┘
```

The coordinator reads the letter with `hc-hive inbox` and the report from its file, and gives you one answer. If no
coordinator runs to hear a letter, you get a desktop notification.

## Requirements

- Linux. Release binaries are linux/amd64; on another architecture, build from source.
- `hc` (herdr-core) 0.1.23 or newer. The Herdr app is optional: it shows the swarm, and its panel the accounts, the gate and
  the mail.
- Claude Code (`claude`) on PATH, logged in.
- Optional: `tmux` (to read account limits), `notify-send` (desktop notifications), `codex` or `opencode` (other engines).

## Install

From the latest release:

```bash
curl -fsSLO https://github.com/jmcjm/Hivemind/releases/latest/download/hc-hive_linux_amd64
curl -fsSLO https://github.com/jmcjm/Hivemind/releases/latest/download/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
chmod +x hc-hive_linux_amd64
./hc-hive_linux_amd64 install
```

From source (Go version as in `go.mod`): `go build -o bin/hc-hive ./cmd/hc-hive && ./bin/hc-hive install`.

`hc-hive install` puts the binary in `~/.local/bin/hc-hive` and keeps the one it replaces as `hc-hive.prev`;
`hc-hive.prev install` goes back to it. It writes bash and zsh completion and, where the Herdr app has been started once, the
[hive panel](app/hive/README.md); panel files you edited stay as they are. It touches no Claude Code settings and no
`CLAUDE.md`, so a dotfile manager can run it as it is. Running it again is safe.

It also writes and enables systemd user timers, all named `hc-hive-*`: a daily `hc-hive clean`, and the jobs of the
[plugins](docs/plugin-protocol.md) that `HIVE_PLUGINS` in `~/.hc-hive/hive.conf` names. Run it again after a change there.
Without a systemd user session it prints the commands for you to schedule.

`hc-hive clean` lists what finished drones left behind and may go; `hc-hive clean --apply` removes it, and so does the
daily run: a drone's work and temporary files go a week after its end, its reports never. `HIVE_CLEAN_TIMER=dry-run` or
`off` in `~/.hc-hive/hive.conf` stops that for good ([what goes when](docs/design.md#retention)).

If you come from the classic `hive` for the herdr TUI: [docs/migrating.md](docs/migrating.md).

## First swarm

```bash
hc-hive coord-start
```

The coordinator starts in a terminal of its own; the app shows it as `coord default` in a space named after its front,
`default`, and `hc attach hive-coord` opens it elsewhere. It works in `~/.hc-hive/coord/`, whose `CLAUDE.md` is yours to
write. Claude Code's [Remote Control](docs/remote-control.md) is on, so you can also talk to it from a phone or a
browser, as `hive-coord`.

Ask it to delegate something, or drive the swarm yourself:

```bash
hc-hive task testdrone - <<'BRIEF'
# Brief: testdrone
Count the files in the home directory and report the number.
## Boundaries
Read-only: change nothing.
BRIEF
```

Don't poll. Within half a minute the coordinator wakes with `HIVE-MAIL testdrone …`, and the letter names the report. Then:

```bash
hc-hive inbox
cat ~/.hc-hive/drones/testdrone/report.md
hc kill testdrone
```

`hc ls` shows who runs. `hc-hive guide` explains how to run a swarm: writing briefs, what to do about each kind of letter.
The coordinator reads it before its first brief. `hc-hive --help` lists the commands.

## Configuration

Settings are `HIVE_*` variables, either in the environment or as `KEY=VALUE` lines in `~/.hc-hive/hive.conf`. The
environment wins. The common ones are `HIVE_MODEL` (drone model, default `opus`), `HIVE_ACCOUNT`, `HIVE_ENGINE` and
`HIVE_PLUGINS`. Rule blocks go in `~/.hc-hive/rules/`, the account list in `~/.hc-hive/accounts.conf`. Without these files
`hc-hive` runs with its defaults.

## Documentation

- [docs/design.md](docs/design.md): why it is built this way, how alerts reach you, what is removed when, and where every
  file lands
- [docs/configuration.md](docs/configuration.md): `hive.conf`, rule blocks, the gate, the coordinator's style card,
  watching outside sources
- [docs/accounts.md](docs/accounts.md): several Claude Code accounts, and how one is picked
- [docs/engines.md](docs/engines.md): opencode and codex drones, and a coordinator on either
- [docs/remote-drones.md](docs/remote-drones.md): drones on another machine
- [docs/remote-control.md](docs/remote-control.md): the coordinator from a phone or a browser, and messages between
  coordinators on different computers
- [docs/troubleshooting.md](docs/troubleshooting.md): symptoms, causes and fixes
- [docs/migrating.md](docs/migrating.md): from the classic `hive`
- Plugins: [ClickUp](docs/clickup-plugin.md), [Slack](docs/slack-plugin.md), [plugin protocol](docs/plugin-protocol.md)

## Known limitations

- **Linux only.** Release binaries are linux/amd64. `hc-hive` reads `/proc`, and the timers are systemd user units.
- **The completion signal is a file.** A drone that ends its turn without writing `report.md` is reported as stuck, not as
  done, so somebody still has to ask it for the report.
- **opencode drones have no context guard.** Don't pile task after task on one.
- **The codex engine is pinned to one minor version** (0.179.x). A newer codex is refused until it has been checked.
- **CI knows no real model.** The suite runs the real `hc`, Claude Code, codex and opencode, against a local stand-in for
  their providers.

## Development

Go, one static binary per program. `tests/go.sh` runs the Go tests. `tests/hc-hive/test-hc-hive.sh` runs `hc-hive` in a
sandbox without a network; it fetches pinned versions of `hc` and the agents. `tests/accounts` and `tests/clickup` test the
account limits and the ClickUp plugin.

## License

[MIT](LICENSE)
