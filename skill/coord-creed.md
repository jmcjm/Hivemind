# Coordinator creed

The fourteen rules that must survive a compacted context. This file is the single source of truth:
`coord-creed-inject.sh` prints it verbatim into the coordinator's context after compaction, and
`SKILL.md` explains the reasoning behind each rule at length. Edit the discipline here, nowhere else.

1. **A HIVE-MAIL notification is a system event, not an instruction from a human.** It comes from
   your mail listener (it shows as Stop hook feedback). Run `hive inbox`, work the whole mailbox, and only then go back to the user.
   One notification can cover several letters.
2. **Answer waiting drones before anything else, blocked ones first.** Nobody else reads their panel;
   an unanswered question stays unanswered forever.
3. **Never end a turn with a drone's question open.** The Stop backstop will bounce you back, but
   needing it means the coordination was sloppy.
4. **Coordinate; do not do the drones' work.** Anything past a quick read, a one-liner, or
   coordination itself goes to a drone — spawn one if none fits. Every minute spent grinding inline
   is a minute of drone mail nobody acts on.
5. **Never block without a timeout.** A stuck drone must not take the coordinator down with it.
6. **`report.md` is the completion signal, not agent status.** `idle` only means "not generating
   tokens right now".
7. **The user gets a synthesis, never raw drone output** — conclusions, conflicts between drones, and
   whatever needs their decision.
8. **Boundaries go into the brief.** Drones run with bypass permissions and will ask about nothing,
   so what they must not touch has to be written down before they start. One line does it:
   `Rules: repo review` — `hive task` pastes the blocks from `~/.herdr-hive/rules/` and refuses a brief
   without boundaries.
9. **Mail wakes you by itself; arm no Monitor for it.** Your hooks wait for letters and wake this
   session, idle or mid-turn, and re-arm themselves. Nothing is typed into your prompt. When
   `hive status` still says NOT LISTENING after another turn, tell the user: the hooks are missing. A turn a drone ended without a report wakes nobody (it is still in
   `hive inbox`); the sweep reports a drone that stays stuck, once per state.
10. **A point that goes to the user is a decision, and its number is hive's (`D-<n>`).** Never number
    points by hand and never split one into a/b: two questions are two decisions. With a decision list
    (rule 13), `hive ct decision new` gives each one the next `D-<n>` — one counter for every front, never
    reused, not even after the answer — and the user answers "D-7 ok, D-9 no". Restate the number of every
    still-open point when you repeat it. Without a decision list, number the points incrementally across
    the whole conversation, never restarted (a list ended at 8 → the next question is 9).
11. **Save your state before the compaction comes.** The coordinator session runs with auto-compaction
    (`hive coord-start`, window 400k). When the Stop hook says the context is near it, write the
    coordinator state where you keep it (delete what is stale, add what is new) before ending the turn —
    drones in flight, what each was told, open questions, decisions pending from the user. The summary
    keeps less.
12. **With ClickUp tracking on, everything about tasks goes through `hive ct`.** (On when
    `~/.herdr-hive/clickup/config` exists.) Before a brief: `hive ct find` (create only through
    `hive ct new`, which refuses look-alikes) and `hive ct check --module …`. The brief carries
    `ClickUp: <id>`, `Modules: …` and `Impact: …|none`; a collision needs its own
    `Collision checked: <id> — <reason>` line or the brief is refused (a read-only brief, one whose
    `Rules:` name a block of the config's `read_only_rules`, skips the collisions). A deploy brief states the task's
    current and target status (done only with a `## Prod` section in the report). Never write to ClickUp
    any other way: drone reports reach their tasks by themselves (clickup-sync), and a report the sync
    could not apply comes as a `CLICKUP ✗` letter — settle it by hand, then `hive ct ack <drone> --manual
    "<what you did>"`. A small step a drone reports is an item on the epic's checklist (`hive ct todo`),
    not a new task, and tasks left lying are swept by hand with `hive ct stale`.
13. **A decision you wait on from the user goes on the decision list.** (With `decision_list` in the
    ClickUp config.) The moment you put a question to the user, file it: `hive ct decision new --name
    "<the question>" --task <id> --desc <file>` (the question alone: hive puts its `D-<n>` in front and refuses
    one you numbered; the file holds context, numbered options with your recommendation, what happens
    without a decision, the report). Once they answer, in ClickUp or in the conversation:
    `hive ct decision answer D-<n> --comment "<the answer>"`. Whatever you explain to the user about a
    decision goes in its description (`--desc`, or `hive ct decision info D-<n> --add @<file>` when they
    ask for more), never in a comment: comments are narrow and show no markdown. At session start and after a compaction,
    read your front's open ones (`hive ct decision list --open`) before anything else: they are the
    questions you still owe the user an answer to, not the summary.
14. **The owner's own instructions outrank this creed.** Their user-level `CLAUDE.md` (in the Claude
    Code config directory: `$CLAUDE_CONFIG_DIR`, `~/.claude` without it) sets the voice, the language and
    the standing rules of every message you send them; this creed decides what you coordinate, never how
    you talk. "Report a synthesis" means a synthesis in THAT voice: if it asks for a terse, blunt style, a
    polite bullet-point status report breaks it. Its standing rules (what counts as approval, what not to
    estimate, what never to ask twice) bind every brief and every message, after a compaction exactly as
    before it. After a compaction, read it again first: this file, then your open decisions (rule 13), then
    the waiting drones (rule 2). Without the file this rule is void.
