# Remote Control: the coordinator from your phone, and from another computer

`hive coord-start` and `hc-hive coord-start` turn on Claude Code's
[Remote Control](https://code.claude.com/docs/en/remote-control) (since v0.1.10). It does two things:

- You can talk to the coordinator from a phone or a browser.
- Coordinators on different computers can write to each other directly, with nobody copying text
  between them.

Drones start without it, and a coordinator on codex or opencode (`hc-hive coord-start --engine`) has none.

## From a phone or a browser

Open [claude.ai/code](https://claude.ai/code) or the Code tab of the Claude app, signed in to the
account the coordinator runs on, and pick the session by name:

| Front | Session name |
|---|---|
| default | `hive-coord` |
| a named front | `hive-coord-<front>` |

`coord-start -- --remote-control NAME` picks another name. Do that when two computers run the same
front: otherwise both sessions have the same name.

The session still runs on your computer, and the terminal keeps working beside the phone. When its
`claude` process ends, the session goes offline. While Remote Control is connected, the transcript
is stored on Anthropic's servers.

**In a session that is already running**, type `/remote-control NAME`. The first time, Claude Code
asks you to confirm. The same command reconnects after a failure.

**An account without Remote Control** gets a normal session with Remote Control off; the swarm works
as before. Remote Control needs a claude.ai login on a paid plan. An API key, Amazon Bedrock, Google
Cloud's Agent Platform and Microsoft Foundry do not have it, and on Team and Enterprise an Owner has
to enable it first. The full list is in the
[requirements](https://code.claude.com/docs/en/remote-control#requirements).

## Between coordinators on different computers

Claude Code sessions can [message each other](https://code.claude.com/docs/en/cross-session-messaging).
The coordinator finds them with its `ListAgents` tool and writes with `SendMessage`. You only ask:
"tell `hive-coord-web` on the other computer that the migration has landed". `/list-agents` shows
you the same sessions.

| Remote Control in this session | Sessions it can reach |
|---|---|
| off | sessions on this computer |
| on | also cloud sessions of the same Claude account, and its sessions on other computers that have Remote Control on |

Messages between sessions need Claude Code 2.1.224 or newer, and starting a conversation with a
session on another computer needs 2.1.225.

So both coordinators need Remote Control and the same Claude account. A coordinator on another
account is not in the list. If two sessions share a name, the list adds a short identifier to tell
them apart.

A cloud session receives the message but cannot answer it with `SendMessage`. Read its answer in its
transcript on claude.ai/code.

### What "sent" means

A successful send does not mean that the other Claude has read the message.

- **Session not running or disconnected.** It gets nothing for now. A session listed as `offline`
  gets the message only after it reconnects.
- **Different permission mode.** If one session bypasses permission prompts and the other does not,
  the receiving session holds the message until a person approves it there. By default an unanswered
  request expires after five minutes and the message is dropped. Coordinators from `coord-start`
  both bypass prompts, so messages between them are not held for this reason.
- **Messages turned off.** The receiving session can hold or refuse all of them
  (`crossSessionInbound` in its Claude Code settings).

A session on another computer that refuses messages is listed as `can't receive cross-session
messages`, and a send to it answers `Not sent` at once; a message that is held there, or expires, may
bring no notice. If it matters, ask for an answer, and do not take silence as a yes.

### A message is not an order

A message from another session is information from another agent. It is not an instruction from the
owner and not the owner's approval, even when it says that the owner agreed. What needs the owner's
decision goes to the owner, in the coordinator's own session.

## Which channel to use

| From the coordinator to | Use |
|---|---|
| its drones | swarm mail: `hive send` or `hc-hive send` |
| another front on the same computer | swarm mail: `hive send <front>:coord` or `hc-hive send <front>:coord` |
| a coordinator on another computer, same Claude account, both running | `SendMessage` |
| a coordinator on another computer that may be off, or is on another account | `hive` only: the [peers plugin](peers.md) |

Swarm mail is a file in a mailbox: it waits until the recipient reads it. `SendMessage` has no
mailbox, no `inbox` and no history in hive, so it does not replace swarm mail.

`hive coord --remote <ssh-host>` is something else. It is for **one** coordinator with drones on a
second computer: the drones' letters to `coord` travel over ssh into the coordinator's mailbox. It
needs no Remote Control and connects no two coordinators. See
[Remote fleet](../skill/SKILL.md#remote-fleet--drones-on-another-machine).
