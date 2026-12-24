package hooks

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/guard"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/sweep"
)

// dronePing is the drones' hook (drone-ping done|decision), wired in drone-settings.json: Stop
// runs it with "done", Notification with "decision". It reports the end of a turn, or a dialog
// that needs an answer, to the coordinator, never to the human: a desktop ping here would fire on
// every turn of every drone. Mail nobody hears reaches the human through `hive send` itself.
//
// The subject is a protocol, not prose: the quiet-mail filter matches kind "done" with the subject
// text "(report: no report".
func dronePing(ctx context.Context, e *Env, args []string) int {
	me := e.env("HIVE_DRONE")
	if me == "" {
		return 0
	}
	kind := "done"
	if len(args) > 0 && args[0] != "" {
		kind = args[0]
	}
	// The drone's own front: spawn sets HIVE_FRONT; a drone from before fronts has none.
	droneDir := e.frontDir(e.env("HIVE_FRONT")) + "/drones/" + me
	// A conversational drone (a human sits in its panel) ends a turn after every utterance; the
	// marker silences the automatic letters.
	if regular(droneDir + "/.mute") {
		return 0
	}
	p := readPayload(e.Stdin)
	// A subagent's turn end is not the drone's. A dialog stays fail-open: whoever raised it, a real
	// one must never be silenced.
	if kind == "done" && p.subagent() {
		return 0
	}

	// Over the drone's context limit for the first time, the end of the turn is held so the drone
	// writes its handoff. No letter for that stop: the turn goes on.
	if kind == "done" {
		if v := guard.Drone(e.Cfg, droneDir, p.or("transcript_path", "")); v != "" {
			fmt.Fprintln(e.Stdout, v)
			return 0
		}
	}

	report := droneDir + "/report.md"
	_, rerr := os.Stat(report)
	hasReport := rerr == nil
	status := "no report"
	if hasReport {
		status = reportWord(report)
	}
	// The Notification text: str() of .message, its trailing newlines cut as $(…) cut them.
	note := ""
	if p.object {
		note = strings.TrimRight(p.field("message"), "\n")
	}

	var subject string
	if kind == "decision" {
		// Claude Code fires Notification for real dialogs and for plain idleness ("Claude is
		// waiting for your input"). The idle one is noise: the Stop hook reported the end of the
		// turn already. Anything else still goes through: a real dialog must never be silenced.
		if strings.Contains(note, "waiting for your input") {
			return 0
		}
		subject = "needs a decision"
	} else {
		subject = turnSubject(droneDir, status, hasReport)
	}
	body := note
	if hasReport {
		if body != "" {
			body += "\n"
		}
		body += "report: " + report
	}

	e.letter(ctx, droneDir, kind, subject, body, hasReport, note)
	return 0
}

// turnSubject is the subject of a turn-end letter. The turn after a context warning: the letter
// says why the drone stopped. It names the limit until a report exists; a drone that reported
// before the limit was reached was not held, and its status leads.
func turnSubject(droneDir, status string, hasReport bool) string {
	subject := "finished a turn (report: " + status + ")"
	if how, what, ok := ctxNote(droneDir+"/.ctx-guard", hasReport); ok {
		switch {
		case how == "noted":
			subject += ", " + what
		case hasReport:
			subject = what + ": handoff (report: " + status + ")"
		default:
			subject = what + ": no handoff report yet"
		}
	}
	return subject
}

var reportWordRE = regexp.MustCompile(`DONE|BLOCKED|FAILED`)

// reportWord is `grep -m1 -oE 'DONE|BLOCKED|FAILED'` of the report: the first of the words
// anywhere in it, "written" when it holds none or cannot be read.
func reportWord(report string) string {
	b, err := os.ReadFile(report)
	if err != nil {
		return "written"
	}
	if m := reportWordRE.Find(b); m != nil {
		return string(m)
	}
	return "written"
}

// ctxNote reads the drone guard's state: how is "held" or "noted", what is "context limit Nk
// (context ~Mk)". ok is false when no warning is pending. Once the drone has a report the warning
// is no longer pending: the next letter is the plain one.
func ctxNote(path string, hasReport bool) (how, what string, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", false
	}
	st, err := pyjson.Decode(b)
	if err != nil || st.Kind != pyjson.Object {
		return "", "", false
	}
	pending, okP := st.Get("pending")
	w, okW := st.Get("warned_at")
	if !okP || !pending.Truthy() || !okW {
		return "", "", false
	}
	warned, isI := guard.IsInt(w)
	if !isI {
		return "", "", false
	}
	how = "noted"
	if h, ok := st.Get("held"); !ok || h.Truthy() {
		how = "held"
	}
	t, okT := st.Get("tokens")
	what = fmt.Sprintf("context limit %dk (context ~%dk)", floorDiv(warned, 1000), floorDiv(guard.IntOf(t, okT), 1000))
	if hasReport {
		st.Set("pending", &pyjson.Value{Kind: pyjson.False})
		tmp := path + ".tmp"
		if os.WriteFile(tmp, pyjson.PythonLine(st, true), 0o666) == nil {
			os.Rename(tmp, path)
		}
	}
	return how, what, true
}

// floorDiv is Python's // for ints.
func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// send is `KIND=<kind> hive send coord <subject> --body <body>` of the drone, run in-process.
// A letter that does not reach the coordinator is not lost: it waits as a letter in the drone's
// .unsent directory (sweep.Unsent) for the sweep to deliver, and stderr says so. The sweep does
// not otherwise look at a drone with a report, so without this a finished task would go unheard.
func (e *Env) send(ctx context.Context, kind, subject, body string) {
	me := e.env("HIVE_DRONE")
	m := mail.Message{From: me, Kind: kind, Subject: subject, Body: body}
	if r, err := paths.Resolve(e.Cfg, paths.Args{Command: "send"}); err == nil {
		p := &mail.Poster{Cfg: e.Cfg, Machine: r.Machine, Herdr: e.Herdr, Out: io.Discard, Err: io.Discard}
		if p.Send(ctx, r.Front, "coord", m) {
			return
		}
	}
	dir := sweep.Unsent(e.frontDir(e.env("HIVE_FRONT")) + "/drones/" + me)
	if _, err := mail.Put(dir, mail.Letter{From: me, To: "coord", Kind: kind, Subject: subject, Body: body}); err != nil {
		fmt.Fprintf(e.Stderr, "hive: the letter to the coordinator (%s) was not delivered and could not be kept for the sweep: %v\n", subject, err)
		return
	}
	fmt.Fprintf(e.Stderr, "hive: the letter to the coordinator (%s) was not delivered — kept in %s for the sweep to retry\n", subject, dir)
}

// clickupOn: the bash-era ClickUp sync applies. ClickUp tracking is configured
// (HIVE_DIR/clickup/config), clickup-sync.sh is in the skill directory, and the drone's meta.json
// names its task.
func (e *Env) clickupOn(droneDir string) bool {
	// The external plugin hive-clickup, once enabled, takes the turn event itself.
	if e.Plugins.Enabled("clickup") {
		return false
	}
	if !exists(filepath.Join(e.Cfg.Dir, "clickup", "config")) {
		return false
	}
	if fi, err := os.Stat(e.clickupSyncPath()); err != nil || fi.Mode()&0o111 == 0 {
		return false
	}
	m, err := drone.LoadMeta(filepath.Join(droneDir, "meta.json"))
	if err != nil || !m.Has("clickup_task") {
		return false
	}
	t := m.Get("clickup_task")
	return t != "" && t != "null" && t != "false"
}

func (e *Env) clickupSyncPath() string { return filepath.Join(e.SkillDir, "clickup-sync.sh") }
