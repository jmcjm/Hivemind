package hive

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// withSlot appends a text slot's content to a system prompt after a blank line.
func withSlot(prompt, extra string) string {
	if strings.TrimSpace(extra) == "" {
		return prompt
	}
	return prompt + "\n\n" + extra
}

// coordProtocol opens the coordinator's system prompt addition: it names the channel, the front and the
// commands. The rules follow it (creed), the longer doctrine is in the guide.
func coordProtocol(front string) string {
	return `You are the hc-hive coordinator of front '` + front + `': drones run as your sub-agents in herdr-core (hc).
Swarm mail reaches you as a 'HIVE-MAIL' line from hc-hive, not from the human; nothing is typed into your prompt, which belongs to the human.
On HIVE-MAIL run 'hc-hive inbox', answer waiting drones first ('hc-hive send <drone> <subject> --body <text>'), then report to the human.
A drone is started or given a new task with 'hc-hive task <name> <brief>' (a brief needs its boundaries); its report is <drone dir>/report.md.
A new drone lands on the Claude account with room in accounts.conf; '--account NAME' names one; '--engine opencode --model <provider>/<model>' starts it on opencode instead of Claude Code, '--engine codex [--model <slug>]' on codex (its accounts are codex's own). The heavy-build gate is 'hc-hive gate status|queue', one queue with today's hive.
A drone on another machine of this core (hc machine ls): 'hc-hive task <name> <brief> --on <machine> --cwd <directory there>'. It sees only that machine's files: bring a repo with 'hc exec --on <machine> git clone …', a file with 'hc file write --on <machine> <path>'. Its report and letters come here as any other's; hc knows it as <machine>/<name>.
Everything else is plain hc: 'hc ls --label hive.front=` + front + `' (your drones, nested under you), 'hc read <name>', 'hc kill <name>'. Never 'hc send' or 'hc keys' to a drone: write a letter.
A drone that ends without a report sends you a 'died' letter; one whose agent died alone is revived by itself. 'hc-hive revive <name> [--account NAME]' brings a drone back in its conversation (after hc kill, or onto another account).
A drone that runs and gets nowhere sends you a 'stuck' letter: silent since its start, blocked on a dialog, idle without a report, or very long in one turn or on its background shells. It says since when and what to do; look with 'hc read <name>' before you act.
Other fronts have coordinators of their own: write to one as '<front>:coord' only when the human asks; their drones are not yours.`
}

// droneProtocol is a drone's system prompt addition.
func droneProtocol(name, dir, front string) string {
	fronted := ""
	if front != "" {
		fronted = " You belong to front '" + front + "': 'coord' is that front's coordinator. Other fronts have coordinators of their own, reachable as '<front>:coord' — write to them only when your brief says so."
	}
	return "You are drone '" + name + "' in a swarm of agents run by a coordinator (another agent), started by hc-hive." + fronted + `
The human does NOT read your terminal — only what you write to files and send counts.

Task report: write it to ` + dir + `/report.md (the brief gives the format). Without a report the task does not count.

Swarm mail (the 'hc-hive' command, it is in PATH):
- send: hc-hive send <recipient> '<subject>' --body '<text>'   (recipient: coord | drone name | all)
- read: hc-hive inbox        (your mailbox; consumes what it shows)
- wait for an answer: hc-hive inbox --from coord --wait   (only coord's letters, up to 10 min; the others stay)
- swarm: hc ls               (who is alive and what they are working on)
When you see 'HIVE-MAIL' — immediately run 'hc-hive inbox' and handle its contents.
Report questions and blockers via 'hc-hive send coord' — do not wait idly, nobody watches your terminal.
Full test gates and heavy builds: 'hc-hive gate enter '<what, ~N min>'' and 'hc-hive gate release' (one queue with today's hive; where a brief says 'hive gate', use 'hc-hive gate').`
}

// taskPrompt is the one line that points a drone at its brief.
func taskPrompt(dir string) string {
	return "Read " + dir + "/brief.md and carry out the task it describes."
}

// liveCoord is the front's coordinator when its terminal runs on the core answering now.
func (e *Env) liveCoord() (*Session, core.Terminal, error) {
	c, t, absent, err := e.findCoord()
	if err != nil {
		return c, t, err
	}
	return c, t, absent
}

// findCoord looks for the front's coordinator. absent says why there is none, for certain; err
// that the record or the core gave no clear answer, so one may well run.
func (e *Env) findCoord() (c *Session, t core.Terminal, absent, err error) {
	c, err = readSession(e.coordPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, t, Die("no coordinator: start one with hc-hive coord-start"), nil
	}
	if err != nil {
		return nil, t, nil, Die("cannot read the coordinator's record %s: %v. Repair that file, or move it away: coord-start then starts a fresh coordinator, or names the one that still runs", e.coordPath(), err)
	}
	ctx, cancel := e.ctx()
	defer cancel()
	st, err := e.Core.Status(ctx)
	if err != nil {
		return c, t, nil, Die("%v", err)
	}
	if st.Core.ID != c.CoreID {
		return c, t, Die("the coordinator was started on another core (%s, this one is %s): start one here with hc-hive coord-start", c.CoreID, st.Core.ID), nil
	}
	if c.Terminal != "" {
		if t, err = e.Core.Get(ctx, c.Terminal); err != nil && !core.NotFound(err) {
			return c, t, nil, Die("cannot tell whether the coordinator (%s) runs: %v", c.Terminal, err)
		}
	}
	// A kept terminal whose Claude died alone, or that came back from a reboot without a session
	// to resume, is a bare shell under the coordinator's labels: no coordinator.
	if !t.Live() || bareShell(t) || t.Labels[LabelRole] != RoleCoord || t.Labels[LabelFront] != e.Front.Label() {
		return c, t, Die("the coordinator (%s) is not running: start one with hc-hive coord-start", c.Terminal), nil
	}
	return c, t, nil, nil
}

// efforts are the levels Claude Code's --effort takes.
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

// effort is the reasoning effort setting key names, "" for none, refused when Claude Code would
// not take it.
func (e *Env) effort(key string) (string, error) {
	v := e.Cfg.String(key, "")
	if v != "" && !slices.Contains(efforts, v) {
		return v, fmt.Errorf("%s='%s' is not a reasoning effort — %s (empty leaves it to Claude Code)", key, v, strings.Join(efforts, ", "))
	}
	return v, nil
}

// CoordStart starts the front's coordinator in a terminal of its own, placed in a "hive" space of
// the Herdr app and pinned to the top of its agent lists. A coordinator that runs already is left
// alone. One that was lost (its terminal fell back to a bare shell, because the core does not
// resume a program lost within 10 s of its start, or ended other than by hc kill) comes back in
// its conversation, on its engine, with the options it had and new settings and prompt files;
// without a transcript to resume, with o.Fresh or on another engine, it starts fresh. On Claude Code
// Remote Control is always on, under the coordinator's name unless o or the lost one's command line
// has another.
func (e *Env) CoordStart(o LaunchOptions) error {
	// Without --engine a lost coordinator comes back on its own engine. Whether one on record is lost,
	// and not ended by hc kill, only the core can tell: then the check waits for its answer.
	eng, err := coordEngineNamed(o.Engine)
	if err != nil {
		return err
	}
	rec, _ := readSession(e.coordPath())
	checked := o.Engine != "" || rec == nil || rec.Engine == ""
	if checked {
		if err := eng.coordCheck(e, &o); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(e.Front.Dir, 0o777); err != nil {
		return Die("coord-start: cannot create %s: %v", e.Front.Dir, err)
	}
	unlock, err := lock.Flock(filepath.Join(e.Front.Dir, ".coord-start.lock"), 30*time.Second)
	if err != nil {
		return Die("coord-start: another coord-start of this front is under way: %v — nothing started", err)
	}
	defer unlock()
	ctx, cancel := e.ctx()
	defer cancel()
	st, err := e.Core.Up(ctx)
	if err != nil {
		return Die("%v", err)
	}
	if err := e.adoptCoord(ctx, st.Core.ID); err != nil {
		return err
	}
	old, ot, absent, err := e.findCoord()
	if err != nil {
		return Die("coord-start: %v — nothing started", err)
	}
	if absent == nil && !e.typedInto(ot) {
		if busyShell(ot) {
			return notCoord(ot, titleOf(old))
		}
		if o.Engine != "" && o.Engine != old.engineName() {
			return Die("coord-start: the coordinator runs already in %s, on %s — nothing started. For one on %s: hc kill %s, then this coord-start again", ot.Address, titleOf(old), eng.title(), ot.Address)
		}
		fmt.Fprintf(e.Out, "coord-start: the coordinator runs already in %s (%s)\n", ot.Address, cmp.Or(old.SessionID, titleOf(old)))
		return nil
	}
	// Only a terminal that still carries this front's coordinator labels is retired: any other
	// shell is somebody's, not ours to end.
	stale := old != nil && old.CoreID == st.Core.ID && e.fallen(ot)
	ended := !ot.Live() && ot.Reason == "killed" // on purpose, by hc kill
	lost := old != nil && !ended && !(ot.Live() && coordIn(ot))
	if !checked {
		if lost {
			if eng, err = coordEngineNamed(old.Engine); err != nil {
				return err
			}
		}
		if err := eng.coordCheck(e, &o); err != nil {
			return err
		}
	}
	// The record of what is started now.
	s := &Session{Role: RoleCoord, CoreID: st.Core.ID, Cwd: e.coordHome(), Started: e.Now().Format(time.RFC3339)}
	moved := lost && o.Engine != "" && o.Engine != old.engineName()
	if lost && old.SessionID != "" && !o.Fresh && !moved {
		o.resume = eng.coordResume(e, s, old, ot, &o)
	}
	if o.resume {
		s.SessionID = old.SessionID
		if old.Cwd != "" { // --resume finds a session only from the directory it ran in
			s.Cwd = old.Cwd
		}
	}
	if err := os.MkdirAll(s.Cwd, 0o777); err != nil {
		return Die("coord-start: cannot create %s: %v", s.Cwd, err)
	}
	e.markDir()
	text, err := e.coordPrompt()
	if err != nil {
		return err
	}
	if err := writePrompt(e.coordPromptPath(), text); err != nil {
		return Die("coord-start: cannot write the coordinator's prompt: %v", err)
	}
	l, err := eng.coordStart(e, s, o, e.coordPromptPath())
	if err != nil {
		return err
	}
	if stale {
		// Somebody may have started a program in the shell since the look above.
		if ot, err = e.Core.Get(ctx, ot.Address); err != nil || !ot.Live() {
			return Die("coord-start: the coordinator's terminal ended just now — nothing started. Run hc-hive coord-start again")
		}
		if !e.fallen(ot) {
			return notCoord(ot, titleOf(old))
		}
		// Typed into the shell, coord-start leaves it alive, and its programs with it.
		if jobs := children(ot.PID); len(jobs) > 0 && !e.inside(ctx, ot.Address) {
			return Die("coord-start: the coordinator's terminal %s fell back to a shell, which still has %s, suspended or in the background — nothing started. End that, or run hc-hive coord-start in that terminal, which leaves the shell alive", ot.Address, strings.Join(jobs, ", "))
		}
	}
	ts, err := e.Core.List(ctx, map[string]string{LabelRole: RoleCoord, LabelFront: e.Front.Label()}, false)
	if err != nil {
		return Die("coord-start: cannot tell whether a coordinator runs: %v — nothing started", err)
	}
	for _, t := range ts {
		if t.Live() && t.Local() && !(stale && t.Address == ot.Address) {
			return Die("coord-start: %s is a live terminal of this front's coordinator that %s does not name — nothing started. If it is not wanted: hc kill %s, then hc-hive coord-start again", t.Address, e.coordPath(), t.Address)
		}
	}
	// Still without its terminal: should this coord-start not get to its end, the next one goes on
	// from here.
	self := e.agentNamed("coord")
	if err := self.write(s); err != nil {
		return Die("coord-start: cannot record the coordinator: %v — nothing started", err)
	}
	if stale {
		if err := e.retireShell(ctx, ot); err != nil {
			return err
		}
	}
	name := e.coordName()
	if t, err := e.Core.Get(ctx, name); err == nil && t.Live() {
		fmt.Fprintf(e.Out, "coord-start: %s keeps the name %s until it exits; the new coordinator's terminal has no name\n", t.Address, name)
		name = ""
	}
	env := e.termEnv(RoleEnv, RoleCoord)
	maps.Copy(env, l.env)
	labels := map[string]string{
		LabelRole: RoleCoord, LabelFront: e.Front.Label(),
		"herdr.space": space, "herdr.tab": e.coordName(), "herdr.pinned": "1",
	}
	maps.Copy(labels, l.labels)
	t, err := e.Core.Start(ctx, core.Run{
		Argv:     l.argv,
		Cwd:      s.Cwd,
		Env:      env,
		Labels:   labels,
		Name:     name,
		NoParent: true,
		Keep:     true, // brought back after a core stop, a crash or a reboot (the resume hook)
	})
	if err != nil {
		return Die("coord-start: %v", err)
	}
	s.Name, s.Terminal = name, t.Address
	if err := self.write(s); err != nil {
		return Die("coord-start: cannot record the coordinator: %v", err)
	}
	on := ""
	if s.Engine != "" {
		on = " --engine " + s.Engine
		if s.Model != "" {
			on += " --model " + s.Model
		}
	}
	switch {
	case o.resume:
		fmt.Fprintf(e.Out, "coord-start: the coordinator was lost: RESUMED its previous conversation, session %s. If it does not come up, or for a fresh one: hc kill %s; hc-hive coord-start --fresh%s\n", s.SessionID, t.Address, on)
	case moved:
		fmt.Fprintf(e.Out, "coord-start: the lost coordinator ran on %s, whose conversation does not go on elsewhere: started a FRESH coordinator on %s\n", titleOf(old), eng.title())
	case stale && !o.Fresh:
		fmt.Fprintln(e.Out, "coord-start: the coordinator's terminal had fallen back to a shell and there is no conversation to resume: started a FRESH coordinator")
	default:
		fmt.Fprintln(e.Out, "coord-start: started a FRESH coordinator")
	}
	session := "session " + s.SessionID
	if s.SessionID == "" {
		session = eng.title() + ", a session from its first message on"
	}
	fmt.Fprintf(e.Out, "coord-start: coordinator of front %s: %s in %s (%s, space %s, tab %s)\n", e.Front.Label(), t.Address, s.Cwd, session, space, e.coordName())
	return nil
}

// adoptCoord goes on from a coord-start that got no further than coord.json without a terminal:
// a live terminal of this front's coordinator, the old shell or the new one, goes back on record.
func (e *Env) adoptCoord(ctx context.Context, coreID string) error {
	c, err := readSession(e.coordPath())
	if err != nil || c.Terminal != "" {
		return nil
	}
	ts, err := e.Core.List(ctx, map[string]string{LabelRole: RoleCoord, LabelFront: e.Front.Label()}, false)
	if err != nil {
		return Die("coord-start: cannot look for the coordinator's terminal: %v — nothing started", err)
	}
	for _, t := range ts {
		if t.Live() && t.Local() {
			c.Name, c.Terminal, c.CoreID = t.Name, t.Address, coreID
			if err := e.agentNamed("coord").write(c); err != nil {
				return Die("coord-start: cannot record the coordinator: %v — nothing started", err)
			}
			break
		}
	}
	return nil
}

// fallen reports whether t is this front's coordinator terminal, fallen back to a shell with
// nothing at its front but, at most, this command.
func (e *Env) fallen(t core.Terminal) bool {
	return t.Live() && (bareShell(t) || e.typedInto(t)) &&
		t.Labels[LabelRole] == RoleCoord && t.Labels[LabelFront] == e.Front.Label()
}

// typedInto reports whether this command is what t's foreground shows.
func (e *Env) typedInto(t core.Terminal) bool {
	return !coordIn(t) && e.Getenv("HC_TERMINAL_ID") == t.Address && t.Foreground != nil && t.Foreground.PID == syscall.Getpgrp()
}

// notCoord refuses to replace t, the terminal of a coordinator on the agent title names, because of
// what its shell runs.
func notCoord(t core.Terminal, title string) error {
	runs := "something else"
	if t.Foreground != nil {
		runs = "'" + strings.Join(t.Foreground.Argv, " ") + "'"
	}
	if coordIn(t) {
		return Die("coord-start: %s was just started in %s, the coordinator's terminal: %s — nothing started", title, t.Address, runs)
	}
	return Die("coord-start: no coordinator runs: its terminal %s fell back to a shell, which now runs %s, not %s — nothing started. End that program, then run hc-hive coord-start again", t.Address, runs, title)
}

// retireShell takes the coordinator's place away from t, the shell a coordinator's kept terminal
// fell back to. The shell is ended, unless coord-start runs inside it (typed there, or in a
// terminal below it): then it only loses the coordinator's labels and its keep.
func (e *Env) retireShell(ctx context.Context, t core.Terminal) error {
	if !e.inside(ctx, t.Address) {
		if _, err := e.Core.Kill(ctx, t.Address); err != nil {
			return Die("coord-start: cannot end %s, the shell the coordinator's terminal fell back to: %v", t.Address, err)
		}
		return nil
	}
	gone := map[string]string{}
	for k := range t.Labels {
		gone[k] = ""
	}
	if err := e.Core.Label(ctx, t.Address, gone); err != nil {
		return Die("coord-start: cannot take the coordinator's labels off %s, this shell: %v", t.Address, err)
	}
	if err := e.Core.Keep(ctx, t.Address, false); err != nil {
		return Die("coord-start: cannot take keep off %s, this shell: %v", t.Address, err)
	}
	return nil
}

// inside reports whether this process runs in terminal address or in a terminal below it.
func (e *Env) inside(ctx context.Context, address string) bool {
	at := e.Getenv("HC_TERMINAL_ID")
	for range 32 {
		if at == "" {
			return false
		}
		if at == address {
			return true
		}
		t, err := e.Core.Get(ctx, at)
		if err != nil {
			return false
		}
		at = t.Parent
	}
	return false
}

// TaskOptions are task's flags for a drone it starts.
type TaskOptions struct {
	LaunchOptions
	Cwd string
	// On is the machine to start on, by its name in hc ("" is this one, or the drone's own).
	On string
	// Account is the Claude account to start on ("" lets accounts.conf pick, "default" is ~/.claude).
	Account string
	// Force starts on a named account that has no room.
	Force bool
}

// start runs drone name as a child of the coordinator, on its brief as the first prompt.
func (e *Env) start(name string, coord *Session, eng droneEngine, o TaskOptions, account, accDir, prompt string) error {
	dir := e.Front.DroneDir(name)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return Die("task: cannot create %s: %v", dir, err)
	}
	s := &Session{Name: name, Role: RoleDrone, Prompt: prompt, Cwd: cwdOr(o.Cwd), Account: account,
		Settings: eng.settings(e), Task: brief.Title(mustRead(filepath.Join(dir, "brief.md")))}
	l, err := eng.start(e, s, o, accDir)
	if err != nil {
		return err
	}
	if old, _ := e.drone(name); old != nil {
		s.Extra, s.Former = old.Extra, old.Former
	}
	if err := e.startDrone(s, coord, l); err != nil {
		return Die("task: %v", err)
	}
	if err := e.agentNamed(name).write(s); err != nil {
		return Die("task: cannot record drone %s: %v", name, err)
	}
	fmt.Fprintf(e.Out, "task: drone %s started in %s under the coordinator %s (%s)\n", name, s.Terminal, coord.Terminal, l.where)
	e.emit(hiveplugin.EventDroneSpawned, name, map[string]any{"resumed": false, "engine": s.engineName(), "cwd": s.Cwd, "account": account})
	return nil
}

// taskLetterWaits reports whether drone name's mailbox still holds a task letter.
func (e *Env) taskLetterWaits(name string) bool {
	return slices.ContainsFunc(mail.List(e.Front.Mailbox(name)), isTaskLetter)
}

// retireTaskLetters archives the task letters drone name never read, before a start with a new
// brief: they point at the same brief.md, and its ear would have it run a second time. Other mail
// stays.
func (e *Env) retireTaskLetters(name string) error {
	for _, p := range mail.List(e.Front.Mailbox(name)) {
		if !isTaskLetter(p) {
			continue
		}
		if err := os.MkdirAll(e.Front.MailArchive, 0o777); err != nil {
			return err
		}
		if err := os.Rename(p, filepath.Join(e.Front.MailArchive, filepath.Base(p))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		fmt.Fprintf(e.Out, "task: an earlier task letter that %s never read is archived\n", name)
	}
	return nil
}

func isTaskLetter(p string) bool {
	l, err := mail.Read(p)
	if err != nil {
		return false
	}
	k, ok := l.Get("kind")
	return ok && k.Kind == pyjson.String && k.Str == "task"
}

// changedSettings names the settings that mean something else in now than in was.
func changedSettings(was, now map[string]string) []string {
	var out []string
	for k := range was {
		if !sameSetting(k, was, now) {
			out = append(out, k)
		}
	}
	for k := range now {
		if _, ok := was[k]; !ok && !sameSetting(k, was, now) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// sameSetting compares setting k as the engines read it: a list by its entries. An unset one is an
// empty one, and the order of entries does not matter, except for the rules: they are read in
// their order, and unset means the default file.
func sameSetting(k string, a, b map[string]string) bool {
	sep := func(r rune) bool { return r == ',' }
	switch k {
	case "HIVE_OPENCODE_RULES", "HIVE_CODEX_RULES":
		_, inA := a[k]
		_, inB := b[k]
		return inA == inB && slices.Equal(entries(a[k], sep), entries(b[k], sep))
	case "HIVE_DRONE_DISALLOWED_TOOLS":
		sep = func(r rune) bool { return r == ',' || r == ' ' }
	case "HIVE_OPENCODE_DENY", "HIVE_CODEX_DENY":
	default:
		return a[k] == b[k]
	}
	sorted := func(v string) []string {
		out := slices.Compact(slices.Sorted(slices.Values(entries(v, sep))))
		if k == "HIVE_DRONE_DISALLOWED_TOOLS" { // neither opencode nor codex has this one to lose
			out = slices.DeleteFunc(out, func(t string) bool { return t == "PushNotification" })
		}
		return out
	}
	return slices.Equal(sorted(a[k]), sorted(b[k]))
}

func entries(v string, sep func(rune) bool) []string {
	var out []string
	for _, x := range strings.FieldsFunc(v, sep) {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// readBrief reads task's brief argument: stdin for "-", else the file it names, else the argument
// itself as the brief's text. Only an argument with whitespace is taken as text: a mistyped path
// is one word, and must not become a brief (HIVE_NO_RULES=1 would even start a drone on it).
func readBrief(src string, stdin io.Reader) ([]byte, error) {
	if src == "-" {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return nil, Die("cannot read the brief from stdin: %v", err)
		}
		return b, nil
	}
	if fi, err := os.Stat(src); err == nil && fi.Mode().IsRegular() {
		b, err := os.ReadFile(src)
		if err != nil {
			return nil, Die("cannot read the brief: %s: %v", src, err)
		}
		return b, nil
	}
	if strings.ContainsAny(src, " \t\n") {
		return []byte(src), nil
	}
	return nil, Die("cannot read the brief: %s is not a file (a brief given as text is more than one word; '-' reads stdin)", src)
}

// droneRuns reports whether a live terminal of drone name runs on the core, or where the drone's
// record says when that is another machine.
func (e *Env) droneRuns(name string) bool {
	ctx, cancel := e.ctx()
	defer cancel()
	at := name
	d, _ := e.drone(name)
	if d.remote() {
		at = d.Terminal
	}
	t, err := e.Core.Get(ctx, at)
	return err == nil && t.Live() && t.Labels[LabelDrone] == name && !(d.remote() && bareShell(t))
}

// installBrief makes text drone name's brief.md. The previous report is kept beside, not deleted: it
// is often the input to the next task. The drone's context guard starts afresh with every brief, and
// takes its limit from the brief's 'Context:' line.
func (e *Env) installBrief(name string, text []byte) error {
	dir := e.Front.DroneDir(name)
	report := filepath.Join(dir, "report.md")
	if _, err := os.Stat(report); err == nil {
		prev := filepath.Join(dir, "report."+e.Now().Format("20060102-150405")+".md")
		if err := os.Rename(report, prev); err != nil {
			return Die("cannot archive the previous report of %s (%v) — nothing changed", name, err)
		}
		fmt.Fprintf(e.Out, "task: previous report of %s archived as %s\n", name, prev)
	}
	staged := filepath.Join(dir, ".brief.staged")
	if err := os.WriteFile(staged, text, 0o666); err != nil {
		os.Remove(staged)
		return Die("cannot install the brief for %s", name)
	}
	if err := os.Rename(staged, filepath.Join(dir, "brief.md")); err != nil {
		os.Remove(staged)
		return Die("cannot install the brief for %s", name)
	}
	os.Remove(filepath.Join(dir, ".ctx-guard"))
	return nil
}

func mustRead(p string) []byte {
	b, _ := os.ReadFile(p)
	return b
}

// Task gives drone name a brief: the one command that makes and feeds drones. A drone that does
// not run is started with the brief as the positional prompt of its command line, as a child of
// the coordinator; a running one gets a task letter, which its ear turns into a wake-up. Either
// way nothing is typed into a prompt. A brief without boundaries is refused as today's hive
// refuses it, before anything changes.
func (e *Env) Task(name, src string, stdin io.Reader, o TaskOptions) error {
	if why := nameProblem(name); why != "" {
		return Die("task: invalid drone name %q: %s — nothing changed", name, why)
	}
	if f, ok := e.droneFront(name); ok && f.Name != e.Front.Name {
		return Die("task: drone %s belongs to front %s — drone names are unique across fronts (hc-hive --front %s task …)", name, f.Label(), f.Label())
	}
	if dir, ok := e.tuiDrone(name); ok {
		return Die("task: drone name %s is taken by today's hive (%s) — the shared gate tells drones apart by name; pick another", name, dir)
	}
	text, err := readBrief(src, stdin)
	if err != nil {
		return err
	}
	if d, _ := e.drone(name); d.remote() {
		ctx, cancel := e.ctx()
		e.followMachines(ctx, new(sync.Mutex))
		cancel()
	}
	// A running drone keeps its engine, and so does one that ended on another engine than Claude
	// Code, with its model; a new one gets --engine, else HIVE_ENGINE.
	runs, model, kept := e.droneRuns(name), o.Model, false
	if o.Engine == "" {
		o.Engine = e.Cfg.String("HIVE_ENGINE", EngineClaude)
		if d, _ := e.drone(name); d != nil && (runs || d.Engine != "") {
			o.Engine, kept = d.engineName(), d.Engine != ""
			o.Model = cmp.Or(o.Model, d.Model)
		}
	}
	eng, err := engineNamed(o.Engine)
	if err != nil {
		return err
	}
	on, err := e.placeTask(name, &o)
	if err != nil {
		return err
	}
	if err := eng.check(e, name, &o, runs); err != nil {
		return err
	}
	if on == nil && !runs { // another machine is asked further down
		if err := eng.ready(e, name, o); err != nil {
			return err
		}
	}
	v := brief.VocabularyFrom(e.Cfg)
	// The plugins' brief gates see the brief as written, its boundary blocks named, not expanded.
	in := plugin.BriefIn{Drone: name, Front: e.Front.Label(), Brief: string(text), Rules: v.Names(text), Meta: plugin.DroneOf(e.Front, name).Meta}
	if in.Rules == nil {
		in.Rules = []string{}
	}
	gctx, gcancel := e.ctx()
	verdict := e.Plugins().Gate(gctx, in)
	gcancel()
	if verdict.Refusal != "" {
		return Die("brief refused: %s", verdict.Refusal)
	}
	for _, w := range verdict.Warnings {
		fmt.Fprintf(e.Err, "task: warning — %s\n", w)
	}
	expanded, files, err := v.Expand(text, e.Machine.Rules)
	var refused *brief.RefusedError
	switch {
	case err == nil:
		text = expanded
		if len(files) > 0 {
			var names []string
			for _, p := range files {
				names = append(names, filepath.Base(p))
			}
			fmt.Fprintf(e.Out, "task: boundaries for %s from %s\n", name, strings.Join(names, " "))
		}
	case errors.Is(err, brief.ErrNoBoundaries):
		if e.Cfg.String("HIVE_NO_RULES", "0") != "1" {
			kw, head := v.Primary()
			return Die("brief has no boundaries — add a line '%s: <blocks>' (blocks in %s: %s) or a '## %s' section (HIVE_NO_RULES=1 to skip on purpose)",
				kw, e.Machine.Rules, v.Listing(e.Machine.Rules), head)
		}
	case errors.As(err, &refused):
		return Die("brief refused: %s", refused.Msg)
	default:
		return Die("brief refused: could not expand its boundaries")
	}
	limit, written, ok := brief.ContextLimit(text)
	if !ok {
		return Die("brief refused: 'Context: %s' — use large, off or a token count (900k)", written)
	}
	dir := e.Front.DroneDir(name)
	there := &checkAnswer{Dir: dir}
	if on != nil {
		if there, err = e.checkRemote(on, name, runs, &o); err != nil {
			return err
		}
	}
	// As today's hive: the site's slot file replaces the reporting protocol, the plugins' texts
	// follow it, and the footer takes both.
	custom, _ := brief.Slot(e.Machine.Dir, brief.SlotReportProtocol)
	extra := append(e.pluginText(hiveplugin.SlotReportProtocol, name), verdict.ReportProtocol...)
	footer := e.slot(hiveplugin.SlotFooter, name)
	text = append(text, brief.ReportProtocol(there.Dir, custom)+brief.Extra(there.Dir, extra)+brief.Footer(footer)...)

	coord, _, err := e.liveCoord()
	if err != nil {
		return err
	}
	fresh := !isDir(dir)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return Die("task: cannot create %s: %v", dir, err)
	}
	// One task at a time per drone: two calls that both passed the checks below would each
	// install a brief, and the first would never run.
	unlock, ok, err := lock.TryFlock(filepath.Join(dir, ".task.lock"))
	if err != nil {
		return Die("task: cannot lock %s: %v", dir, err)
	}
	if !ok {
		return Die("another task for drone %s is being given right now. Wait for its report and retry", name)
	}
	defer unlock()
	// A drone this call failed to start leaves nothing behind, unless its terminal came up anyway
	// (it reads brief.md from here). Runs before unlock, so no other task sees the directory go.
	started := false
	if fresh {
		defer func() {
			if !started && !e.droneRuns(name) {
				os.RemoveAll(dir)
			}
		}()
	}
	d, err := e.drone(name)
	if err != nil {
		return Die("task: cannot read the meta of %s: %v", name, err)
	}
	if err := e.stays(d, on); err != nil { // another task may have made it since the look above
		return err
	}
	running := false
	if d != nil {
		ctx, cancel := e.ctx()
		t, err := e.Core.Get(ctx, d.Terminal)
		cancel()
		running = err == nil && t.Live() && t.Labels[LabelDrone] == name
		if running && d.remote() && bareShell(t) { // what a dead one left; it holds the name
			if err := e.endShell(t); err != nil {
				return err
			}
			running = false
		}
		if on != nil && d.remote() && !running && runs {
			return Die("task: drone %s on %s ended just now, or its machine does — nothing changed. Give the task again", name, d.Machine)
		}
		// The current task's report is written at the end of the turn, after task would have
		// archived report.md and replaced brief.md: a second task now would lose it.
		// A drone just started reports no state until Claude Code is up, and its first brief has
		// not run yet: only a known state that is not working is safe.
		if running && d.waitsForBrief() {
			return Die("drone %s has not taken its brief yet — a new task now would replace a brief before it ran. Just started, it needs a moment; if a letter said that its start failed: hc kill %s, then this task again — nothing changed", name, name)
		}
		if running && (t.Status == nil || t.Status.State == "") {
			return Die("drone %s has not reported a state yet (just started?) — a new task now would replace a brief before it ran. Wait for its report and retry", name)
		}
		if running && t.Status.State == "working" {
			return Die("drone %s is working — a new task now would replace its brief and lose the report of the current one. Wait for its report and retry", name)
		}
		if running && e.taskLetterWaits(name) {
			return Die("drone %s has not read its last task letter yet — a second task would replace that brief before it ran. Wait for its report and retry", name)
		}
		if running && o.Engine != d.engineName() {
			return Die("task: drone %s runs on %s; --engine applies only to a drone being started (hc kill %s first) — nothing changed", name, d.engineName(), d.hcName())
		}
		if running && o.Account != "" && accounts.Label(normalAccount(o.Account)) != accounts.Label(normalAccount(d.Account)) {
			return Die("task: drone %s runs on account %s; --account applies only to a drone being started (hc kill %s first) — nothing changed", name, accounts.Label(normalAccount(d.Account)), d.hcName())
		}
		// A record without an engine, Claude Code's, does not tell the model; codex without one runs
		// on the account's.
		if running && model != "" && d.Engine != "" && model != d.Model {
			return Die("task: drone %s runs on %s; --model applies only to a drone being started (hc kill %s first) — nothing changed", name, cmp.Or(d.Model, "the account's model"), d.hcName())
		}
	}
	if running {
		if c := changedSettings(d.Settings, eng.settings(e)); len(c) > 0 {
			return Die("task: drone %s was started with another %s, and %s takes it only at its start. hc kill %s, then this task again; or give the task with the settings it was started with — nothing changed", name, strings.Join(c, ", "), eng.title(), d.hcName())
		}
	}
	if runs && !running { // it ended since the look above: this is a start, with a start's checks
		if err := eng.check(e, name, &o, false); err != nil {
			return err
		}
		if err := eng.ready(e, name, o); err != nil {
			return err
		}
	}
	var account, accDir string
	if !running {
		if on != nil {
			o.Account = there.Account
		} else if account, accDir, err = eng.account(e, name, o); err != nil {
			return err
		}
		if kept {
			fmt.Fprintf(e.Out, "task: %s stays on %s, model %s (--engine and --model change it)\n", name, o.Engine, cmp.Or(o.Model, "of the account"))
		}
	}
	var prepared *prepareAnswer
	start := newSessionID()
	if on != nil {
		// The last report may not have come yet, and is put away there in a moment.
		if d != nil && !e.lastMail(d) {
			return Die("task: machine %s does not answer — nothing changed", on.Name)
		}
		if prepared, err = e.prepareRemote(on, name, running, o, start, text); err != nil {
			return err
		}
	}
	if err := e.installBrief(name, text); err != nil {
		return err
	}
	if limit != "" {
		fmt.Fprintf(e.Out, "task: context limit of %s for this task: %s\n", name, limit)
	}
	assigned := func() {
		var kv []string
		tracked := false
		for _, p := range verdict.Meta {
			if !coreKey(p[0]) {
				kv = append(kv, p[0], p[1])
				tracked = tracked || p[0] == "clickup_task"
			}
		}
		// As today's hive: with ClickUp configured, a brief no gate tied to a task holds none, or
		// the turn-end sync would report this task's result to the previous task.
		if _, err := os.Stat(filepath.Join(e.Machine.Dir, "clickup", "config")); err == nil && !tracked {
			kv = append(kv, "clickup_task", "", "modules", "", "impact", "")
		}
		if len(kv) > 0 && drone.SetMeta(e.metaPath(name), kv...) != nil {
			fmt.Fprintf(e.Err, "task: warning — could not record the plugins' meta keys of %s\n", name)
		}
		e.emit(hiveplugin.EventTaskAssigned, name, map[string]any{"brief": filepath.Join(dir, "brief.md"), "title": brief.Title(text)})
	}
	if !running {
		if err := e.retireTaskLetters(name); err != nil {
			return Die("task: cannot archive an earlier task letter of %s: %v — nothing started", name, err)
		}
		if on != nil {
			s, refused, err := e.startRemote(on, coord, name, start, o, text, prepared)
			started = !refused
			if err != nil {
				return err
			}
			fmt.Fprintf(e.Out, "task: drone %s started in %s under the coordinator %s (%s)\n", name, s.Terminal, coord.Terminal, s.whereThere())
			e.emit(hiveplugin.EventDroneSpawned, name, map[string]any{"resumed": false, "engine": s.engineName(), "cwd": s.Cwd, "account": s.Account})
		} else if err := e.start(name, coord, eng, o, account, accDir, taskPrompt(dir)); err != nil {
			return err
		}
		started = true
		assigned()
		return nil
	}
	d.Task = brief.Title(text)
	writeSession(e.metaPath(name), d)
	assigned()
	if _, err := mail.Put(e.Front.Mailbox(name), mail.Letter{From: "coord", To: name, Kind: "task",
		Subject: "new task", Body: taskPrompt(there.Dir)}); err != nil {
		return Die("task: cannot deliver the task letter to %s: %v", name, err)
	}
	e.carry(name)
	fmt.Fprintf(e.Out, "task: brief installed for %s; its ear hears the task letter\n", name)
	return nil
}
