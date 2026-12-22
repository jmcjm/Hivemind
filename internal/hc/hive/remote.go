package hive

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/shquote"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Drones on another machine (task --on), as the coordinator's side sees them. The machine is one the
// owner added to hc (hc machine add); everything goes through this core's line to it, and starts
// here: the binary, the checks and files of a start (outpost.go), the terminal, the mail (link.go).
// Here a drone keeps its directory and mailbox, so the rest of hc-hive reads it as any other.

// machineVersion is the first hc that runs what drones there need.
var machineVersion = []int{0, 1, 23}

// The time limits of the calls to an outpost. A line that is dead but not broken takes the core up
// to 45 s to notice, and calls hang that long.
const (
	checkLimit   = 3 * time.Minute // may measure the accounts there
	prepareLimit = time.Minute
	deliverLimit = 5 * time.Minute
	adoptLimit   = 45 * time.Second
	// startLimit is how long a start without an answer may still come true: longer than task waits.
	startLimit = 2 * time.Minute
)

// remote reports whether drone s runs on another machine.
func (s *Session) remote() bool { return s != nil && s.MachineID != "" }

// hcName is what hc calls drone s's terminal: its name here, machine/name there.
func (s *Session) hcName() string {
	if s.remote() {
		return s.Machine + "/" + s.Name
	}
	return s.Name
}

// errMachineGone is a machine this core no longer has.
var errMachineGone = errors.New("is no longer among this core's machines (hc machine ls)")

// machineByID finds a drone's machine, whatever it is called now; it has to answer.
func (e *Env) machineByID(ctx context.Context, id string) (core.Machine, error) {
	ms, err := e.Core.Machines(ctx)
	if err != nil {
		return core.Machine{}, err
	}
	i := slices.IndexFunc(ms, func(m core.Machine) bool { return m.ID == id })
	if i < 0 {
		return core.Machine{}, errMachineGone
	}
	return ms[i], answers(ms[i])
}

func answers(m core.Machine) error {
	switch {
	case m.State == "needs_login":
		return fmt.Errorf("does not answer: it wants a login (hc machine login %s)", m.Name)
	case !m.Connected():
		return fmt.Errorf("does not answer (hc machine ls: %s)", m.State)
	}
	return nil
}

// machineFor is the machine a task for drone d (nil: a new one) with --on on goes to; nil is this one.
func (e *Env) machineFor(d *Session, on string) (*core.Machine, error) {
	if on == "" && !d.remote() {
		return nil, nil
	}
	ctx, cancel := e.ctx()
	defer cancel()
	if on == "" {
		m, err := e.machineByID(ctx, d.MachineID)
		if err != nil {
			return nil, Die("task: %s belongs to machine %s, which %v — nothing changed", d.Name, d.Machine, err)
		}
		return &m, nil
	}
	ms, err := e.Core.Machines(ctx)
	if err != nil {
		return nil, Die("task: cannot ask for the machines: %v — nothing changed", err)
	}
	var names []string
	for _, m := range ms {
		if m.Name != on {
			names = append(names, m.Name)
			continue
		}
		if err := answers(m); err != nil {
			return nil, Die("task: machine %s %v — nothing changed", on, err)
		}
		if !atLeast(m.Version, machineVersion) {
			return nil, Die("task: machine %s has hc %s, drones there need 0.1.23: hc machine update %s — nothing changed", on, m.Version, on)
		}
		return &m, nil
	}
	return nil, Die("task: no machine %q; this core has: %s (hc machine add adds one) — nothing changed", on, cmp.Or(strings.Join(names, ", "), "none"))
}

// placeTask settles where the task for drone name goes: nil is this machine, where nothing of this
// applies.
func (e *Env) placeTask(name string, o *TaskOptions) (*core.Machine, error) {
	d, err := e.drone(name)
	if err != nil {
		return nil, Die("task: cannot read the meta of %s: %v", name, err)
	}
	if o.On == "" && !d.remote() {
		return nil, nil
	}
	m, err := e.machineFor(d, o.On)
	if err != nil {
		return nil, err
	}
	if err := e.stays(d, m); err != nil {
		return nil, err
	}
	if o.Engine != EngineClaude {
		return nil, Die("task: a drone on another machine runs on Claude Code only, not on %s (--engine claude) — nothing changed", o.Engine)
	}
	if d.remote() {
		o.Cwd = cmp.Or(o.Cwd, d.Cwd)
	}
	if !filepath.IsAbs(o.Cwd) {
		return nil, Die("task: --on %s needs --cwd with the drone's directory there, a full path — nothing changed", m.Name)
	}
	return m, nil
}

// stays refuses a task on m (nil: here) for drone d of another machine, alive or not: its mail may
// still be there, and nobody would fetch it. It also refuses one while d's start is unanswered.
func (e *Env) stays(d *Session, m *core.Machine) error {
	id := ""
	if m != nil {
		id = m.ID
	}
	switch {
	case d == nil:
	case d.MachineID != id:
		return Die("task: drone %s belongs to %s and stays there; on another machine it is a new drone, with a new name — nothing changed", d.Name, cmp.Or(d.Machine, "this machine"))
	case d.starting(e.Now()):
		return Die("task: the start of drone %s on %s has not been answered yet — nothing changed. A letter tells if it never started", d.Name, d.Machine)
	}
	return nil
}

// endShell ends the plain shell a dead drone on another machine left behind.
func (e *Env) endShell(t core.Terminal) error {
	ctx, cancel := e.ctx()
	defer cancel()
	if _, err := e.Core.Kill(ctx, t.Address); err != nil {
		return Die("task: cannot end %s, the shell the dead drone left: %v — nothing changed", t.Address, err)
	}
	return nil
}

// atLeast compares a dotted version; one that cannot be read is let through.
func atLeast(version string, want []int) bool {
	version, _, _ = strings.Cut(version, "-")
	for i, p := range strings.Split(version, ".") {
		n, err := strconv.Atoi(p)
		if err != nil || i == len(want) || n > want[i] {
			return true
		}
		if n < want[i] {
			return false
		}
	}
	return true
}

// callOutpost runs one request in this core's outpost on m. An outpost without this hc-hive gets it
// first, when deliver is set.
func (e *Env) callOutpost(ctx context.Context, limit time.Duration, m core.Machine, what string, req, ans any, deliver bool) error {
	st, err := e.Core.Status(ctx)
	if err != nil {
		return err
	}
	in, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(in) > core.ExecInputLimit {
		return fmt.Errorf("%d bytes are more than hc passes on to %s", len(in), m.Name)
	}
	bin := `"$HOME"/.hc-hive/from/` + shquote.Quote(st.Core.ID) + "/bin"
	for {
		sum, err := fileSum(e.Exe)
		if err != nil {
			return err
		}
		cctx, cancel := context.WithTimeout(ctx, limit)
		r, err := e.Core.Exec(cctx, m.Name, "exec "+bin+"/hc-hive outpost "+what+" "+sum, in)
		cancel()
		switch {
		case err != nil:
			return err
		case r.TimedOut:
			return fmt.Errorf("no answer within %s", limit)
		case r.Code == nil:
			return errors.New("hc-hive there was killed")
		case *r.Code == 0 && !r.Truncated:
			return json.Unmarshal(r.Stdout, ans)
		// 126 and 127 are the shell's: the program is not there, or not whole.
		case deliver && slices.Contains([]int{126, 127, outpostStale}, *r.Code):
			deliver = false
			if err := e.deliver(ctx, m, bin); err != nil {
				return err
			}
			continue
		}
		return errors.New(cmp.Or(strings.TrimPrefix(strings.TrimSpace(string(r.Stderr)), "hc-hive: "), fmt.Sprintf("hc-hive there exited with %d", *r.Code)))
	}
}

// deliver puts this hc-hive into the outpost, under a running one's feet if need be (a rename).
func (e *Env) deliver(ctx context.Context, m core.Machine, bin string) error {
	ctx, cancel := context.WithTimeout(ctx, deliverLimit)
	defer cancel()
	r, err := e.Core.Exec(ctx, m.Name, "uname -sm", nil)
	if err != nil {
		return err
	}
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	if has := strings.TrimSpace(string(r.Stdout)); has != "Linux "+arch {
		return fmt.Errorf("it is %s, and this hc-hive runs on Linux %s only", cmp.Or(has, "an unknown system"), arch)
	}
	b, err := os.ReadFile(e.Exe)
	if err != nil {
		return err
	}
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write(b)
	w.Close()
	r, err = e.Core.Exec(ctx, m.Name, "mkdir -p "+bin+" && cd "+bin+" && gzip -dc >.new.$$ && chmod 755 .new.$$ && mv -f .new.$$ hc-hive", z.Bytes())
	if err != nil {
		return err
	}
	if r.Code == nil || *r.Code != 0 {
		return fmt.Errorf("cannot put hc-hive there: %s", strings.TrimSpace(string(r.Stderr)))
	}
	return nil
}

// remoteTask is what a task sends to m for drone name.
func (e *Env) remoteTask(name string, running bool, o TaskOptions) *taskRequest {
	r := &taskRequest{Front: e.Front.Label(), Drone: name, Running: running, Options: o}
	if running {
		return r
	}
	// "," is an empty list: without a value the default one would hold there.
	r.Settings = map[string]string{"HIVE_DRONE_DISALLOWED_TOOLS": cmp.Or(strings.Join(engine.DisallowedTools(e.Cfg.Get), ","), ",")}
	if v, ok := e.Cfg.Get("HIVE_DRONE_WARN_TOKENS"); ok {
		r.Settings["HIVE_DRONE_WARN_TOKENS"] = v
	}
	r.Prompt = withSlot("The coordinator is on another machine: of your files it gets letters and report.md, nothing else, and the paths it names may be its own. 'hc ls' shows this machine only, and so does the gate.", e.slot(hiveplugin.SlotSystemPrompt, name))
	return r
}

// checkRemote asks machine m whether drone name can start there, or only where it lives when it
// runs. It changes nothing but the outpost's hc-hive.
func (e *Env) checkRemote(m *core.Machine, name string, running bool, o *TaskOptions) (*checkAnswer, error) {
	if !running {
		ctx, cancel := e.ctx()
		t, err := e.Core.Get(ctx, m.Name+"/"+name)
		cancel()
		if err != nil && !core.NotFound(err) {
			return nil, Die("task: cannot tell whether %s runs on %s: %v — nothing changed", name, m.Name, err)
		}
		// Ours, if live, is the shell a dead one left; anybody else's may be a drone of that machine.
		if d, _ := e.drone(name); err == nil && t.Live() && (!d.remote() || t.Address != d.Terminal) {
			return nil, Die("task: %s has a terminal %s already (%s) — nothing changed", m.Name, name, t.Address)
		}
		o.Model = cmp.Or(o.Model, e.Cfg.String("HIVE_MODEL", "opus"))
	}
	var a checkAnswer
	if err := e.callOutpost(context.Background(), checkLimit, *m, "check", e.remoteTask(name, running, *o), &a, true); err != nil {
		return nil, Die("task: %s: %v — nothing changed", m.Name, err)
	}
	for _, l := range strings.Split(strings.TrimSpace(a.Notes), "\n") {
		if l != "" {
			fmt.Fprintf(e.Out, "%s: %s\n", m.Name, l)
		}
	}
	if !running && m.KeepsRunning != nil && !*m.KeepsRunning {
		a.Warnings = append(a.Warnings, "its programs end when "+cmp.Or(m.LingerUser, "its user")+" logs out there; loginctl enable-linger on that machine keeps them")
	}
	for _, w := range a.Warnings {
		fmt.Fprintf(e.Err, "task: warning — %s: %s\n", m.Name, w)
	}
	return &a, nil
}

// prepareRemote installs drone name's brief on m, and what a start needs.
func (e *Env) prepareRemote(m *core.Machine, name string, running bool, o TaskOptions, text []byte) (*prepareAnswer, error) {
	r := e.remoteTask(name, running, o)
	r.Brief = text
	var a prepareAnswer
	if err := e.callOutpost(context.Background(), prepareLimit, *m, "prepare", r, &a, true); err != nil {
		return nil, Die("task: %s: %v", m.Name, err)
	}
	return &a, nil
}

// startRemote runs prepared drone name on m, a child of the coordinator here. The record is written
// first, still without a terminal: whatever happens to this command, the drone's letters find their
// drone, and followMachines its terminal. Only a start that was refused for certain takes the record
// back. Of the machine's answer only the command, its environment and the session id are used.
func (e *Env) startRemote(m *core.Machine, coord *Session, name, account string, o TaskOptions, text []byte, a *prepareAnswer) (s *Session, refused bool, err error) {
	if !sessionID.MatchString(a.SessionID) {
		return nil, true, Die("task: %s answered with no session id — nothing started", m.Name)
	}
	s = &Session{Name: name, Role: RoleDrone, CoreID: coord.CoreID, Machine: m.Name, MachineID: m.ID,
		SessionID: a.SessionID, Cwd: o.Cwd, Account: account, Started: e.Now().Format(time.RFC3339), Task: brief.Title(text)}
	old, err := e.drone(name)
	if err != nil {
		return nil, true, Die("task: cannot read the meta of %s: %v — nothing started", name, err)
	}
	if old != nil {
		s.Extra = old.Extra
	}
	os.Remove(e.stampPath(name))
	if err := e.agentNamed(name).write(s); err != nil {
		return nil, true, Die("task: cannot record drone %s: %v — nothing started", name, err)
	}
	ctx, cancel := e.ctx()
	t, err := e.Core.Start(ctx, core.Run{
		Argv: a.Argv, Cwd: s.Cwd, Env: a.Env, Labels: e.droneLabels(name, map[string]string{LabelSession: s.SessionID}), Name: name,
		On: m.Name, Caller: coord.Terminal,
		OutliveParent: true, NoNotify: true, Keep: true,
	})
	cancel()
	if err != nil {
		if k := core.Kind(err); k != "" && k != "unavailable" || errors.Is(err, core.ErrNoCore) {
			if old != nil {
				e.agentNamed(name).write(old)
			} else {
				os.Remove(e.metaPath(name))
			}
			return nil, true, Die("task: %s: %v", m.Name, err)
		}
		found := false
		if t, found = e.lookForStart(s); !found {
			return s, false, Die("task: the answer to the start of %s on %s was lost (%v). If it did start, it is found once the machine answers; if not, a letter says so", name, m.Name, err)
		}
	}
	s.Terminal = t.Address
	if err := e.agentNamed(name).write(s); err != nil {
		return s, false, Die("task: cannot record drone %s: %v", name, err)
	}
	return s, false, nil
}

// sessionID is a session id as newSessionID makes them.
var sessionID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// starting reports whether the start of drone s has not been answered, and may still be.
func (s *Session) starting(now time.Time) bool {
	if !s.remote() || s.Terminal != "" {
		return false
	}
	began, err := time.Parse(time.RFC3339, s.Started)
	return err == nil && now.Sub(began) <= startLimit
}

// lookForStart finds the terminal of drone s by its session after the answer to its start was lost.
func (e *Env) lookForStart(s *Session) (core.Terminal, bool) {
	for until, seen := time.Now().Add(adoptLimit), 0; time.Now().Before(until) && seen < 5; time.Sleep(time.Second) {
		ctx, cancel := e.ctx()
		m, err := e.machineByID(ctx, s.MachineID)
		if err == nil {
			var t core.Terminal
			var found bool
			if t, found, err = e.startedAs(ctx, m, s); found {
				cancel()
				return t, true
			}
		}
		cancel()
		// The start may still be on its way when the line is just back.
		if seen++; err != nil {
			seen = 0
		}
	}
	return core.Terminal{}, false
}

// startedAs is the terminal on m that runs drone s's session, or ran it: a drone may be done before
// anybody here knew its terminal.
func (e *Env) startedAs(ctx context.Context, m core.Machine, s *Session) (core.Terminal, bool, error) {
	ts, err := e.Core.List(ctx, map[string]string{LabelSession: s.SessionID, LabelDrone: s.Name}, true)
	for _, t := range ts {
		if strings.HasPrefix(t.Address, m.Name+"/") {
			return t, true, nil
		}
	}
	return core.Terminal{}, false, err
}

// followMachines brings the records of drones on other machines up to date: the address of one whose
// machine was renamed, the terminal of one whose start was never answered.
func (e *Env) followMachines(ctx context.Context) {
	var ms []core.Machine
	for _, name := range e.droneNames() {
		d, _ := e.drone(name)
		if !d.remote() {
			continue
		}
		if ms == nil {
			var err error
			if ms, err = e.Core.Machines(ctx); err != nil || len(ms) == 0 {
				return
			}
		}
		i := slices.IndexFunc(ms, func(m core.Machine) bool { return m.ID == d.MachineID })
		if i < 0 {
			continue
		}
		was := *d
		if m := ms[i]; d.Machine != m.Name {
			d.Machine = m.Name
			if _, id, ok := strings.Cut(d.Terminal, "/"); ok {
				d.Terminal = m.Name + "/" + id
			}
		}
		if d.Terminal == "" && ms[i].Connected() {
			t, found, err := e.startedAs(ctx, ms[i], d)
			switch {
			case found:
				d.Terminal = t.Address
			case err == nil && !d.starting(e.Now()) && e.ended(name) != d.SessionID && e.lastMail(d):
				if now, _ := e.drone(name); now == nil || now.SessionID != d.SessionID || now.Terminal != "" {
					continue // found or given a new task meanwhile
				}
				e.markEnded(name, d.SessionID)
				if !reported(e.Front.DroneDir(name)) {
					e.died(name, "the line to "+d.Machine+" broke at its start, and it is not there: it never started, or is gone again", "Start it again: hc-hive task "+name+" <brief>")
				}
			}
		}
		if d.Machine == was.Machine && d.Terminal == was.Terminal {
			continue
		}
		if e.replace(name, &was, d) && was.Terminal != "" && e.ended(name) == was.Terminal {
			e.markEnded(name, d.Terminal)
		}
	}
}

// replace writes d over drone name's record if that is still was's start.
func (e *Env) replace(name string, was, d *Session) bool {
	unlock, err := e.agentNamed(name).lock()
	if err != nil {
		return false
	}
	defer unlock()
	now, err := readSession(e.metaPath(name))
	if err != nil || now.SessionID != was.SessionID || now.Terminal != was.Terminal || now.MachineID != was.MachineID {
		return false
	}
	now.Machine, now.Terminal = d.Machine, d.Terminal
	return writeSession(e.metaPath(name), now) == nil
}

// remoteLost is the letter about a drone on another machine whose agent died alone: its terminal is a
// plain shell there.
func (e *Env) remoteLost(name string, d *Session, t core.Terminal) {
	note := "It has no report for its brief."
	if reported(e.Front.DroneDir(name)) {
		note = "It reported before, nothing is lost."
	}
	e.tellCoord(name, KindDied, "died: its "+titleOf(d)+" died alone on "+d.Machine+" (killed by a signal, the OOM killer?)",
		note+" Its terminal "+t.Address+" is a plain shell now. A drone on another machine is not revived; hc-hive task "+name+" <brief> starts it afresh there.")
}

// dronesOn are the front's drones on the machine with this id.
func (e *Env) dronesOn(id string) map[string]*Session {
	out := map[string]*Session{}
	for _, name := range e.droneNames() {
		if d, _ := e.drone(name); d.remote() && d.MachineID == id {
			out[name] = d
		}
	}
	return out
}

// activeOn are the names of those whose end has not been seen, sorted.
func (e *Env) activeOn(id string) []string {
	ds := e.dronesOn(id)
	maps.DeleteFunc(ds, func(name string, d *Session) bool { return e.ended(name) == cmp.Or(d.Terminal, d.SessionID) })
	return slices.Sorted(maps.Keys(ds))
}

// stampPath holds the stamp of the last report taken from a drone on another machine.
func (e *Env) stampPath(name string) string {
	return filepath.Join(e.Front.DroneDir(name), ".report-stamp")
}

// MachineNames are the machines of the drones there are, for a Tab: the core is not asked.
func (e *Env) MachineNames() []string {
	var out []string
	for _, name := range e.droneNames() {
		if d, _ := e.drone(name); d.remote() {
			out = append(out, d.Machine)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// hcName is what hc calls drone name's terminal.
func (e *Env) hcName(name string) string {
	if d, _ := e.drone(name); d != nil {
		return d.hcName()
	}
	return name
}
