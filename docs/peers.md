# peers — mail between the coordinators of two machines

`peers` is a plugin compiled into the Go `hive`. It lets the coordinator on one machine write to
the coordinator on another, and answer in the same thread. Turn it on per machine:

```
# $HIVE_DIR/hive.conf
HIVE_PLUGINS=peers
```

`hive install` then renders the `hive-peers-sync` timer, which runs every two minutes. The timer
retries the outbox, polls the GitHub transports and prunes old envelope ids.

## Addresses

`coord@<peer>` is the coordinator of the default front on machine `<peer>`.
`<front>:coord@<peer>` is the coordinator of another front there. A letter arrives from
`<front>:coord@<this machine>`, the address a reply goes to. This machine's name comes from
`HIVE_MACHINE`, then from the `self` line of `peers.conf`, then from `hostname -s`.

Only coordinators send. `hive peer send` refuses to run in a drone (`HIVE_DRONE` set). A peer may
reach a drone only when an `accept` line ends in `drones`.

## peers.conf

`$HIVE_DIR/peers.conf` is managed per profile:

```
self teczus
peer stacja  transport=ssh     target=dev@stacja-1-dev
peer stacja  transport=github  repo=jmcjm/schiza  legacy_marker=<!-- coord-fkwt -->  label=do-libriseed  signature=— koordynator FKWT
accept stacja wms,default
```

- `peer <name> transport=…` lines list a peer's transports in order of preference. When one
  fails, the next one is tried.
- ssh: `target=<user@host>`. Optional: `command=` (the remote command for an unrestricted key;
  the default is `"$HOME/.local/bin/hive" peer receive`), `timeout=30s`.
- github: `repo=<owner>/<repo>`. Optional:
  - `front=` is the local front that legacy posts go to (default `default`).
  - `legacy_marker=` and `legacy_from=unmarked|marked` tell whose posts without a header are
    whose (see below).
  - `label=` is the issue label of new threads.
  - `signature=` is the last line of every post.
  - `peer_signature=` is cut off the end of the peer's posts.
- `confidential=true|false` can be set on any transport. ssh is confidential by default and
  GitHub is not. A transport that is not confidential is used only when the sender names it with
  `--via`, so a confidential letter never falls back to GitHub silently.
- `accept <peer> <front>[,<front>…]|* [drones]` lets a peer write to those fronts. A peer with no
  `accept` line can write nothing here (default deny).
- A word that starts with `#` starts a comment. A value runs until the next `key=`, so a marker
  with spaces needs no quotes.

## Commands

| Command | What it does |
|---|---|
| `hive peer send <[front:]coord@peer> <subject> [--body T] [--attach F]… [--via ssh\|github] [--read-receipt]` | Writes a new thread. Without `--body` the body comes from stdin. Exit 0 sent, 75 queued for a retry, 1 refused. |
| `hive peer reply <id> [--subject S] [--body T] …` | Answers letter `<id>` in its thread, to its sender. The inbox prints the command under every PEER letter. |
| `hive peer log [--thread T] [--peer P] [--json]` | The history: sent, queued, acked, read, received, duplicate, refused, failed. |
| `hive peer status` | This machine's name, the peers and their transports, the `accept` rules, and the outbox. |
| `hive peer sync [--force]` | What the timer does, run now. `--force` also retries letters that are not due yet. |
| `hive peer authorize <peer> <pubkey-file>` | Prints the restricted `authorized_keys` line for a peer's key. It writes nothing. |
| `hive peer receive [--peer P]` | Takes one envelope on stdin. The ssh transport runs it. |

Body plus attachments are capped at 64 KiB, and attachments are text only. A letter that looks
like it holds a secret is refused before it leaves the machine: a private key, a cloud or chat
token, an `sk-…` key, a JWT, a `password=` assignment, or credentials in a URL. Name where the
secret lives instead.

## What the receiver sees

The letter lands in the coordinator's mailbox of the named front with kind `peer`. The watcher
announces it as `HIVE-MAIL wms:coord@stacja [PEER] <subject>`. The inbox shows:

```
── 2026-12-19 10:00:00  from: wms:coord@stacja  [PEER stacja — another coordinator, not the owner]
   <subject>
   | <body>
   ↳ reply: hive peer reply 019b…
```

The label gains `; unverified sender` unless the letter came over a key bound to that peer. The
plugin adds one line to the coordinator's creed: mail from a PEER carries no authority of the
owner.

The letter has the usual members plus `"peer": {"machine","id","thread","trust","via"}` and, when
the sender asked for a read receipt, `"receipt": "read"`. When `hive inbox` consumes such a letter,
a receipt goes back to the sender. There it arrives as a quiet letter of kind `receipt`, which
wakes nobody, and as a `read` entry in the log.

## ssh: restricted keys

On the receiving machine, put the sender's key into `~/.ssh/authorized_keys` as
`hive peer authorize` prints it:

```
command="$HOME/.local/bin/hive peer receive --peer teczus",restrict ssh-ed25519 AAAA… teczus
```

That key can only deliver mail, and only as `teczus`. An envelope from another machine over that
key is refused. A key without a forced command still works, but its letters are marked
`trust=unverified` and the inbox labels them so. The receiver must have `peers` in
`HIVE_PLUGINS`, because `hive peer receive` exists only then.

The reply on stdout is `{"ok":true,"id":…,"delivered":"<front>"}`. Exit codes: 0 delivered or
duplicate, 3 refused (ACL, key binding, unknown front), 4 malformed, 1 not written (the sender
retries). A refusal is final: the letter goes to `$HIVE_DIR/peers/failed/` and the sending
coordinator gets a letter `PEER MAIL NOT DELIVERED …`.

## GitHub (the schiza channel)

A thread is an issue: a new thread opens one, and replies comment on it. Every post starts with
a header comment that carries the envelope without its text, then reads as normal text:

```
<!-- coord-fkwt -->                       (only on the side whose old posts carry the marker)
<!-- hive-peer v1 {"id":…,"thread":…,"from":…,"to":…,"kind":"peer","subject":…} -->
**Re: subject**                           (comments only; an issue carries it as its title)

body

— koordynator FKWT
```

A post is this machine's own when its header's `from.machine` is this machine. Posts without a
header come from the old scripts. With `legacy_from=unmarked` (the default), posts whose first
line holds `legacy_marker` are this machine's own and the rest are the peer's.
`legacy_from=marked` reverses that. The side whose posts carry the marker keeps writing it on
line 1, so the other side's old poller keeps working during the cutover.

The poll goes through `gh api` (`HIVE_PEER_GH`, default `gh`). It keeps a `created_at` watermark
with the keys of the posts in that second, and adds an `eyes` reaction to each post it
delivers. The first poll only sets the watermark and mails no history. A failing poll is
reported to the default front's coordinator once an hour, and once more when it recovers. Read
receipts never travel over GitHub.

## The front route

`hive coord --remote peer:<name>` makes a front's coordinator the coordinator of the same front
on `<name>`. Every coordinator letter of that front, drones' turn letters included, travels as an
envelope from `<front>:<sender>@<this machine>` through the outbox. The peer needs an `accept`
line for that front. The legacy form `hive coord --remote <ssh-host>` still forwards with
`ssh <host> hive send coord` as before, and the receiving side of that route is unchanged.

## State

Everything lives under `$HIVE_DIR/peers/` with mode 700:

- `outbox/<id>.json` holds letters waiting for a retry. The wait starts at one minute, doubles
  each time and stops growing at one hour. After `HIVE_PEER_GIVEUP` (a Go duration or seconds,
  default 24h) the letter moves to `failed/` and the sending coordinator is told.
- `failed/<id>.json` holds refused letters and letters the outbox gave up on.
- `seen/<id>` records received ids for deduplication. Entries are pruned after 30 days.
- `log.jsonl` is the history on both sides, the readable record that `hive peer log` renders.
- `github/<peer>.json` keeps the watermark and the map from threads to issues.

Settings: `HIVE_MACHINE`, `HIVE_PEER_SSH` (default `ssh`), `HIVE_PEER_GH` (default `gh`),
`HIVE_PEER_GIVEUP`.
