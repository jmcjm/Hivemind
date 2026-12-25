# hive-clickup: ClickUp task tracking

`hive-clickup` ties the swarm's work to tasks in ClickUp: a brief names its task, two drones on the same modules are
found before they collide, and a drone's report reaches its task by itself. It is a plugin executable speaking
[exec protocol v1](plugin-protocol.md), built from `cmd/hive-clickup` and released as its own artifact
(`hive-clickup_linux_amd64`); it is never linked into `hc-hive`.

## Enabling it on a machine

1. Put the binary where hc-hive finds it: `~/.hc-hive/plugins/bin/hive-clickup`, or `hive-clickup` on `PATH`.
2. Name it in `~/.hc-hive/hive.conf`: `HIVE_PLUGINS=clickup` (with other plugins: comma separated).
3. Copy [clickup.conf.example](examples/clickup.conf.example) to `~/.hc-hive/clickup/config` and
   [taxonomy.tsv.example](examples/taxonomy.tsv.example) to `~/.hc-hive/clickup/taxonomy.tsv`, and fill them in. Tracking is on
   once the config exists; without it a brief needs no task and the plugin makes no call.
4. `hc-hive install` adds the timer of the sync (`hc-hive-clickup-sync`, every 15 min).
5. `hc-hive ct sync` creates the taxonomy's tags in the space, and the search cache.

`hc-hive ct help` lists the commands.

Every file under `$HIVE_DIR/clickup/` keeps its format across versions: `registry.tsv`, `registry.full`,
`sync.state`, `sync.failed`, `sync.retry`, `sync.log`, `sync.lock`, `decision.last`,
`decision.lock`, `decision-info.state`, `starts/`, and `gate/<front>.<drone>.json`, the gate's hand-over to the start writes
(see below), removed as these begin.

## What the plugin does

| Where | What |
|---|---|
| brief gate (`hc-hive task`) | the brief's `ClickUp:`, `Modules:`, `Impact:` and `Collision checked:` lines; the task must exist, be open, belong to the front and have one area; collisions with tasks in progress and with the drones at work; ClickUp down = pass with a warning; `HIVE_NO_CLICKUP=1` passes on purpose. A read-only brief (its `Rules:` name a `read_only_rules` block, as hc-hive parsed them) skips collisions. |
| `task.assigned` | the start writes: modules, early status → `status_start`, the start comment, a note on each task collided with; what ClickUp does not take within the gate's 10 s budget goes to `starts/` for the sync. |
| `drone.turn_ended` | the sync, then `ClickUp <outcome>` in the turn letter's subject. |
| `drone.moved` | the task's front tag follows the drone, with a comment. |
| `drone.moved`, `drone.renamed` | the sync goes on knowing the drone's report, so it is not applied twice. |
| job `sync` | `hc-hive plugin run clickup sync`: reports to their tasks, the queued start writes replayed before them, and the full cache refresh when it is due. |
| slot `coord.creed` | how the coordinator works with tasks and decisions |
| `hc-hive ct …` | the commands [below](#commands). |

The gate and the start writes run in two processes (`brief-check`, then `task.assigned` once hc-hive
installed the brief): a check hc-hive itself refuses afterwards (boundaries) must leave no comment on
ClickUp. The gate therefore writes its result to `clickup/gate/<front>.<drone>.json` (the task as
it read it, the settled collisions and the end of the budget), and the event takes it. A record that
does not match the drone's new `meta.json` or is older than 5 minutes is not used.

## Configuration keys of the plugin

| Key / variable | Where | Meaning |
|---|---|---|
| `desc_sections` | `clickup/config` | the sections a task's description is written in, `\|`-separated; default `Problem\|Findings\|Next step\|Report`; a site writing in Polish sets `Problem\|Ustalenia\|Następny krok\|Raport`. |
| `HIVE_REPORT_ARCHIVE` | `hive.conf` | when set, a report comment names the archived path and the live one: `report: <archive> (until archived: <live>)`. |
| `HIVE_CLICKUP_API` | environment | the API's base URL; default `https://api.clickup.com/api/v2`. Tests point it at the fake. |
| `HIVE_TEST_TODAY` | environment | tests only: the date of a decision's "Coordinator's addition" heading. |

The `Rules:` keyword (or a site's own, e.g. `Granice:`) is not the plugin's business: hc-hive parses the brief's
boundary blocks with the machine's own vocabulary and hands the names to the gate.

## How tracking works

**One writer.** Everything goes through `hc-hive` and its single client, the plugin: the token comes from
`token_cmd` or `token_file` and stays in its memory, never in argv, a file, a log or a letter; four
attempts, a 429 waited out until the rate limit resets. Drones never write to ClickUp themselves: their
reports reach the task through the sync (`hc-hive plugin run clickup sync`). The coordinator reads ClickUp
freely and writes through `hc-hive ct`.

**Categories are tags**, one taxonomy for every front (`taxonomy.tsv`): a task has exactly one *front*
(`front-<name>`, the front whose coordinator leads it), at least one *module* (the systems it touches),
exactly one *area* (what the work is for; its epic is suggested as the parent) and at most one *type*
(e.g. an analysis). A tag outside the taxonomy is refused with the list of the right ones, so a typo
never becomes a tag. On the command line and in a brief a tag may be named without its prefix.

### Commands

| Command | Does |
|---|---|
| `hc-hive ct find <words> [--module M] [--area A] [--front F] [--closed]` | searches the cache (open tasks and those closed in 30 days, refreshed when older than 10 min; hc-hive's own writes show at once); filters by tag on the hc-hive side |
| `hc-hive ct new --area A --module M[,M] --name "…" --desc FILE\|--desc-text T [--type T] [--parent ID] [--status S] [--not-dup ID,…]` | creates in the caller's front; first refuses while tasks in the same area or modules look alike. `--not-dup` = "checked, not these" and lands as a comment. Refuses a task without a description (blank counts as none): it is written in the sections `## Problem`, `## Findings`, `## Next step`, `## Report` (`CU_DESC_TEMPLATE`), so the task reads without its comments |
| `hc-hive ct show <id>` | status, tags by kind, parent, subtasks, PRs from report comments, description, latest comments — a drone's first command |
| `hc-hive ct set <id> [--status S] [--comment T\|@F] [--desc FILE\|--desc-text T] [--area A] [--module +M,-M] [--type T\|none] [--parent ID] [--front F]` | `--desc` replaces the description (a blank one is refused); `--front` hands the task to another front, with a comment |
| `hc-hive ct check --module M[,M] [--impact M[,M]] [--task ID]` | collisions (below); exit 1 when there are any |
| `hc-hive ct apply <file.tsv> [--yes]` | bulk changes, a dry run unless `--yes`. Columns: id, front, area, modules, parent, current status, new status, comment. A row whose current status changed in ClickUp is skipped; a wrong field skips only that field; a second run changes nothing |
| `hc-hive ct stale [--yes]` | tasks left lying (below), a dry run unless `--yes`: a table of the caller's front's candidates with the rule and the reason. Run by hand, never on a timer |
| `hc-hive ct todo <id> "<item>" [--checklist NAME]` | an item on the task's checklist (`checklist` in the config by default), the checklist created when the task has none; an item already there is not added twice |
| `hc-hive ct sync` | refreshes the cache, creates the taxonomy's missing tags |
| `hc-hive ct sync --dry-run` | the sync's dry run: reads ClickUp and the sync's state as the sync does and prints every write it would make now — each ClickUp request (method, path, body), each letter, each line its state files would gain or lose; a later read in the run sees the writes it simulated, as the real run sees its own — then `dry run: <n> ClickUp writes, <m> letters; nothing written`. Writes nothing to ClickUp or the state files, sends no letter, does not refresh the cache; waits for a sync under way |
| `hc-hive ct ack <drone> --manual "<reason>"` | a report the sync could not apply, settled by hand; the reason goes to `clickup/sync.log` |
| `hc-hive ct decision new --name "<question>" [--task ID] [--desc FILE] [--front F]` | a decision the coordinator waits on from the owner, on the decision list (below): named `D-<n> <question>` with the next number hc-hive gives, waiting, with the caller's front (or `--front`), linked to the task it is about, whose history gets a line that it waits. A question numbered by hand (`[…]` or `D-<n>` in front) is refused, and so is the same question waiting in the front, whatever its number |
| `hc-hive ct decision answer <D-n\|id> --comment TEXT\|@FILE` | the owner's answer as a comment, the decision answered, the answer noted on the linked task; works from waiting and from info; a number on no decision or on two is refused before anything is written; a second run changes nothing |
| `hc-hive ct decision info <D-n\|id> [--add TEXT\|@FILE] [--desc FILE]` | what the coordinator adds to a decision the owner set to info (below): `--add` (old name `--comment`) appends it to the end of the **description** as a markdown section `## Coordinator's addition (<date>)`, `--desc` replaces the whole description (both: the file, then the section); the decision gets one line of a comment, `🤖 description updated: <heading> · hive-info:<digest>`, never the text itself, and goes back to waiting. The description is read as markdown and written back as `markdown_content`; one ClickUp gives only as plain text is refused rather than flattened. Only on a decision in info — a waiting or answered one is refused with a hint; a number on no decision or on two is refused before anything is written; an addition the description holds already is not appended twice; a second run changes nothing |
| `hc-hive ct decision list [--front F\|--all] [--open\|--info]` | the caller's front's decisions (or that front's, or every front's), oldest first: number, status (`waiting`, `info`, `answered`, another status by its name), age, task, question. `--open` shows waiting and info, `--info` only those the owner wants described better |
| `hc-hive ct decision number [--yes]` | numbers the decisions that have no number yet, oldest first, after the highest number given (below), and drops a hand-made `[…] ` from the front of the name; a dry run unless `--yes`, a decision renamed since it was read is skipped, a rename ClickUp refuses is counted as failed, leaves its number unused (a gap) and the run exits non-zero, a second run changes nothing |

**The brief's header** — `hc-hive task` refuses a brief without it:
```
ClickUp: abc123def
Modules: api, db
Impact: web            (or "Impact: none")
```
The gate checks, in order: the task exists (ClickUp answers a task id nobody has with 401 `OAUTH_027`,
not 404 — told apart from a rejected token, `OAUTH_025`); it is open; its one front is the briefing
coordinator's (a task of another front is taken over only on purpose: `hc-hive ct set <id> --front <mine>`);
it has one area; no collision is left unsettled. Then the brief's modules the task lacks are added to
it, an early status moves to `status_start`, the task gets a start comment (marked
`hive-start:<drone>:<time>`), and the drone's `meta.json` records `clickup_task`, `modules` and `impact`.
ClickUp being down lets the brief through with a warning — an outage must not stop the swarm — with
collisions counted on the cache as it is and on the drones at work. `hc-hive task` gives ClickUp 10
seconds in all (token, task, cache catch-up, a look at each colliding task, start writes), so a network
that drops packets holds the coordinator no longer. The catch-up asks only for the tasks changed since
the last refresh, closed ones included; the full refresh is the sync's (every 10 minutes at
most), or the gate's when the cache has not had one for an hour. A task deleted or moved out of the
space since is in no listing: the gate looks each colliding task up and drops the ones ClickUp no
longer has. A cache the gate could not catch up is said in its warning. ClickUp refusing the call
itself (any other 4xx) refuses the brief with ClickUp's message. The start writes ClickUp could not
take in time, all of them while it is down, wait in a queue (`~/.hc-hive/clickup/starts/`), and
the sync replays them before the reports; a record is queued only once `hc-hive task` is done
with it, or as a `hc-hive task` stopped by a signal exits (one killed outright leaves it for the sync to
take up a minute later), and the marker keeps a replay from doubling the start comment.
`HIVE_NO_CLICKUP=1` lets a brief without a task through on purpose. The Polish `Moduły:`, `Wpływ:`,
`brak` and `Kolizja sprawdzona:` work as well; the config's `alias_*` keys add names in other languages.

**Collisions.** The modules checked are those of `Modules:` and `Impact:`. Another task collides when it
is in an active status (`status_active`), shares a module, is not the task itself, an ancestor or a
subtask, and is not an epic (a task with subtasks; epics gather work and would always collide). A task
in an info status (`status_info`, e.g. `testing`: its code is merged) is only listed, by the gate and
`hc-hive ct check`, and needs no line below; a `Collision checked` line for it is accepted and leaves no
note on it. Every drone at work, in every front, counts too, with the modules of its brief, whatever its task's open
status. A drone is not at work when its terminal has ended, when the cache has its task closed, or when
its report, newer than its brief, says `DONE` or `FAILED`; a `BLOCKED` drone still holds its modules. Each
collision is listed with its status, front, shared modules, drone and PRs. The only way through is one
line per colliding task, with a reason:
```
Collision checked: abc124xyz — other files and tables, the PR does not touch the planner
```
A line without a reason, or for a task that does not collide, is refused. The drone's start comment
counts the accepted lines on one line (`collisions checked: N tasks (modules X, Y)`; the reasons stay in
the brief), and each task collided with gets a comment of its own (once per drone,
even with hundreds of comments after it), so the other front sees who entered its module and why;
`hc-hive ct show` counts those notes on one line instead of listing them and reads older pages of comments
until it has eight others, so they do not push a task's history out. When the budget runs out before
all the comments are made, `hc-hive task` says so in one line and the sync makes the rest. A
drone that finds it must touch a module outside its brief runs `hc-hive ct check --module X --task <its task>` and stops at a
collision, writing to the coordinator before it commits there.

**Read-only briefs skip the collisions.** A drone that only analyses or reviews changes no code, so it
cannot clash with anybody. The config's `read_only_rules` lists the boundary blocks that mark such a
brief (e.g. `read_only_rules = analysis | review`). A brief whose `Rules:` lines name one of them is
read-only, whatever other blocks they name (`Rules: repo review` too). For it the gate checks no
collision. Its `Collision checked:` lines are ignored: they refuse nothing and comment on no task.
Everything else stays: the `ClickUp:`, `Modules:` and `Impact:` lines, the task's checks (open, front,
one area), the start writes on its own task, `meta.json` and the report sync. With the key empty or
absent every brief is checked as above.

**Reports reach the task by themselves.** The protocol asks every tracked drone for:
```
## ClickUp
task: abc123def
status: <proposed>
comment: <1-3 sentences>
pr: <URL>          (one per line, optional)
branch: <name>     (optional; the protocol asks for '<task id>-<slug>')
## Prod
<what was checked in production after the deploy>   (required for status_done)
```
The drone's end-of-turn hook runs the sync the moment the report is written (in the background), and the
end-of-turn letter's subject says how it went: `ClickUp <id> → <status> ✓` or `✗ <why>`. A systemd user
timer (`hc-hive-clickup-sync.timer`, every 15 minutes) is the safety net. The sync adds one short comment — the
drone's STATUS, the proposed status, a TL;DR, PRs, branch and the report's path — and sets the status.
The TL;DR is the section's `comment:`, or without one the `## Result` section, never both, cut to about
600 characters (`CU_TLDR_MAX`) at the end of a paragraph or a sentence; the rest stays in the report.
The status: `done` and
`complete` mean `status_done`; with `status_unverified` set, `status_done` without a `## Prod` section
lands there instead, unless the task carries the `verify_exempt` tag (an analysis is done once
delivered). A closed task is never reopened. The comment ends with `hive-report:<drone>:<mtime>`, looked
for before commenting and again before a retry of the comment (an attempt that timed out may have
landed), so neither a lost state nor a lost answer doubles it; `flock` keeps the hook and the timer
apart. The
coordinator gets a `CLICKUP` letter only when a person is needed: no section, no task, a task that does
not exist, a status the list lacks, `status_done` lowered for want of `## Prod`, ClickUp failing (once;
the report is retried on every run). Reports in an older format (with an `applied:` line) and those of
drones holding no task are left alone.

**A task's life:** created by `hc-hive ct new` (`status_early` or the given status, tags, parent) → a drone
starts (`status_start`, start comment) → its report with an open PR (`in review` or what your list calls
it) → merged (`status_unverified`) → deployed and checked in production, a report with `## Prod`
(`status_done`). A drone moved to another front (`hc-hive move`) takes its task's front along, with a
comment. A duplicate found later: `hc-hive ct set <id> --status <cancelled> --comment "duplicate of <id>"`.
A small step found along the way is not a task of its own: the drone names it in its report and the
coordinator adds it to the epic's checklist (`hc-hive ct todo <epic> "<step>"`).

**Decisions** (`hc-hive ct decision`, on with `decision_list` in the config). A question only the owner can
answer lives on a list of its own, not in the conversation, where it is lost with the next compaction.
The list's first open status means waiting, its first closed one answered; name them as you like (e.g.
a red *waiting* and a green *answered*), or pick them with `decision_status_waiting` and
`decision_status_answered`. `decision_status_info` names a third, open status (e.g. *needs more info*)
the owner sets when a decision needs describing better: `clickup-sync` (on its timer) sends the
coordinator of the decision's front one letter each time a decision lands there — number, question,
link — and the coordinator answers with `hc-hive ct decision info D-<n> --add @FILE [--desc FILE]`, which
puts the decision back to waiting. **What the owner is to read goes in the decision's description, never
in a comment**: a ClickUp comment is a narrow column without markdown, and a long explanation there is a
wall of text with its formatting broken. `info` appends the addition to the description as a section of
its own and leaves only a one-line note in the comments, so the history shows when it changed. The sync reads the decision list once a run and remembers what it told
in `~/.hc-hive/clickup/decision-info.state`; a decision that goes to info and back between two runs is
not seen. Without the keys there is no info status, and a configured status the list does not have is an
error naming the list's statuses. A decision is a task of that list: its name the question in
one sentence, one front tag, a link to the task it is about, and a description in four parts:
- **Context**: what is being decided and why now, with a link to the report;
- **Options**: numbered, each with its cost, and the coordinator's **recommendation**;
- **Without a decision**: what happens or stays blocked meanwhile;
- **Report**: the path of the report the options come from.

The answer is a comment written by `answer` (dated, with the front), whatever way the owner gave it.
Decisions stay out of the cache: they never show up in `ct find`, duplicates, collisions or `ct stale`.

**Decision numbers.** hc-hive numbers every decision, never a person: `new` names it `D-<n> <question>`,
where `n` is the highest number given so far plus one: the highest on the list (every front, open and
closed) or the one kept in `~/.hc-hive/clickup/decision.last`, whichever is higher. So a number is
never given twice, not even after the answer, and not after the decision with the highest number is
deleted or archived (archived tasks are not on the list): the file remembers it on this machine. Without
the file the highest number on the list counts. A question with a number of its own in front (`[…]` or
`D-<n>`) is refused; two questions are two decisions, never `5a` and `5b`. The owner answers by number
("D-7 ok"), and `answer`, `list` and the duplicate check go by it or by the question without it.
`new` reads the highest number, writes it to `decision.last` and only then creates the decision, all
under a lock in `~/.hc-hive/clickup/`, so two fronts on one machine never draw the same number;
coordinators on two machines are not covered, neither by the lock nor by the file. A number is taken
before ClickUp is asked: a create or a rename that fails leaves a gap in the numbers, and gaps are
fine, a number given twice is not.
Decisions made before the numbering get theirs with `hc-hive ct decision number` (a dry run, then `--yes`).

**Tasks left lying** (`hc-hive ct stale`). A task moved when it was updated, commented on, or reported on
by a drone whose `meta.json` or brief names it. Rule 1: a task in `stale_testing` (default
`status_unverified`) not moved for `stale_testing_days` (7) goes to `stale_testing_to` (default
`status_done`). Rule 2: a task in `stale_hold` (e.g. `on hold | backlog`) not moved for
`stale_hold_days` (14) goes to `stale_hold_to` (e.g. `cancelled`), unless the brief or `meta.json` of
a drone alive or changed within those days names it; off until both keys are set. A person's task
(assigned to anybody, or with a tag of `stale_human_tags`) is never moved by rule 2, only listed as
`CHECK` for a person to settle. So is a task the swarm never worked on: no drone's directory names it
and none of its latest 25 comments has a line of its own `hive-start:<drone>:<time>` or
`hive-report:<drone>:<mtime>`, as the swarm writes them. Only the tasks of the
caller's front (`HIVE_FRONT`) are candidates. An epic with an open subtask is never stale. `--yes`
writes through the same client as `apply`: the status, then a comment with the rule and the date of
the last movement; a task changed in ClickUp since it was read is skipped, and a second run changes
nothing. A comment that fails after its status was set is printed in the `FAILED` line as the
`hc-hive ct set <id> --comment '...'` that adds it.

## Tests

- `tests/clickup/test-clickup.sh` runs the plugin against a fake ClickUp server (`tests/clickup/fakecu`, over
  `internal/clickupfake`), under a small stand-in for hc-hive (`tests/clickup/host`). `HIVE_CLICKUP_BIN` names another build
  of the plugin. hc-hive itself with the plugin is in `tests/hc-hive`.
- `plugins/clickup/*_test.go`: what needs a library call (the retry guard, the catch-up racing a slow full refresh).
