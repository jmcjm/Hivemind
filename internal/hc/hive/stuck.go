package hive

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/stall"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// KindStuck is the letter about a drone that runs and gets nowhere: always loud.
const KindStuck = "stuck"

// stuckSettle is how long a drone is left alone after its state began, and after a brief or a
// letter was put before it: its ear needs a moment to wake it, and the coordinator one to answer.
const stuckSettle = 2 * time.Minute

// The states a drone can be stuck in.
const (
	stuckSilent     = "silent"     // the agent has reported no state since its start
	stuckBlocked    = "blocked"    // a dialog waits for an answer
	stuckIdle       = "idle"       // the turn is over
	stuckWorking    = "working"    // one turn goes on
	stuckBackground = "background" // the turn is over, its background shells still run
)

// stillRunning is what Claude Code reports once its turn is over and background work of its own
// goes on ("1 shell still running"), with the state left at working. In a turn the message is the
// step it is at. Should the wording change, such a wait counts as work and is told as that.
var stillRunning = regexp.MustCompile(`^\d+ .* still running$`)

// stuckMark is .stuck in the drone's directory: the state the last look found and what was told.
type stuckMark struct {
	State string `json:"state"`
	// Since is when the core saw the state begin (unix ms); for a silent drone, its terminal.
	Since int64 `json:"since"`
	// Spent is the time in the state, in seconds, as the looks saw it, and Last the last look:
	// the core's clock runs on through a suspend, and from one turn into the next when a
	// background shell bridges them.
	Spent int64 `json:"spent"`
	Last  int64 `json:"last"`
	// Told is when the coordinator got the letter (unix s), 0 for not yet.
	Told int64 `json:"told"`
}

// stuck tells the coordinator about drone name, live in t, when it has a brief without a report
// and has reported no state at all, waits on a dialog, sits idle, waits on background shells for HIVE_SWEEP_BGWAIT, or works in
// one turn for HIVE_WORKING_WARN. One letter per state; again when the drone left the state and
// came back to it, got a new brief, or after HIVE_SWEEP_RENOTIFY.
func (e *Env) stuck(name string, t core.Terminal) {
	dir, now := e.Front.DroneDir(name), e.Now()
	path := filepath.Join(dir, ".stuck")
	bi, err := os.Stat(filepath.Join(dir, "brief.md"))
	state, since := stuckState(t)
	if err != nil || state == "" || reported(dir) {
		os.Remove(path)
		return
	}
	var was stuckMark
	json.Unmarshal(mustRead(path), &was)
	m := was
	if was.State != state || was.Since != since || was.Last <= bi.ModTime().Unix() {
		m = stuckMark{State: state, Since: since, Last: now.Unix()}
		if state == stuckWorking && was.Since != since { // not a turn begun out of a background wait
			m.Last = since / 1000
		}
	}
	m.Spent, m.Last = stall.Worked(m.Spent, m.Last, now.Unix()), now.Unix()

	fresh := bi.ModTime()
	for _, p := range mail.List(e.Front.Mailbox(name)) {
		if fi, err := os.Stat(p); err == nil && fi.ModTime().After(fresh) {
			fresh = fi.ModTime()
		}
	}
	due := now.Sub(fresh) >= stuckSettle && (m.Told == 0 || now.Unix()-m.Told >= stall.Renotify(e.Cfg))
	switch state {
	case stuckWorking:
		due = due && m.Spent >= stall.WorkingWarn(e.Cfg)
	case stuckSilent: // a kept terminal is silent again while its agent comes back
		due = due && m.Spent >= int64(stuckSettle/time.Second)
	case stuckBackground:
		due = due && m.Spent >= stall.BackgroundWait(e.Cfg)
	default:
		due = due && now.Sub(time.UnixMilli(m.Since)) >= stuckSettle
	}
	if due {
		subject, body := stuckLetter(name, t, m, now)
		if _, err := mail.Put(e.Front.Mailbox("coord"), mail.Letter{From: name, To: "coord", Kind: KindStuck, Subject: subject, Body: body}); err == nil {
			m.Told = now.Unix()
		}
	}
	if b, err := json.Marshal(m); err == nil {
		tmpfile.Write(path, ".stuck.", append(b, '\n'), 0o644)
	}
}

// stuckState is the state t's agent is in as far as being stuck goes, "" for one not known here,
// and when it began (unix ms).
func stuckState(t core.Terminal) (state string, since int64) {
	if t.Status == nil || t.Status.State == "" || t.StatusMS == nil {
		if t.CreatedMS != nil {
			since = int64(*t.CreatedMS)
		}
		return stuckSilent, since
	}
	since = int64(*t.StatusMS)
	switch t.Status.State {
	case "blocked":
		return stuckBlocked, since
	case "idle", "done":
		return stuckIdle, since
	case "working":
		if stillRunning.MatchString(t.Status.Msg) {
			return stuckBackground, since
		}
		return stuckWorking, since
	}
	return "", 0
}

// stuckLetter says what is wrong with drone name, since when, and what to do about it.
func stuckLetter(name string, t core.Terminal, m stuckMark, now time.Time) (subject, body string) {
	since := time.UnixMilli(m.Since)
	if m.State != stuckBlocked && m.State != stuckIdle {
		since = now.Add(-time.Duration(m.Spent) * time.Second)
	}
	at := fmt.Sprintf("since %s (%d min)", since.Format("15:04"), int(now.Sub(since).Minutes()))
	msg, app := "", ""
	if t.Status != nil {
		msg, app = strings.Join(strings.Fields(t.Status.Msg), " "), t.Status.App
	}
	term, back := name, "hc-hive revive "+name
	if machine, _, there := strings.Cut(t.Address, "/"); there {
		term, back = machine+"/"+name, "hc-hive task "+name+" <brief>"
	}
	look := "Look: hc read " + term + ". "
	switch m.State {
	case stuckSilent:
		return "no state reported since its start, seen " + at + ", no report",
			look + "It probably stands at a dialog that comes before its first turn (a login, a permission mode, a trusted folder), so its brief has not run. Ask the human to answer it in " + name + "'s terminal (" + t.Address +
				"); or settle the cause, then hc kill " + term + " and give it the task again: hc-hive task " + name + " <brief>. Until then task and revive refuse it, and a letter is not read."
	case stuckBlocked:
		subject = "blocked on a dialog " + at + ", no report"
		if msg != "" {
			subject += ": " + cut(msg, 160)
		}
		return subject, look + "A letter does not get past a dialog. Ask the human to answer it in " + name + "'s terminal (" + t.Address +
			"); or end it: hc kill " + term + ", " + back + ", then hc-hive send " + name + " with the answer."
	case stuckIdle:
		if app != "claude-code" { // only Claude Code says that it waits for one
			look += "It may wait for a background shell of its own, which " + app + " does not report. "
		}
		return "idle " + at + " without a report",
			look + "Its turn ended and its brief has no report. Answer what it asked, or tell it to go on or to write the report: hc-hive send " + name + " '<subject>' --body '<text>'. Not needed any more: hc kill " + term
	case stuckBackground:
		return "idle " + at + " on background work, no report: " + cut(msg, 160),
			look + "Its turn is over and it waits for its own background shells. A hung test or watcher? Tell it to check: hc-hive send " + name + " '<subject>' --body '<text>'."
	}
	if app == "claude-code" {
		look += "It may have ended its turn and wait for a subagent in the background, which Claude Code reports as work; hc kill would end the subagent too. "
	}
	return "working in one turn " + at + ", no report",
		look + "Long tasks happen. If this one should not take that long, ask it: hc-hive send " + name + " '<subject>' --body '<text>' (it reads the letter after its next tool call); a command that hangs is ended only with the drone: hc kill " + term + ", then " + back + "."
}
