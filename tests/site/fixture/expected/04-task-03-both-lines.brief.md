# Brief: both

## Limits (hard)

- Never push without the owner.
- Commits without trailers.

- Only the repository named in the brief.

- Review only: change nothing.

- Analysis only.


Do it.

---
## Reporting protocol (mandatory)
When the task is finished, WRITE a report to `<T>/hive/drones/kafka/report.md`:

    STATUS: DONE | BLOCKED | FAILED
    ## Result
    <concise: what you did, what you found out>
    ## Files
    <changed/created paths, or "none">
    ## Issues
    <what went wrong, what you need, or "none">

The report is the only channel to the coordinator — nobody reads your terminal.
Without a written report the task counts as not done.
If you get stuck or need something: write a report with STATUS: BLOCKED and describe what you need.

Site footer: release the gate the moment your gated run ends;
other drones queue behind it.
