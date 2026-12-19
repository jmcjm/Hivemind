# hive-slack — the Slack watch as an external plugin

`hive-slack` tells the coordinators about new Slack messages they wait on: in the direct messages and
channels a machine names, in the threads a coordinator lists, and in the threads answered inside the
watched conversations. It is a plugin executable speaking exec protocol v1
(`docs/plugin-protocol.md`), built from `cmd/hive-slack` and released as its own artifact
(`hive-slack_linux_amd64`); it is never linked into `hive`.

It is the Go form of the shell watch `slack-watch.sh` and takes over that watch's configuration and
state files unchanged. Everything particular to a site (people, channels, fronts, the model, the
account, the hours) lives in those files and in `hive.conf`, never in the code.

## Enabling it on a machine

1. Put the binary where hive finds it: `$HIVE_DIR/plugins/bin/hive-slack`, or `hive-slack` on `PATH`.
2. Name it in `$HIVE_DIR/hive.conf`: `HIVE_PLUGINS=slack` (with other plugins: comma separated).
3. Write `$HIVE_DIR/slack-watch.conf` (below). Without it every run says `nothing to watch` and the
   plugin adds no text to the coordinator's rules.
4. Choose when it runs. The default calendar is every ten minutes around the clock; a site that
   reads Slack in working hours only says so in `hive.conf`, several expressions separated by `;`:

   ```
   HIVE_JOB_SLACK_WATCH_CALENDAR=Mon..Fri *-*-* 07..15:00/10:00;Mon..Fri *-*-* 16:00:00
   ```
5. `hive install` renders `hive-slack-watch.service` and `.timer` from the plugin's manifest and
   enables the timer. The service runs `hive plugin run slack watch`: one run at a time, ended after
   6 minutes.
6. Log the reader's account into the Slack plugin of Claude Code (`/mcp` in an interactive session
   on that account). `hive slack watch --dry-run` then shows what a run would mail.

`hive slack watch` runs the watch once by hand, exactly as the job does; `--dry-run` prints the
letters instead of sending them and moves no marker and no counter.

## slack-watch.conf

One entry per line, `#` starts a comment, a line of any other shape is ignored.

| Line | Meaning |
|---|---|
| `dm <name> <channel id> [front]` | a conversation to watch (a DM or a channel), named `<name>` in letters. With a front, every message of it goes to that front's coordinator; without one, the reader says which front each message is about. A front that does not exist is warned about and ignored. |
| `self <user id>` | the owner: their own messages are never mailed |
| `model <alias>` | the reader's model (default `haiku`): it only copies |
| `command <path>` | the reader's executable (default `claude`) |
| `account <name>` | the Claude Code account the reader runs on: `default` (`~/.claude`), a named account (`~/.claude-<name>`), or an absolute config directory. Unset: the job's own `CLAUDE_CONFIG_DIR`. |
| `fail_limit <n>` | failed runs in a row before the DOWN letter (default 3) |
| `ok_limit <n>` | runs in a row that work before the OK letter (default 2) |
| `read_timeout <seconds>` | the reads of one run, both readers together (default 300) |
| `kill_after <seconds>` | grace after SIGTERM for a reader that ignores it (default 20) |

`HIVE_SLACK_FAIL_LIMIT`, `HIVE_SLACK_OK_LIMIT`, `HIVE_SLACK_READ_TIMEOUT` and `HIVE_SLACK_KILL_AFTER`
in the environment win over the file; `HIVE_SLACK_CONF` names another conf. The keys below `model`
are new: the shell watch skips them, so one file serves both while a machine switches.

Example (placeholders):

```
dm <PERSON> <DM_CHANNEL_ID>
dm <CHANNEL_NAME> <CHANNEL_ID> <FRONT>
self <OWNER_USER_ID>
model haiku
account default
```

Threads are not listed here. A coordinator that waits on a thread adds
`THREAD-<channel id>-<thread ts> <ts> [front]` to `$HIVE_DIR/slack-watch-last.txt`: replies newer than
`<ts>` are mailed (the thread's own ts: every reply), to `front` when given, else to the front of the
conversation's `dm` line, else to the default front. It takes the line out when it no longer waits.

## What a run does

1. **Lock.** One run at a time: `hive plugin run` holds `$HIVE_DIR/slack/.job-watch.lock`, and the
   watch itself `$HIVE_DIR/slack-watch/.lock`, the shell watch's lock, so the two never run on top of
   each other while a machine switches. A run that finds it held prints
   `slack-watch: previous run still going — skipped`.
2. **Preflight.** The reader's account must not allow any Slack tool beyond the two read tools (its
   `settings.json`, `settings.local.json`, the state directory's `.claude/` settings, and that
   directory's `allowedTools` in the account's `.claude.json`). A rule such as `mcp__*` or the whole
   Slack server fails the run: `--settings` adds to those settings, it does not replace them.
3. **Plan.** Every `dm` line is read with `slack_read_channel` (at most 50 top-level messages) from
   its marker, or from 7 days back when the marker is newer: Slack lists a thread under its parent
   only, so a reply written today to an older thread is seen only when the read reaches its parent.
   Every `THREAD-` line is read with `slack_read_thread`, without `oldest` (Slack drops the replies
   with it). A marker more than 30 s in the future is dropped and logged; that key is read from the
   start once.
4. **Read.** A headless Claude Code (`claude -p`, the conf's model, effort low, thinking off, hooks
   off, `--permission-mode dontAsk`, built-in tools limited to `ToolSearch`, `--settings` allowing
   only the two read tools and denying every Slack write tool, browser and Zapier servers and the
   built-in tools that act) makes all the reads and returns the raw messages as JSON
   (`--json-schema`). Its whole session (`stream-json`) is kept in `last-output.json`, its stderr in
   `last-stderr.txt`.
5. **Check.** A run where nothing was really read is a failure, not silence: the reader exited
   non-zero or ran out of time, gave no usable JSON, reported an error, started without a connected
   Slack server, made no Slack read, or every read failed. A key the reader answered without calling
   its read tool counts as a failed read. Which messages belong to a key is decided by Slack's own
   answer to that key's read, never by the reader's copy: a message listed under the wrong key goes
   to every key whose read returned it, and one no read returned is dropped. Authors' names for
   letters come from Slack's answer, without e-mail addresses.
6. **Threads in the conversations.** A thread whose latest reply (as Slack shows it, to the second)
   is not older than what was seen of it is due; at most 10 a run, the newest first, read by a second
   reader with the time left (`last-output-threads.json`, `last-stderr-threads.txt`). A conversation's
   threads are checked from the run it was first read; their history is never mailed. A thread with
   a `THREAD-` line is left to that line. A second reader that fails does not fail the run.
7. **Decide.** New is newer than the key's marker and not the owner's. A conversation read for the
   first time only gets its marker. One letter per conversation and front; a thread reply also sent
   to the conversation is listed once. A message Slack's answer holds but the reader did not list
   gets a note without its text. Control characters other than newline and tab are taken out.
8. **Mail.** Every letter goes through `hive send coord` as sender `slack-watch`, to its front.
9. **Move the markers** only once every letter was delivered, merged into
   `slack-watch-last.txt` as it is now (a coordinator may have added or removed a thread meanwhile),
   only ever forward, never past now + 30 s; the thread state moves with them. A letter not delivered
   leaves both as they were: the next run mails it again.

## Letters

| Subject | When |
|---|---|
| `SLACK: <who> <excerpt>` | new messages in a conversation; `<who>` as the conf names it |
| `SLACK: <who> (thread) <excerpt>` | the newest of them is a thread reply, or the letter is for a `THREAD-` line; a thread in a conversation the conf does not name is named after the author of its newest reply, else its channel id |
| `SLACK: <who> — the reader skipped message <ts> from <author>, read it in Slack` (or `<n> messages, read them`) | Slack's answer holds a new message the reader did not copy; once, and the marker moves past it |
| `SLACK WATCH DOWN: <first error>` | `fail_limit` failed runs in a row; one letter per outage |
| `SLACK WATCH OK again` | `ok_limit` runs in a row worked after a DOWN letter |
| `SLACK WATCH: cannot read <who>: <error>` | one conversation, thread line, or a conversation's threads (`<who> threads`) failed `fail_limit` runs in a row while the run worked; to its front |
| `SLACK WATCH: <who> read again` | `ok_limit` reads of it in a row worked after that letter |
| `SLACK WATCH: the reader asked for denied tools: <tools>` | the session was refused a tool (a watched message may be trying to steer it); at most once an hour |

Each body of a `SLACK:` letter holds, per message, `[<local time>] <author> — channel <id>, ts <ts>`
(with `, thread <ts> ("<how the parent begins>")` for a reply) and the full text. The plugin's text
slots `coord.creed` and `skill.doc` tell the coordinator what these letters mean; the manifest
declares the labels `SLACK:` and `SLACK WATCH` as `SLACK`.

## Files

All under `$HIVE_DIR`, in the formats the shell watch used. The state directory is mode 700: it holds
message text.

| File | Format |
|---|---|
| `slack-watch.conf` | above |
| `slack-watch-last.txt` | `<key> <ts>` per line, `<key>` a channel id or `THREAD-<channel>-<thread ts>`, a thread line optionally with a third field, its front; rewritten atomically |
| `slack-watch/threads.txt` | `CHECKED <channel> <ts>`: when the conversation's threads were last checked (the start of that run); `SEEN <channel>-<thread ts> <ts>`: how far a thread was read, kept only while newer than its `CHECKED` |
| `slack-watch/.failures` | three lines: failed runs in a row, the first error of the streak, when it began (`YYYY-MM-DD HH:MM`) |
| `slack-watch/.down-notified` | the DOWN letter went out; one line, when the outage began |
| `slack-watch/.up-runs` | during an outage, the runs in a row that worked |
| `slack-watch/read-failures/<key>` | two lines: one key's failed reads in a row, its last error; `<key>.notified` (empty): its letter went out; `<key>.up`: its reads in a row that worked since. `<key>` is a channel, a `THREAD-` key, or `AUTO-<channel>` for a conversation's threads |
| `slack-watch/.denials-notified` | empty; its mtime is when the last denial letter went out |
| `slack-watch/.lock` | the run lock, shared with the shell watch |
| `slack-watch/last-output.json`, `last-output-threads.json` | the readers' sessions |
| `slack-watch/last-stderr.txt`, `last-stderr-threads.txt` | the readers' stderr |
| `slack-watch/answer.json`, `answer-threads.json`, `plan-threads.json` | the checked answers and the thread plan, for a human looking into a run; not read back |

The shell watch's `marks-next.json`, `threads-next.txt` and `denials.txt` were intermediate files;
the plugin does not write or read them and they can be deleted.

## Switching a machine from the shell watch

The plugin reads the shell watch's files as they are: nothing is converted, and a machine can go
back by re-enabling the old timer.

1. Install the `hive-slack` binary (step 1 above) and check it reads what the shell watch reads:
   `hive slack watch --dry-run`. Letters it prints are what the next real run would mail; no state
   moves.
2. If the shell watch's timer ran in working hours, put that calendar in `hive.conf`
   (`HIVE_JOB_SLACK_WATCH_CALENDAR=…`, the timer's `OnCalendar=` lines joined by `;`).
3. If the shell watch's units or script come from a dotfile manager, take them out of it first, or
   its next apply brings them back.
4. Add `slack` to `HIVE_PLUGINS` in `hive.conf` and run `hive install`. It writes
   `hive-slack-watch.service` and `.timer` in place of the shell watch's units of the same name,
   then reloads systemd and enables the timer. A run of the shell watch still going finishes first:
   the plugin's run waits for nothing and skips while that lock is held.
5. `systemctl --user list-timers hive-slack-watch.timer` shows the next run;
   `journalctl --user -u hive-slack-watch` shows each run's log lines (`slack-watch: …`).
6. Remove the shell script when the plugin has run for a while. Its state files stay: they are the
   plugin's.

Going back: `HIVE_PLUGINS` without `slack`, `hive install` (it removes the plugin's units), and
restore the shell watch's units.

## Behaviour that differs from the shell watch

- The job runs through `hive plugin run`: the core's lock and 6-minute limit around the watch's own,
  and the timer is rendered by `hive install` (`AccuracySec=1min`, `Persistent=true`: a run missed
  while the machine was off happens once at boot).
- The default calendar is every ten minutes; working hours are set per machine.
- New conf keys: `command`, `account`, `fail_limit`, `ok_limit`, `read_timeout`, `kill_after`. With an
  `account`, the DOWN letter names it instead of "the default account".
- Members of the reader's answer that the schema does not define (`_thread`, `_parent`, …) are
  ignored; the shell watch dropped only `_slack_name`.
- Conversations seen for the first time get their marker lines in channel order, not in the order
  they were read.
- The intermediate files listed above are no longer written.

## Tests

`plugins/slack` runs the watch as the job does, on a scratch `HIVE_DIR`, with the reader's answers from
a replay file (`HIVE_SLACK_REPLAY`, one file answering both reads) or from recorded sessions played by
`testdata/fake-claude`, which exercises the real reader's command line, environment, exit codes and
timeouts. No Slack, no Claude, no real hive directory.

- `cases_test.go`: every case of the shell watch's own suite, one subtest each, under the shell
  case's name without its `t_` prefix.
- `takeover_test.go`: state files written by the shell watch itself (`testdata/takeover`), carried on
  without mailing anything again or skipping anything new; its outage files; its lock held.
- `watch_test.go`: the outage letters, a conversation that keeps failing, what the session reports,
  the reader's command line and account, a reader that ignores SIGTERM, the preflight, an undelivered
  letter, markers in the future, and the exec protocol.
