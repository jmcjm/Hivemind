package hooks

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/pyjson"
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
		if v := droneGuard(e, droneDir, p); v != "" {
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
		subject = "finished a turn (report: " + status + ")"
		// The turn after a context warning: the letter says why the drone stopped. It names the
		// limit until a report exists; a drone that reported before the limit was reached was not
		// held, and its status leads.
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
	}
	body := note
	if hasReport {
		if body != "" {
			body += "\n"
		}
		body += "report: " + report
	}

	// With ClickUp tracking on, clickup-sync applies the report to its task first, so the subject
	// says how that went. In the background: the hook never waits for the API.
	if kind == "done" && hasReport && e.clickupOn(droneDir) {
		if e.startClickupSync(kind, subject, body) {
			return 0
		}
	}
	e.send(ctx, kind, subject, body)
	return 0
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
	warned, isI := isInt(w)
	if !isI {
		return "", "", false
	}
	how = "noted"
	if h, ok := st.Get("held"); !ok || h.Truthy() {
		how = "held"
	}
	t, okT := st.Get("tokens")
	what = fmt.Sprintf("context limit %dk (context ~%dk)", floorDiv(warned, 1000), floorDiv(pyIntOf(t, okT), 1000))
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
func (e *Env) send(ctx context.Context, kind, subject, body string) {
	r, err := paths.Resolve(e.Cfg, paths.Args{Command: "send"})
	if err != nil {
		return
	}
	p := &mail.Poster{Cfg: e.Cfg, Machine: r.Machine, Herdr: e.Herdr, Out: io.Discard, Err: io.Discard}
	p.Send(ctx, r.Front, "coord", mail.Message{From: e.env("HIVE_DRONE"), Kind: kind, Subject: subject, Body: body})
}

// clickupOn: ClickUp tracking is configured (HIVE_DIR/clickup/config), clickup-sync.sh is in the
// skill directory, and the drone's meta.json names its task.
func (e *Env) clickupOn(droneDir string) bool {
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

// clickupFollowUp is the internal hook drone-ping starts in the background for ClickUp: it runs
// clickup-sync, then sends the letter with the outcome in its subject.
const clickupFollowUp = "_drone-ping-clickup"

// startClickupSync starts the follow-up detached, in a session of its own, so the hook returns at
// once. It reports whether the follow-up started; when it did not, the caller sends the plain
// letter.
func (e *Env) startClickupSync(kind, subject, body string) bool {
	if e.Exe == "" {
		return false
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer null.Close()
	cmd := exec.Command(e.Exe, "hook", clickupFollowUp, kind, subject, body)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, null, null
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return false
	}
	cmd.Process.Release()
	return true
}

// clickupSync is the follow-up: `timeout 120 clickup-sync.sh`, then the outcome recorded in the
// drone's .clickup-sync for the report's mtime ("<mtime>\t<outcome>") goes into the subject:
// "finished a turn (report: DONE, ClickUp <outcome|sync pending>)".
func clickupSync(ctx context.Context, e *Env, args []string) int {
	if len(args) < 3 {
		return 0
	}
	kind, subject, body := args[0], args[1], args[2]
	droneDir := e.frontDir(e.env("HIVE_FRONT")) + "/drones/" + e.env("HIVE_DRONE")
	sctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	cmd := exec.CommandContext(sctx, e.clickupSyncPath())
	cmd.Env = append(withoutKey(os.Environ(), "HIVE_DIR"), "HIVE_DIR="+e.Cfg.Dir)
	cmd.Run()
	cancel()
	outcome := ""
	if fi, err := os.Stat(droneDir + "/report.md"); err == nil {
		m := strconv.FormatInt(fi.ModTime().Unix(), 10)
		if b, err := os.ReadFile(droneDir + "/.clickup-sync"); err == nil {
			for _, line := range bytes.Split(b, []byte{'\n'}) {
				f := strings.Split(string(line), "\t")
				if len(f) >= 2 && f[0] == m {
					outcome = f[1]
				}
			}
		}
	}
	if outcome == "" {
		outcome = "sync pending"
	}
	e.send(ctx, kind, strings.TrimSuffix(subject, ")")+", ClickUp "+outcome+")", body)
	return 0
}
