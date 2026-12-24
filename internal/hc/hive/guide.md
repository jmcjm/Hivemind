# hc-hive: the coordinator's guide

How to run a swarm well. The rules themselves are in your system prompt; this is the longer part, to read
before your first brief and when something is stuck. `hc-hive <command> --help` has every option, `hc --skill`
explains hc.

## The flow

    hc-hive task <drone> <brief file|->      starts the drone, or gives a running one its next task
    HIVE-MAIL …                              a letter woke you
    hc-hive inbox                            read all of them
    <drone directory>/report.md              the result; the letter names the path
    hc-hive send <drone> '<subject>' --body '<text>'
    hc kill <drone>                          when nothing more is to come from it

Hand out the work, tell the human what runs, and end your turn. Mail wakes you, idle or in the middle of a turn.
Do not wait in a loop. Within one turn, `hc wait <drone> --timeout N` waits for a drone's turn to end.

## Splitting the work

- Split where the pieces are independent: a repository, a layer, a service. Two drones on the same files are a
  conflict, not twice the speed.
- Give a drone a worktree or clone of its own when it changes code.
- For a short piece of research that nobody has to watch or resume, your own subagents are cheaper than a drone.
- Have work that matters reviewed by a fresh drone, which has not seen the author's reasoning.

## Writing a brief

The drone knows nothing of your conversation. It gets the brief, the `CLAUDE.md` files, and the reporting protocol
that `task` appends by itself. A brief says:

- **Goal**, and how the drone can tell that it is done.
- **Boundaries**: what it must not touch. Drones run with permission checks off and ask about nothing. The line
  `Rules: repo review` pastes `common.md`, `repo.md` and `review.md` from the machine's rule blocks; bounds of this one
  task go under `## Boundaries`. A brief with neither is refused.
- **Exact places**: full paths, repositories, branches, tables. Not "fix the service".
- **Evidence** to bring back: test output, query results. Without it you get an optimistic "done".
- What the human has forbidden or already approved. Their consent for one thing is not consent for the next.
- If it runs the full test suite or a heavy build: only inside `hc-hive gate enter '<what, ~N min>'` and
  `hc-hive gate release`. The gate is one for the whole machine.

`Context: large` turns the drone's context limit off for this task, `Context: 900k` sets it. Use it for one big task,
not to pile tasks onto one drone.

A Claude Code the human started in a terminal of its own (`hc ls`) becomes a drone with its conversation:
`hc-hive adopt <name> <terminal>`. Only when the human asks: it runs without permission prompts from then on.

## Letters, and what to do

| Letter | What to do |
|---|---|
| a question, a blocker | Answer first, before reading anything else. If only the human can decide, say so to the drone and ask them. |
| `turn ended (report: DONE)` | Read the report, check its evidence, then end the drone or give it the next task. |
| `turn ended (report: BLOCKED)` | Read the report's Issues. Settle them, and tell the drone by letter to go on. |
| `context limit 600k … handoff` | The drone stopped with a handoff. One big task that should go on: a letter is enough, it is held only once. Otherwise end it and start a fresh drone from the handoff, in the same turn. |
| `turn failed` | The model or its account refused the turn. The letter has the reason; `hc-hive accounts` shows the limits. |
| `stuck` | It says since when and what to do. Look first: `hc read <drone>`. |
| `died` | Killed or crashed without a report. `hc-hive revive <drone>` brings it back in its conversation. |
| `stranded` | A drone has not read a letter for half an hour. Look whether it is alive. |

A turn that ends without a report wakes nobody: mostly a drone that waits for its own tests.

A successor starts from the old drone's report and the code, not from its author. End the old drone in the turn in which
the new one starts; every further turn of a large session sends its whole context again.

## Accounts and engines

A new drone lands on the account with room, by priority in `accounts.conf`. `hc-hive accounts` shows the limits and the
next pick, `--refresh` measures them now, `task --account NAME` names one. `--engine codex` or
`--engine opencode --model <provider>/<model>` runs a drone on another agent.

## Other machines

`hc-hive task <drone> <brief> --on <machine> --cwd <directory there>` (machines: `hc machine ls`). The drone sees only
that machine's files. Report and letters come here as any other's.

## Fronts

A front is a separate swarm with its own coordinator, drones and mail: `hc-hive --front <name> coord-start`. One line in
`fronts/<name>/description` in the data directory says what it is about. `<front>:coord` is another coordinator's address.
`hc-hive move <drone> <front>` hands a drone over, with its files and mail; a running one goes on in its conversation.
`hc-hive rename <old> <new>` does the same for its name; letters to the old one still reach it.

## Your own memory

A compaction replaces your conversation with a summary. Keep the state in a file outside it: drones in flight and
what each was told, open questions, decisions the human owes you. Update it when the swarm changes. What you need to
know in every session belongs in the `CLAUDE.md` of your working directory, kept short: it is sent with every request.

To watch something outside the swarm (a chat, a tracker, a CI run), do not poll it from this session. A timer of the
system runs a script that calls `hc-hive send coord '<subject>' --body '<text>'` when something happened.
