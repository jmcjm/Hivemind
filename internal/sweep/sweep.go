// Package sweep is the reconciliation pass (hive sweep, run every 5 minutes by a timer): the
// level-triggered floor under the swarm's hooks. It pings the human about coordinator mail nobody
// watches, retries lost drone wake-ups, reminds the human of overdue mail, and surfaces drones that
// went silent with a task in flight. Every alert is rate-limited: a sweep that nags every five
// minutes trains everyone to ignore it.
package sweep

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/alert"
	"github.com/jmcjm/Hivemind/internal/clean"
	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/spawn"
)

// RenotifyDefault is HIVE_SWEEP_RENOTIFY's default: one letter per drone and state per hour.
const RenotifyDefault = 3600

// Sweeper runs sweep passes.
type Sweeper struct {
	Cfg   *config.Config
	Herdr herdr.Client
	// Front is the resolved front: with Named set, a pass covers only it.
	Front paths.Resolved
	// Poster delivers the alerts and the wake-ups; its Out and Err are not used.
	Poster *mail.Poster
	// Lifecycle answers a resume dialog when HIVE_SWEEP_AUTOUNBLOCK=1.
	Lifecycle *spawn.Env
	// Disk is the disk check that opens every pass.
	Disk *clean.Cleaner
	Out  io.Writer
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

func (s *Sweeper) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Run is one pass. It never fails: a pass that cannot do something says so in its journal.
func (s *Sweeper) Run(ctx context.Context) {
	// A full disk stops the whole machine, herdr or not: the warning comes first.
	s.Disk.DiskCheck(ctx, false)
	// Without a reachable herdr server nothing can be woken or notified: a swarm without herdr
	// is not asleep, it is off. Stay silent instead of mailing "drone is dead" about every drone.
	if !s.Herdr.Reachable(ctx) {
		return
	}
	m := s.Front.Machine
	if s.Front.Named {
		s.front(ctx, s.Front.Front, s.Out)
		return
	}
	for _, name := range m.FrontNames() {
		f := m.Front(name)
		if f.Name == "" {
			s.front(ctx, f, s.Out)
			continue
		}
		// A named front's journal lines say which it is.
		var b bytes.Buffer
		s.front(ctx, f, &b)
		for _, l := range strings.SplitAfter(b.String(), "\n") {
			if l == "" {
				continue
			}
			if rest, ok := strings.CutPrefix(l, "sweep: "); ok {
				l = "sweep [" + f.Name + "]: " + rest
			}
			io.WriteString(s.Out, l)
		}
	}
}

func (s *Sweeper) renotify() int64 {
	return int64(s.Cfg.Secs("HIVE_SWEEP_RENOTIFY", RenotifyDefault))
}

func mtime(p string) (int64, bool) {
	fi, err := os.Stat(p)
	if err != nil {
		return 0, false
	}
	return fi.ModTime().Unix(), true
}

func touch(p string) error {
	if err := os.WriteFile(p, nil, 0o666); err != nil {
		return err
	}
	now := time.Now()
	return os.Chtimes(p, now, now)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// tag is the front as the human reads it in an alert: nothing for the default front.
func tag(f paths.Front) string {
	if f.Name == "" {
		return ""
	}
	return " (" + f.Name + ")"
}

// front is one reconciliation pass over front f. Two passes over one front at once (the timer's
// and a hand-run sweep) would both forward a stranded letter, or deliver an unsent one, before
// either removed it: a pass that finds the front's sweep lock held skips the front.
func (s *Sweeper) front(ctx context.Context, f paths.Front, out io.Writer) {
	unlock, ok, err := lock.TryFlock(f.SweepLock)
	if err == nil && !ok {
		fmt.Fprintln(out, "sweep: another sweep is passing over this front — skipped")
		return
	}
	if unlock != nil {
		defer unlock()
	}
	now := s.now().Unix()
	remote := mail.CoordRemote(f)
	coordBox := f.Mailbox("coord")

	// 0. Turn letters a drone's hook could not deliver: they go out now, before the mailbox is
	//    looked at, so the passes below count them.
	for _, name := range drone.Names(f) {
		s.unsent(ctx, f, name, out)
	}

	// 1. Coordinator mail. For a remote coordinator, retry the ssh forward that failed at send
	//    time.
	if remote != "" {
		for _, p := range mail.List(coordBox) {
			s.forward(ctx, f, remote, p, out)
		}
	}
	// From here on only loud letters count: a quiet one wakes nobody, so it is neither stranded
	// nor overdue.
	every, _ := s.Cfg.Get("HIVE_WATCH_ALL")
	letters := mail.Loud(coordBox, every == "1")
	if len(letters) > 0 && remote == "" && mail.CoordUnheard(ctx, s.Cfg, s.Herdr, f, s.now()) {
		switch outcome, via := s.Poster.StrandedNotice(ctx, f); outcome {
		case mail.NoticeSent:
			fmt.Fprintf(out, "sweep: unwatched-mail alert (%d letters) via %s\n", len(letters), via)
		case mail.NoticeUnseen:
			fmt.Fprintf(out, "sweep: unwatched-mail alert NOT delivered (%d letters) — the desktop notifier failed, or there is none and herdr showed nothing\n", len(letters))
		}
	}
	// Overdue reminder: mail nobody took with hive inbox for HIVE_MAIL_OVERDUE. A local coordinator
	// keeps it quiet without a live watcher (the unwatched-mail alert owns those letters), and
	// mid-turn until the oldest letter is HIVE_MAIL_OVERDUE_BUSY old: a pane working that long
	// over waiting mail is stuck.
	var age int64
	due := false
	if len(letters) > 0 {
		t, ok := mtime(letters[0])
		if !ok {
			t = now
		}
		age = now - t
		due = age >= int64(s.Cfg.Secs("HIVE_MAIL_OVERDUE", 1800))
	}
	if due && remote == "" {
		if !mail.CoordWatched(f, s.now()) {
			due = false
		} else if mail.CoordBusy(ctx, s.Herdr, f) && age < int64(s.Cfg.Secs("HIVE_MAIL_OVERDUE_BUSY", 7200)) {
			due = false
		}
	}
	mark := filepath.Join(f.Dir, ".overdue-notice")
	if due {
		if t, ok := mtime(mark); ok && now-t < s.renotify() {
			due = false
		}
	}
	if due {
		via, ok := s.alert(ctx, "Swarm mail"+tag(f)+fmt.Sprintf(" unread for %d min", age/60),
			fmt.Sprintf("%d letter(s) for coord — run hive inbox in the coordinator pane", len(letters)))
		if ok {
			touch(mark) // only an alert that went out starts the re-nag interval
			fmt.Fprintf(out, "sweep: overdue mail reminder (%d letters, %d min old) via %s\n", len(letters), age/60, via)
		} else {
			fmt.Fprintf(out, "sweep: overdue mail reminder NOT delivered (%d letters, %d min old) — the desktop notifier failed, or there is none and herdr showed nothing\n", len(letters), age/60)
		}
	}

	// 2. Drone mailboxes: retry lost drone wake-ups.
	if entries, err := os.ReadDir(f.Mail); err == nil {
		for _, e := range entries {
			name := e.Name()
			if name == "coord" || name == ".archive" || strings.HasPrefix(name, ".") {
				continue
			}
			box := filepath.Join(f.Mail, name)
			if fi, err := os.Stat(box); err != nil || !fi.IsDir() {
				continue
			}
			if !hasJSON(box) || !exists(drone.MetaPath(f, name)) {
				continue
			}
			s.Poster.Wake(ctx, f, name)
		}
	}

	// 3. Drones silent with a task in flight.
	for _, name := range drone.Names(f) {
		s.drone(ctx, f, name, now, out)
	}
}

// hasJSON is `ls box/*.json`: a visible entry ending in .json.
func hasJSON(box string) bool {
	entries, err := os.ReadDir(box)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") && strings.HasSuffix(e.Name(), ".json") {
			return true
		}
	}
	return false
}

// Unsent is the directory of drone dir's letters to the coordinator that its hook could not
// deliver (the mailbox was not writable): letters in the mailbox format, kept for the sweep.
func Unsent(droneDir string) string { return filepath.Join(droneDir, ".unsent") }

// unsent delivers the kept letters of drone name, oldest first, and removes each one that went
// out. One that still cannot be delivered stays for the next pass.
func (s *Sweeper) unsent(ctx context.Context, f paths.Front, name string, out io.Writer) {
	dir := Unsent(f.DroneDir(name))
	for _, p := range mail.List(dir) {
		v, err := mail.Read(p)
		if err != nil {
			fmt.Fprintf(out, "sweep: unreadable unsent letter of %s left in place: %s\n", name, p)
			continue
		}
		get := func(k string) string {
			if x, ok := v.Get(k); ok && x.Truthy() {
				return x.PyStr()
			}
			return ""
		}
		m := mail.Message{From: name, Kind: get("kind"), Subject: get("subject"), Body: get("body")}
		if s.Poster.Deliver(ctx, f, "coord", m, io.Discard) != nil {
			fmt.Fprintf(out, "sweep: unsent letter of %s still NOT delivered (coord mailbox not writable?) — %s\n", name, m.Subject)
			return
		}
		os.Remove(p)
		fmt.Fprintf(out, "sweep: delivered the unsent letter of %s — %s\n", name, m.Subject)
	}
	os.Remove(dir) // only when empty
}

// forward hands a letter stranded in a remote coordinator's local mailbox to it over ssh and
// archives it once that worked.
func (s *Sweeper) forward(ctx context.Context, f paths.Front, remote, p string, out io.Writer) {
	v, err := mail.Read(p)
	if err != nil {
		v = pyjson.NewObject()
	}
	field := func(k string) string {
		x, ok := v.Get(k)
		if !ok || !x.Truthy() {
			return ""
		}
		line, _, _ := strings.Cut(x.PyStr(), "\n")
		return line
	}
	body := ""
	if x, ok := v.Get("body"); ok && x.Truthy() {
		body = x.PyStr()
	}
	kind := field("kind")
	if kind == "" {
		kind = "msg"
	}
	// The subject travels whole, as the send path forwards it: only the address fields are cut
	// to their first line.
	subj := ""
	if x, ok := v.Get("subject"); ok && x.Truthy() {
		subj = x.PyStr()
	}
	m := mail.Message{From: field("from"), Kind: kind, Subject: subj, Body: body}
	if !s.Poster.Forward(ctx, f, remote, m) {
		return
	}
	os.MkdirAll(f.MailArchive, 0o777)
	if os.Rename(p, filepath.Join(f.MailArchive, filepath.Base(p))) != nil {
		return
	}
	fmt.Fprintf(out, "sweep: forwarded stranded letter to coord@%s (%s)\n", remote, subj)
}

func (s *Sweeper) alert(ctx context.Context, title, body string) (string, bool) {
	return alert.Human(ctx, s.Herdr, title, body)
}

// sweepAlert is a letter to the coordinator about drone name in state, held back while the
// marker .sweep-<state> is younger than HIVE_SWEEP_RENOTIFY. An alert that did not reach the
// mailbox does not keep its marker: the next pass tries again.
func (s *Sweeper) sweepAlert(ctx context.Context, f paths.Front, name, state, subject, body string, out io.Writer) {
	mark := filepath.Join(f.DroneDir(name), ".sweep-"+state)
	if t, ok := mtime(mark); ok && s.now().Unix()-t < s.renotify() {
		return
	}
	touch(mark)
	if s.Poster.Deliver(ctx, f, "coord", mail.Message{From: "sweep", Kind: "sweep", Subject: subject, Body: body}, io.Discard) != nil {
		os.Remove(mark)
		fmt.Fprintf(out, "sweep: NOT delivered (coord mailbox not writable?) — %s\n", subject)
		return
	}
	fmt.Fprintf(out, "sweep: %s\n", subject)
}

// sweepState records the states this pass saw: the markers of every other state go, so a drone
// that leaves a state and comes back to it is reported again.
func sweepState(f paths.Front, name string, states ...string) {
	d := f.DroneDir(name)
	entries, err := os.ReadDir(d)
	if err != nil {
		return
	}
	for _, e := range entries {
		n, ok := strings.CutPrefix(e.Name(), ".sweep-")
		if !ok {
			continue
		}
		keep := false
		for _, s := range states {
			if n == s {
				keep = true
			}
		}
		if !keep {
			os.Remove(filepath.Join(d, e.Name()))
		}
	}
}

// drone checks one drone with a brief and no report. The Stop and Notification hooks should have
// mailed the coordinator; when they did not (a hook failure, a crash, a dialog nobody saw), the
// coordinator learns it here.
func (s *Sweeper) drone(ctx context.Context, f paths.Front, name string, now int64, out io.Writer) {
	d := f.DroneDir(name)
	if !isFile(filepath.Join(d, "meta.json")) ||
		isFile(filepath.Join(d, ".mute")) || // a conversational drone: the human drives it
		isFile(filepath.Join(d, ".killed")) || // deliberately concluded, kept for its report
		!isFile(filepath.Join(d, "brief.md")) || // no task yet
		isFile(filepath.Join(d, "report.md")) { // task concluded
		return
	}
	meta, _ := drone.Load(f, name)
	pane := ""
	if meta != nil {
		pane = meta.Get("pane_id")
	}
	st := herdr.Status(ctx, s.Herdr, pane)
	eng, err := engine.ForMeta(meta)
	if err != nil {
		eng, _ = engine.Get(engine.Default)
	}

	// A drone whose context ran out waits on the resume dialog. herdr may report that as blocked
	// or merely idle, so the dialog itself decides.
	question := false
	switch st {
	case "blocked", "idle", "done", "unknown":
		d := s.Lifecycle.In(f.Name).DialogOf(ctx, eng, pane)
		question = d.Kind == engine.Question
		// A dialog the engine explains is reported whatever herdr makes of it: codex's sign-in
		// menu reads as idle, and the idle alert would send the coordinator to the wrong fix.
		if d.Note != "" {
			sweepState(f, name, "blocked")
			s.sweepAlert(ctx, f, name, "blocked", "SWEEP: drone "+name+" is blocked on a dialog",
				d.Note+" Look with hive peek "+name, out)
			return
		}
		if d.Kind == engine.Resume {
			sweepState(f, name, "resume")
			if v, _ := s.Cfg.Get("HIVE_SWEEP_AUTOUNBLOCK"); v == "1" {
				if s.Lifecycle.In(f.Name).Unblock(ctx, name) == nil {
					fmt.Fprintf(out, "sweep: answered the resume dialog for %s\n", name)
					return
				}
			}
			s.sweepAlert(ctx, f, name, "resume", "SWEEP: drone "+name+" waits on the resume dialog",
				"Its context ran out and the session asks how to resume. Answer it: hive unblock "+name, out)
			return
		}
	}

	// A turn ended without a report is a stall only when nothing of the drone's still runs. A
	// drone waiting on its own background shells is reported only once it has waited
	// HIVE_SWEEP_BGWAIT (2 h). A failed scan is asked once more; when it fails again the drone is
	// left as it is for this pass, and after HIVE_SWEEP_NOSCAN failed passes in a row the
	// coordinator hears that the scan keeps failing. The scan knows Claude Code's processes only:
	// for a drone of another engine it is not made (n/a), and never counts as a failed scan.
	bg := 0
	scan := eng.Name() == engine.Default
	if scan && (st == "idle" || st == "done") {
		proc := s.Cfg.String("HIVE_PROC_ROOT", "/proc")
		sid := ""
		if meta != nil {
			sid = meta.Get("session_id")
		}
		bg = BackgroundShells(proc, sid, name)
		if bg == Unknown {
			bg = BackgroundShells(proc, sid, name)
		}
	}
	if bg == Unknown {
		lim := 6
		if v, _ := s.Cfg.Get("HIVE_SWEEP_NOSCAN"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && digits(v) {
				lim = n
			}
		}
		cf := filepath.Join(d, ".sweep-bgunknown")
		unk := 0
		if b, err := os.ReadFile(cf); err == nil {
			if t := strings.TrimRight(string(b), "\n"); digits(t) {
				unk, _ = strconv.Atoi(t)
			}
		}
		unk++
		os.WriteFile(cf, []byte(strconv.Itoa(unk)+"\n"), 0o666)
		fmt.Fprintf(out, "sweep: %s background shells unknown (the /proc scan failed, %d pass(es) in a row) — state kept, checked next pass\n", name, unk)
		if unk >= lim {
			s.sweepAlert(ctx, f, name, "noscan", fmt.Sprintf("SWEEP: cannot scan /proc for drone %s (%d passes in a row)", name, unk),
				"The sweep cannot tell whether "+name+" waits on background shells, so it never reports it idle. Look yourself: hive peek "+name+"; the sweep journal says why the scan fails.", out)
		}
		return
	}
	if bg > 0 {
		sweepState(f, name, "bgwait", "bgstall")
		bgm := filepath.Join(d, ".sweep-bgwait")
		if !exists(bgm) {
			touch(bgm)
			fmt.Fprintf(out, "sweep: %s waits on %d background shell(s) — not reported\n", name, bg)
		}
		since, ok := mtime(bgm)
		if !ok {
			since = now
		}
		if now-since >= int64(s.Cfg.Secs("HIVE_SWEEP_BGWAIT", 7200)) {
			s.sweepAlert(ctx, f, name, "bgstall", fmt.Sprintf("SWEEP: drone %s idle %d min on %d background shell(s), no report", name, (now-since)/60, bg),
				"Its turn ended long ago and its background shells still run. A hung test or watcher? Check hive peek "+name, out)
		}
		return
	}
	switch st {
	case "idle", "done":
		sweepState(f, name, "idle")
	default:
		sweepState(f, name, st)
	}
	switch st {
	case "dead":
		s.sweepAlert(ctx, f, name, "dead", "SWEEP: drone "+name+" is dead, task unfinished",
			"No report and its pane is gone. Revive with history: hive revive "+name+" — or conclude it: hive kill "+name, out)
	case "blocked":
		if question {
			s.sweepAlert(ctx, f, name, "blocked", "SWEEP: drone "+name+" waits on a question",
				"Its agent asks a question and waits for the answer. Read it with hive peek "+name+" and answer it in its pane; Enter alone picks the first option", out)
			break
		}
		s.sweepAlert(ctx, f, name, "blocked", "SWEEP: drone "+name+" is blocked on a dialog",
			"Look with hive peek "+name+"; usually answered by: herdr agent send-keys "+name+" enter", out)
	case "idle", "done":
		body := "Its turn ended but report.md never appeared (report skipped or hook mail lost). Check hive peek " + name + " or: hive say " + name + " 'write the report per the brief'"
		if !scan {
			body += ". Background shells: n/a (" + eng.Name() + " drone)"
		}
		s.sweepAlert(ctx, f, name, "idle", "SWEEP: drone "+name+" sits "+st+" without a report", body, out)
	case "working":
		if age := workedFor(d, now); age >= int64(s.Cfg.Secs("HIVE_WORKING_WARN", 3600)) {
			s.sweepAlert(ctx, f, name, "working", fmt.Sprintf("SWEEP: drone %s working %d min, no report yet", name, age/60),
				"Long tasks happen; if this one should not be one, check hive peek "+name, out)
		}
	}
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// WorkGap is the longest silence between two sweep passes that still counts as working time. The
// timer runs every 5 minutes; a longer silence means the machine, or its sweep, was off (a night
// of suspend), and those hours are no drone's work.
const WorkGap = 15 * 60

// workedFor is how long, in seconds, the drone in dir has worked on its current brief as the
// sweep passes saw it: the time between passes that found it working, each gap counted up to
// WorkGap. Its .worktime keeps "<seconds> <last pass> <brief mtime>"; a new brief starts over.
// The first pass counts the brief's age, up to WorkGap.
func workedFor(dir string, now int64) int64 {
	bt, ok := mtime(filepath.Join(dir, "brief.md"))
	if !ok {
		bt = now
	}
	p := filepath.Join(dir, ".worktime")
	acc, last, brief := int64(0), int64(0), int64(-1)
	if b, err := os.ReadFile(p); err == nil {
		if f := strings.Fields(string(b)); len(f) == 3 {
			acc, _ = strconv.ParseInt(f[0], 10, 64)
			last, _ = strconv.ParseInt(f[1], 10, 64)
			brief, _ = strconv.ParseInt(f[2], 10, 64)
		}
	}
	if brief != bt {
		acc, last = 0, bt
	}
	acc += min(max(now-last, 0), WorkGap)
	os.WriteFile(p, []byte(fmt.Sprintf("%d %d %d\n", acc, now, bt)), 0o666)
	return acc
}
