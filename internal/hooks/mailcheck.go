package hooks

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// mailCheck is the coordinator's Stop backstop (coord-mail-check). It holds the end of a turn
// while loud mail waits in the coordinator's mailbox, so the coordinator answers waiting drones
// before going silent. The mail listener's wake-ups cover the happy path; this covers every way
// they get missed: a listener that is gone, a coordinator busy with a long inline task, mail read
// without `hive inbox`.
func mailCheck(ctx context.Context, e *Env, _ []string) int {
	if e.env("HIVE_DRONE") != "" {
		return 0
	}
	// No coordinator mailbox of any front holds a letter: nothing to say, nothing to ask herdr.
	if !anyCoordLetter(e.Cfg.Dir) {
		return 0
	}
	p := readPayload(e.Stdin)
	sid := p.or("session_id", "-")
	// One nag per stop attempt, never a block loop.
	if p.truthy("stop_hook_active") || p.subagent() {
		return 0
	}
	front, ok := e.coordinatorSession(ctx, sid)
	if !ok {
		return 0
	}
	// Only loud letters hold the turn: a turn a drone ended without a report wakes nobody, so it
	// must not bounce the coordinator either.
	all, _ := e.Cfg.Get("HIVE_WATCH_ALL")
	n := len(mail.Loud(e.machine().Front(front).Mailbox("coord"), all == "1"))
	if n <= 0 {
		return 0
	}
	where := "the coordinator mailbox"
	if front != defaultFront {
		where = "the coordinator mailbox of front " + front
	}
	reason := fmt.Sprintf("HIVE-MAIL backstop: %d unread letter(s) in %s. "+
		"Run `hive inbox` now, answer every drone that waits on you (blocked ones first), "+
		"then report the synthesis to the user before ending the turn.", n, where)
	printDecision(e, reason, true)
	return 0
}

// printDecision prints {"decision": "block", "reason": reason} as Python's json.dumps did, with
// ensure_ascii as given, and a newline.
func printDecision(e *Env, reason string, ascii bool) {
	v := pyjson.NewObject()
	v.Set("decision", pyjson.NewString("block"))
	v.Set("reason", pyjson.NewString(reason))
	fmt.Fprintf(e.Stdout, "%s\n", pyjson.PythonLine(v, ascii))
}

func anyCoordLetter(dir string) bool {
	boxes := []string{filepath.Join(dir, "mail", "coord")}
	more, _ := filepath.Glob(filepath.Join(dir, "fronts", "*", "mail", "coord"))
	for _, b := range append(boxes, more...) {
		m, _ := filepath.Glob(filepath.Join(b, "*.json"))
		for _, f := range m {
			// A shell glob does not match a hidden name; filepath.Glob does.
			if !strings.HasPrefix(filepath.Base(f), ".") {
				return true
			}
		}
	}
	return false
}
