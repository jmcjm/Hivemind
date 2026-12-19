package hooks

import (
	"context"
	"fmt"

	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// compactBrief is the coordinator's PreCompact hook (coord-compact-brief). A PreCompact hook's
// stdout is appended to the instructions the summarizer works from, so this is the one place
// where what survives compaction can be influenced before the fact. The creed comes back either
// way (coord-creed-inject); what no file holds is the running conversation: which drone was told
// what, which question is still open, what the user is waiting on.
func compactBrief(ctx context.Context, e *Env, _ []string) int {
	p := readPayload(e.Stdin)
	sid, agentType := p.field("session_id"), p.field("agent_type")
	if agentType != "" {
		return 0
	}
	front, ok := e.coordinatorSession(ctx, sid)
	if !ok {
		return 0
	}
	if front != defaultFront {
		fmt.Fprintf(e.Stdout, "This session coordinates front '%s' of a hive with several fronts. Name the\n", front)
		fmt.Fprint(e.Stdout, "front in the summary: its drones and its mail are that front's, the other fronts are not its own.\n\n")
	}
	fmt.Fprint(e.Stdout, compactText)
	// The site's and the plugins' additions: what else this machine's coordinators must keep.
	if more := e.Plugins.Slot(ctx, e.Cfg.Dir, plugin.TextCtx{Slot: hiveplugin.SlotCompactBrief, Front: paths.Label(front)}); more != "" {
		fmt.Fprint(e.Stdout, "\n"+more+"\n")
	}
	return 0
}

const compactText = `This session coordinates a swarm of agents (hivemind). Preserve the following in the summary,
even at the cost of detail elsewhere — it is coordination state, and losing it stalls drones:

- Every drone currently spawned: its name, what it was told to do, and where its work lives
  (branch, commit, paths it reported).
- Every question a drone asked that has not been answered yet, and every drone waiting on a
  decision. Name them explicitly; a drone nobody answers waits forever.
- Decisions pending from the user, and anything the user explicitly forbade or approved
  (boundaries given to drones, what must not be installed or pushed).
- Reports already collected and their verdicts, in one line each.
- What the user is waiting to hear from the coordinator right now.

Verbose tool output, file listings and full drone reports may be dropped — they are on disk and
can be re-read with 'hive report <drone>'. Names, obligations and open questions may not.
`
