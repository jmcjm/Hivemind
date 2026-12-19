package hooks

import (
	"context"
	"fmt"

	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// promptReminder is the coordinator's UserPromptSubmit hook (coord-prompt-reminder), wired in
// coord-settings.json. A long coordinator session drifts from the owner's style: the rules sit in
// a CLAUDE.md read once at the top. This puts the owner's one-line reminder
// (HIVE_COORD_DIR/[<front>/]prompt-reminder.txt) next to each message the owner types, as
// additionalContext. The coordinator is recognised as coord-mail-wake recognises it, by the
// process its mail listener was armed for, so a nested `claude -p` cannot silence it.
func promptReminder(ctx context.Context, e *Env, _ []string) int {
	if e.env("HIVE_DRONE") != "" {
		return 0
	}
	p := readPayload(e.Stdin)
	sid, agent := p.field("session_id"), p.field("agent_id")
	if agent != "" { // a subagent is not the coordinator
		return 0
	}
	owner, _ := e.hookOwner()
	front, ok := e.listeningCoordinator(owner)
	if !ok {
		if front, ok = e.coordinatorSession(ctx, sid); !ok {
			return 0
		}
	}
	line, ok := e.siteLine(front, "prompt-reminder.txt")
	if !ok {
		return 0
	}
	inner := pyjson.NewObject()
	inner.Set("hookEventName", pyjson.NewString("UserPromptSubmit"))
	inner.Set("additionalContext", pyjson.NewString(line))
	v := pyjson.NewObject()
	v.Set("hookSpecificOutput", inner)
	fmt.Fprintf(e.Stdout, "%s\n", pyjson.PythonLine(v, true))
	return 0
}
