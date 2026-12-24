package hive

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// KindDied is the letter a drone's death sends the coordinator: always loud.
const KindDied = "died"

// watchDrones runs beside the coordinator's ear for as long as it listens: it follows the core's
// events for the front's drones and, after each end or restart of one (and once at the start,
// for what happened while nobody listened), looks at them all. A drone whose terminal ended
// without a report for its brief sends the coordinator a letter; a drone whose Claude died alone
// (the kept terminal fell back to a shell) is revived in its conversation. Each terminal is
// handled once (.ended in its drone directory), whichever ear sees it. A drone that runs and gets
// nowhere is looked for at the same time (stuck).
func (e *Env) watchDrones(ctx context.Context, busy *sync.Mutex) {
	q := *e
	q.Out, q.Err = io.Discard, io.Discard
	labels := map[string]string{LabelFront: e.Front.Label(), LabelRole: RoleDrone}
	e.watchSince() // on record before the first look
	// The drones on other machines are looked at apart: a line that hangs holds up neither the news of
	// those here nor the ear.
	far := make(chan struct{}, 1)
	go func() {
		q := q
		for {
			select {
			case <-ctx.Done():
				return
			case <-far:
				q.reconcileFar(ctx, busy)
			}
		}
	}()
	look := func() {
		select {
		case far <- struct{}{}:
		default: // one is due already
		}
		busy.Lock()
		defer busy.Unlock()
		q.reconcile(ctx)
	}
	// Events carry the news; a slow look catches what an event found not ready yet.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
				look()
			}
		}
	}()
	for ctx.Err() == nil {
		q.Core.Subscribe(ctx, labels, func(ev core.Event) {
			if ev.Method == "missed" || ev.Type == "finished" || ev.Type == "restarted" {
				look()
			}
			if ev.Type == "restarted" {
				// The fallback shell shows its foreground only a moment after the event.
				time.AfterFunc(3*time.Second, look)
			}
		})
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second): // the core restarts: subscribe again
		}
	}
}

// eachDrone calls look for the front's drones, those on this machine or those on the others, whose
// terminal the core knows and whose end was not handled yet.
func (e *Env) eachDrone(ctx context.Context, far bool, look func(name string, d *Session, t core.Terminal)) {
	st, err := e.Core.Status(ctx)
	if err != nil {
		return
	}
	ts, err := e.Core.List(ctx, map[string]string{LabelFront: e.Front.Label(), LabelRole: RoleDrone}, true)
	if err != nil {
		return
	}
	byAddr := map[string]core.Terminal{}
	for _, t := range ts {
		byAddr[t.Address] = t
	}
	for _, name := range e.droneNames() {
		d, _ := e.drone(name)
		if d == nil || d.remote() != far || d.CoreID != st.Core.ID || d.Terminal == "" || e.ended(name) == d.Terminal {
			continue
		}
		if t, ok := byAddr[d.Terminal]; ok && t.Labels[LabelDrone] == name {
			look(name, d, t)
		}
	}
}

// reconcile looks at the drones on this machine; the caller holds busy.
func (e *Env) reconcile(ctx context.Context) {
	e.eachDrone(ctx, false, func(name string, d *Session, t core.Terminal) {
		switch {
		case !t.Live():
			// A command that ends a drone to start it anew holds this lock, and may have carried it off to
			// another front since the look above: then there is no such directory.
			unlock, ok, err := lock.TryFlock(filepath.Join(e.Front.DroneDir(name), ".task.lock"))
			if err != nil || !ok {
				return
			}
			defer unlock()
			if now, _ := e.drone(name); now != nil && now.Terminal == d.Terminal && e.ended(name) != d.Terminal {
				e.terminalEnded(name, d, t)
			}
		case bareShell(t):
			e.diedAlone(name, d, t)
		default:
			e.stuck(name, t)
		}
	})
}

// reconcileFar looks at the drones on other machines. What it asks of a machine can hang for as long as
// the core takes to notice a dead line, so busy is held only while it acts on what it found.
func (e *Env) reconcileFar(ctx context.Context, busy sync.Locker) {
	e.followMachines(ctx, busy)
	e.eachDrone(ctx, true, func(name string, d *Session, t core.Terminal) {
		runs := t.Live() && !bareShell(t)
		if !runs && !e.lastMail(d) { // its report may still be there: the next look tells
			return
		}
		if !t.Live() { // a revive or a task ends the terminal before it has the next: not this look's
			unlock, ok, err := lock.TryFlock(filepath.Join(e.Front.DroneDir(name), ".task.lock"))
			if err != nil || !ok {
				return
			}
			defer unlock()
		}
		e.ifStill(ctx, busy, name, d, func() {
			switch {
			case runs:
				e.stuck(name, t)
			case !t.Live():
				e.terminalEnded(name, d, t)
			default:
				e.aside("remote-revive", name, t.Address)
			}
		})
	})
}

// ifStill has act run with busy held, unless the ear is gone or drone name has been started anew since
// its record was read as d.
func (e *Env) ifStill(ctx context.Context, busy sync.Locker, name string, d *Session, act func()) {
	busy.Lock()
	defer busy.Unlock()
	if now, _ := e.drone(name); ctx.Err() == nil && now != nil && now.StartID == d.StartID && now.Terminal == d.Terminal {
		act()
	}
}

// terminalEnded handles the end of drone name's terminal t.
func (e *Env) terminalEnded(name string, d *Session, t core.Terminal) {
	e.markEnded(name, t.Address)
	if t.FinishedMS != nil && int64(*t.FinishedMS) < e.watchSince() || reported(e.Front.DroneDir(name)) {
		return
	}
	e.died(name, deathOf(t, titleOf(d)), "")
}

// diedAlone handles drone name whose agent died alone and left terminal t a plain shell.
func (e *Env) diedAlone(name string, d *Session, t core.Terminal) {
	// A coordinator just started may not be recorded yet: the next look revives it.
	if _, _, err := e.liveCoord(); err != nil {
		return
	}
	// The lost event says which signal; by the restart it is gone from the record.
	why := "its " + titleOf(d) + " died alone (killed by a signal, the OOM killer?)"
	// A session that dies on every resume (out of memory on its transcript) would be
	// revived without end, a letter each time.
	again := e.reviveAgain()
	if fi, err := os.Stat(e.revivedPath(name)); err == nil && e.Now().Sub(fi.ModTime()) < again {
		e.markEnded(name, t.Address)
		mail.Put(e.Front.Mailbox("coord"), mail.Letter{From: name, To: "coord", Kind: KindDied,
			Subject: "died again after a revive, not revived: " + why,
			Body:    fmt.Sprintf("It was revived by itself less than %s ago and its %s died alone again; its terminal %s is a plain shell now. By hand: hc-hive revive %s", again.Round(time.Minute), titleOf(d), t.Address, name)})
		return
	}
	tmpfile.Write(e.revivedPath(name), ".revived.", []byte(t.Address+"\n"), 0o644)
	err := e.Revive(name, ReviveOptions{stay: true, of: t.Address})
	if err == errReplaced {
		os.Remove(e.revivedPath(name)) // this was none
		return
	}
	nd, _ := e.drone(name)
	if err != nil && nd.remote() && nd.Terminal == "" {
		e.tellCoord(name, KindDied, "died, and nobody knows yet whether its revive worked: "+why,
			err.Error()+". Back without a report, it sits idle: the turn it was in is over, tell it to carry on (hc-hive send "+name+" …).")
		return
	}
	if err != nil {
		e.markEnded(name, t.Address)
		e.died(name, why, fmt.Sprintf("Reviving it failed (%v); its terminal %s is a plain shell now. Retry: hc-hive revive %s", err, t.Address, name))
		return
	}
	at := ""
	if nd != nil {
		at = nd.Terminal
	}
	note := "it reported before, nothing is lost."
	if !reported(e.Front.DroneDir(name)) {
		note = "it has not reported yet: the turn it was in is over, tell it to carry on (hc-hive send " + name + " …)."
	}
	if d.waitsForBrief() {
		note = "it had not confirmed its brief, which is handed over again; a brief it has already is not repeated. Should it sit idle without a report, tell it to carry on (hc-hive send " + name + " …)."
	}
	mail.Put(e.Front.Mailbox("coord"), mail.Letter{From: name, To: "coord", Kind: KindDied,
		Subject: "revived in " + at + ", in its conversation: " + why,
		Body:    "The core's terminal fell back to a shell; hc-hive ended it and resumed the session in a new terminal. " + note})
}

// reviveAgain is the time in which a drone is not revived by itself twice. 0, and a value past
// what a Duration holds, would switch the limit off: they take the default.
func (e *Env) reviveAgain() time.Duration {
	secs := e.Cfg.Secs("HIVE_REVIVE_AGAIN", 600)
	if secs <= 0 || int64(secs) > math.MaxInt64/int64(time.Second) {
		secs = 600
	}
	return time.Duration(secs) * time.Second
}

// died is the letter of a drone that ended without a report for its brief.
func (e *Env) died(name, why, extra string) {
	body := ""
	if f := filepath.Join(e.Front.DroneDir(name), "brief.md"); regularFile(f) { // an adopted one has none at first
		body = "Its brief: " + f + "\n"
	}
	if extra != "" {
		body += extra
	} else {
		body += "Its conversation is kept: hc-hive revive " + name + " brings it back in it; hc-hive task " + name + " <brief> starts it afresh."
	}
	mail.Put(e.Front.Mailbox("coord"), mail.Letter{From: name, To: "coord", Kind: KindDied,
		Subject: "died without a report: " + why, Body: body})
}

// deathOf says in words why the finished terminal of an agent ended.
func deathOf(t core.Terminal, agent string) string {
	code := ""
	if t.ExitCode != nil {
		code = ", exit " + strconv.Itoa(*t.ExitCode)
	}
	switch t.Reason {
	case "killed":
		return "killed (hc kill, or the app)" + code
	case "exited":
		return "its " + agent + " exited" + code
	case "holder_lost":
		return "its holder process died"
	case "":
		return "its terminal ended" + code
	}
	return t.Reason + code
}

func (e *Env) endedPath(name string) string { return filepath.Join(e.Front.DroneDir(name), ".ended") }

// revivedPath is the mark of the drone's last automatic revive: its age is what counts.
func (e *Env) revivedPath(name string) string {
	return filepath.Join(e.Front.DroneDir(name), ".revived")
}

// ended is the drone's terminal whose end was handled last.
func (e *Env) ended(name string) string {
	return strings.TrimSpace(string(mustRead(e.endedPath(name))))
}

func (e *Env) markEnded(name, terminal string) {
	tmpfile.Write(e.endedPath(name), ".ended.", []byte(terminal+"\n"), 0o644)
}

// end ends terminal of drone name for a command that starts the drone anew: no death to report, unless the
// core gave no answer. Then the terminal may end later, and nobody else would tell.
func (e *Env) end(ctx context.Context, name, terminal string) error {
	before := e.ended(name)
	e.markEnded(name, terminal)
	_, err := e.Core.Kill(ctx, terminal)
	if err != nil {
		e.markEnded(name, before)
	}
	return err
}

// watchSince is when the front was first watched (unix ms): a drone that ended before that, on a
// hive from before the watch, is old news and sends no letter.
func (e *Env) watchSince() int64 {
	p := filepath.Join(e.Front.Dir, ".watch-since")
	if n, err := strconv.ParseInt(strings.TrimSpace(string(mustRead(p))), 10, 64); err == nil {
		return n
	}
	now := e.Now().UnixMilli()
	tmpfile.Write(p, ".watch-since.", []byte(strconv.FormatInt(now, 10)+"\n"), 0o644)
	return now
}

// strandedMail tells the coordinator about letters a drone has not read for HIVE_MAIL_OVERDUE
// (default 30 minutes): a letter to a drone that is gone or stuck would wait unseen. Each letter
// is told once (.reminded in the drone's mailbox).
func (e *Env) strandedMail() {
	overdue := time.Duration(e.Cfg.Secs("HIVE_MAIL_OVERDUE", 1800)) * time.Second
	now := e.Now()
	for _, name := range e.droneNames() {
		box := e.Front.Mailbox(name)
		mark := filepath.Join(box, ".reminded")
		told := map[string]bool{}
		for _, l := range strings.Split(string(mustRead(mark)), "\n") {
			told[l] = l != ""
		}
		var keep, items []string
		for _, en := range mail.Classify(mail.List(box), false) {
			b := filepath.Base(en.Path)
			fi, err := os.Stat(en.Path)
			if err != nil {
				continue
			}
			if told[b] {
				keep = append(keep, b)
			} else if now.Sub(fi.ModTime()) >= overdue {
				keep, items = append(keep, b), append(items, cut(en.Item, 80))
			}
		}
		if len(items) == 0 {
			if len(told) > 0 && len(keep) < len(told) {
				tmpfile.Write(mark, ".reminded.", []byte(strings.Join(keep, "\n")+"\n"), 0o644)
			}
			continue
		}
		if _, err := mail.Put(e.Front.Mailbox("coord"), mail.Letter{From: "hc-hive", To: "coord", Kind: "stranded",
			Subject: fmt.Sprintf("%s has not read %d letter(s) for %s: %s", name, len(items), overdue.Round(time.Minute), strings.Join(items, "; ")),
			Body:    "Is it alive and listening? hc get " + e.hcName(name) + "; its mailbox: " + box}); err == nil {
			tmpfile.Write(mark, ".reminded.", []byte(strings.Join(keep, "\n")+"\n"), 0o644)
		}
	}
}

// unheard is the desktop notice for a letter to a coordinator that does not run: nobody would
// hear it. At most one per HIVE_UNHEARD_RENOTIFY (default 10 minutes) per front.
func (e *Env) unheard(from, subject string) {
	if e.inOutpost() { // the coordinator's side does this
		return
	}
	if _, _, err := e.liveCoord(); err == nil {
		return
	}
	mark := filepath.Join(e.Front.Dir, ".unheard-notice")
	if fi, err := os.Stat(mark); err == nil && e.Now().Sub(fi.ModTime()) < time.Duration(e.Cfg.Secs("HIVE_UNHEARD_RENOTIFY", 600))*time.Second {
		return
	}
	tmpfile.Write(mark, ".unheard-notice.", []byte(from+": "+subject+"\n"), 0o644)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	exec.CommandContext(ctx, "notify-send", "-a", "hc-hive", "hc-hive: no coordinator hears front "+e.Front.Label(),
		cut(from+": "+subject, 200)+" — start one with hc-hive coord-start").Run()
}

// reported: report.md exists and is not older than brief.md (no brief: any report counts).
func reported(dir string) bool {
	r, err := os.Stat(filepath.Join(dir, "report.md"))
	if err != nil {
		return false
	}
	b, err := os.Stat(filepath.Join(dir, "brief.md"))
	return err != nil || !r.ModTime().Before(b.ModTime())
}
