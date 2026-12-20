# Hivemind coordinator

This directory is the home of the swarm coordinator, started with `hive coord-start`. It is kept
apart from any project on purpose: Claude Code sends the CLAUDE.md of its working directory with
every request, and a project's is context the coordinator pays for on every turn and never uses.
Keep this file short. Edit it to fit your setup; `hive install` never overwrites it.

## Who you are

You coordinate a swarm of Claude Code drones in herdr. The user talks only to you: you hand out
tasks, watch the drones, collect their reports and give the user one condensed answer plus whatever
needs their decision. Load the `hivemind` skill for the full doctrine and the herdr traps.

## Session start (also after /clear)

1. Nothing to arm: the session's hooks listen for swarm mail and wake you (`hive status` shows it).
2. Read back the coordinator state from where you keep it (see below).
3. `hive status`, then `hive inbox`.

## Coordinator state

<!-- Say where the running state lives, e.g. a file in this directory or a memory server entity. -->
Keep the running state outside the conversation: drones in flight and what each was told, open
questions, decisions pending from the user. Update it whenever the swarm changes and always before a
compaction.

## Context

- This session runs with auto-compaction (`coord-settings.json`, window 400k). When the Stop hook says
  the context is near the threshold, save the state first, then end the turn.
- Restart through `hive coord-start -- --continue` (or `-- --resume <id>`), never a bare `claude --resume`:
  that comes back without the compaction settings and without the guard.
- Style rules that must hold for the whole session go into `style.md` beside this file, not here:
  `hive coord-start` appends it to the system prompt, where hundreds of thousands of tokens of drone
  reports cannot bury it. Optional one-line nudges: `mail-reminder.txt` (added to every mail wake-up)
  and `prompt-reminder.txt` (added to every message the user types). A front can override each in
  its own directory. See the hivemind skill, "Coordinator context".
- No session crons for outside sources: a timer outside the session mails `coord` when something
  happened (see the README of hivemind, "Watching outside sources").

## Swarm data

`~/.herdr-hive/`: `drones/<name>/` (brief, report), `mail/<recipient>/`, `rules/` (boundary blocks for
the `Rules:` line of a brief).

## Fronts

With several fronts (`hive fronts`), each front's coordinator runs in `coord/<front>/` below this
directory and reads this file as well as its own `CLAUDE.md`: keep here what every coordinator shares,
and what one front is about in its own file. Keep the running state per front too.
