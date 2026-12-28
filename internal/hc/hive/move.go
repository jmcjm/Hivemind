package hive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Move hands drone name to the coordinator of front to.
func (e *Env) Move(name, to string, force bool) error {
	to = paths.Normalize(to)
	dst := e.Machine.Front(to)
	if to != "" && (!paths.ValidFront(to) || !isDir(dst.Dir)) {
		return Die("move: unknown front '%s' — nothing changed. Its coordinator makes it: hc-hive --front %s coord-start", to, to)
	}
	src, ok := e.droneFront(name)
	if !ok || reservedName(name) {
		return Die("move: no drone %s — nothing changed", name)
	}
	if src.Name == dst.Name {
		return Die("move: %s belongs to front %s already — nothing changed", name, dst.Label())
	}
	return e.relocate(relocation{cmd: "move", from: src, to: dst, old: name, name: name, force: force,
		event: hiveplugin.EventDroneMoved, data: map[string]any{"from": src.Label(), "to": dst.Label()},
		subject: "you were moved to front '" + dst.Label() + "'",
		body:    "'coord' is that front's coordinator now."})
}

// busy says what the end of the agent in t would lose, "" for nothing: its turn, a dialog, its background
// work. Claude Code reports its background shells; those of the other engines are looked for among the
// processes. pid is the agent's process, 0 when unknown.
func (e *Env) busy(t core.Terminal, pid int) (string, error) {
	if !agentIn(t) {
		return "", nil // a shell that a dead agent left
	}
	switch state, _ := stuckState(t); state {
	case stuckBackground:
		return "it has background work: " + cut(t.Status.Msg, 160), nil
	case stuckWorking:
		return "it is in the middle of a turn", nil
	case stuckBlocked:
		return "it waits on a dialog", nil
	}
	if !claudeIn(t) {
		if jobs := jobsBelow(pid); len(jobs) > 0 {
			return "it has background work: " + cut(strings.Join(jobs, ", "), 160), nil
		}
	}
	ctx, cancel := e.ctx()
	defer cancel()
	ts, err := e.Core.List(ctx, nil, false)
	if err != nil {
		return "", fmt.Errorf("cannot list the terminals it started: %v", err)
	}
	for _, c := range ts {
		if c.Live() && c.Parent == t.Address {
			return "terminal " + c.Address + ", which it started, still runs", nil
		}
	}
	return "", nil
}

// agentPID is the process of the agent in t, 0 when the core does not say.
func agentPID(t core.Terminal) int {
	switch {
	case t.Foreground != nil && (runsClaude(t.Foreground.Argv) || runsLauncher(t.Foreground.Argv)):
		return t.Foreground.PID
	case t.PID != nil:
		return *t.PID
	}
	return 0
}

// jobsBelow are the command lines, quoted, of the commands that agent pid runs in the background. codex and
// opencode start each command in a process session of its own; the servers beside them are in the agent's.
// codex's own app-server has one too, and goes by its command line: npm's codex is a script, whose process
// has the name of its interpreter.
func jobsBelow(pid int) (out []string) {
	if pid == 0 {
		return nil
	}
	server := func(words []string) bool {
		i := slices.Index(words, "app-server")
		return i >= 0 && i+1 < len(words) && words[i+1] == "--listen"
	}
	parent := map[int]int{}
	var leaders []int
	files, _ := filepath.Glob("/proc/[0-9]*")
	for _, f := range files {
		p, _ := strconv.Atoi(filepath.Base(f))
		comm, ppid := procStat(p)
		parent[p] = ppid
		sid, _, _ := syscall.RawSyscall(syscall.SYS_GETSID, uintptr(p), 0, 0)
		if int(sid) == p && p != pid && !slices.Contains([]string{EngineOpencode, "hc-hive"}, comm) {
			leaders = append(leaders, p)
		}
	}
	for _, p := range leaders {
		for up := parent[p]; up > 1; up = parent[up] {
			if up == pid {
				if words := procWords(p, "cmdline"); words != nil && !server(words) { // nil: a zombie
					out = append(out, "'"+strings.Join(words, " ")+"'")
				}
				break
			}
		}
	}
	slices.Sort(out)
	return out
}

// relocation is a drone that gets another front, or another name (the same, to move it).
type relocation struct {
	cmd           string
	from, to      paths.Front
	old, name     string
	force         bool
	event         string // what the plugins are told, with data
	data          map[string]any
	subject, body string // what the drone is told
}

// relocate carries a drone over: its directory, its unread letters, its gate window and its place in the
// gate's queue. A running drone is ended and goes on in its conversation, in a new terminal: its environment
// has its front and its name, and a running process cannot be given others. What that would cost, a turn or
// background work, needs force. A letter tells the drone what changed.
//
// It is done whole or not at all: every refusal comes before the first change, and a step that fails takes
// back those before it, the end of the terminal included.
func (e *Env) relocate(r relocation) error {
	refuse := func(format string, a ...any) error {
		return Die("%s: %s — nothing changed", r.cmd, fmt.Sprintf(format, a...))
	}
	if e.inOutpost() {
		return refuse("the coordinators are on another machine: do it there")
	}
	src, dst := *e, *e
	src.Front, dst.Front = r.from, r.to
	srcDir, dstDir := r.from.DroneDir(r.old), r.to.DroneDir(r.name)

	unlock, ok, err := lock.TryFlock(filepath.Join(srcDir, ".task.lock"))
	if err != nil {
		return refuse("cannot lock %s: %v", r.old, err)
	}
	if !ok {
		return refuse("a task or revive for drone %s is under way", r.old)
	}
	defer unlock() // the lock goes along with the directory
	d, err := src.drone(r.old)
	if err != nil || d == nil {
		return refuse("cannot read the meta of %s: %v", r.old, err)
	}
	if d.remote() {
		return refuse("%s belongs to machine %s, where its files go by its name and front. Start a new drone from its report", r.old, d.Machine)
	}
	if within(d.Cwd, srcDir) {
		return refuse("%s works in its own directory, %s, which would go away under it", r.old, d.Cwd)
	}
	if _, err := os.Lstat(dstDir); !errors.Is(err, fs.ErrNotExist) {
		return refuse("%s is there already", dstDir)
	}

	ctx, cancel := e.ctx()
	defer cancel()
	st, err := e.Core.Status(ctx)
	if err != nil {
		return refuse("cannot tell whether %s runs: %v", r.old, err)
	}
	var t core.Terminal
	if d.CoreID == st.Core.ID && d.Terminal != "" {
		got, err := e.Core.Get(ctx, d.Terminal)
		if err != nil && !core.NotFound(err) {
			return refuse("cannot tell whether %s runs: %v", r.old, err)
		}
		if err == nil && got.Labels[LabelDrone] == r.old {
			t = got
		}
	}
	live := t.Live()

	// The new record. The command line and the first prompt name files that go along.
	moved := func(s string) string { return strings.ReplaceAll(s, srcDir+"/", dstDir+"/") }
	n := *d
	n.Name, n.Prompt, n.Argv = r.name, moved(d.Prompt), slices.Clone(d.Argv)
	for i := range n.Argv {
		n.Argv[i] = moved(n.Argv[i])
		if i > 0 && n.Argv[i-1] == "--name" && n.Argv[i] == r.old {
			n.Argv[i] = r.name
		}
	}
	if r.name != r.old {
		n.Former = append(slices.DeleteFunc(slices.Clone(d.Former), func(f string) bool { return f == r.name || f == r.old }), r.old)
	}

	var coord *Session
	var eng droneEngine
	var back launch // the drone as it was
	was := *d
	if live {
		if e.inside(ctx, t.Address) {
			return refuse("this command runs in %s's own terminal, which it ends. Run it elsewhere", r.old)
		}
		if agentIn(t) && (t.Status == nil || t.Status.State == "") {
			return refuse("%s has not reported a state yet (just started?)", r.old)
		}
		why, err := e.busy(t, agentPID(t))
		if err != nil {
			return refuse("%v", err)
		}
		if why != "" && !r.force {
			return refuse("%s would be ended and resumed, and %s. Wait for it, or lose that with --force", r.old, why)
		}
		if d.SessionID == "" && !d.waitsForBrief() || len(d.Argv) == 0 {
			return refuse("%s has no recorded session to go on in", r.old)
		}
		if coord, _, err = dst.liveCoord(); err != nil {
			return refuse("front %s: %v", r.to.Label(), err)
		}
		if eng, err = engineNamed(d.Engine); err != nil {
			return refuse("%v", err)
		}
		was.Argv = slices.Clone(d.Argv)
		if back, err = eng.revive(&src, &was, ReviveOptions{stay: true}); err != nil {
			return refuse("%s could not go on in its conversation: %v", r.old, err)
		}
	}

	// From here on every step leaves the way back behind it.
	var undo []func() error
	fail := func(err error) error {
		var errs []error
		for _, u := range slices.Backward(undo) {
			if err := u(); err != nil {
				errs = append(errs, err)
			}
		}
		if len(errs) > 0 {
			return Die("%s: %v. Not all of it could be taken back: %v. Look at %s and %s", r.cmd, err, errors.Join(errs...), srcDir, dstDir)
		}
		return refuse("%v. %s is as it was", err, r.old)
	}
	signal.Ignore(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP) // half of it would leave a drone nobody hears
	defer signal.Reset(os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)

	if live {
		if err := src.end(ctx, r.old, t.Address); err != nil {
			return refuse("cannot end %s's terminal %s: %v", r.old, t.Address, err)
		}
		undo = append(undo, func() error {
			if err := src.startDrone(&was, &Session{Terminal: t.Parent, CoreID: d.CoreID}, back); err != nil {
				return fmt.Errorf("%s was not started again (hc-hive --front %s revive %s): %v", r.old, r.from.Label(), r.old, err)
			}
			return src.agentNamed(r.old).write(&was)
		})
	}
	if err := os.MkdirAll(filepath.Dir(dstDir), 0o777); err != nil {
		return fail(err)
	}
	if err := os.Rename(srcDir, dstDir); err != nil {
		return fail(err)
	}
	undo = append(undo, func() error { return os.Rename(dstDir, srcDir) })
	self := dst.agentNamed(r.name)
	undo = append(undo, func() error { return self.write(d) })
	if err := self.write(&n); err != nil {
		return fail(err)
	}
	for _, f := range []struct{ path, text string }{
		{filepath.Join(dstDir, "brief.md"), moved(string(mustRead(filepath.Join(dstDir, "brief.md"))))},
		{dst.dronePromptPath(r.name), dst.dronePrompt(r.name) + "\n"},
	} {
		fi, err := os.Stat(f.path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fail(err)
		}
		// With the time it has: a report older than the brief is no answer to it.
		put := func(text []byte) error {
			return errors.Join(tmpfile.Write(f.path, filepath.Base(f.path)+".", text, fi.Mode().Perm()), os.Chtimes(f.path, fi.ModTime(), fi.ModTime()))
		}
		before := mustRead(f.path)
		undo = append(undo, func() error { return put(before) })
		if err := put([]byte(f.text)); err != nil {
			return fail(err)
		}
	}
	if r.name != r.old {
		if err := e.Gate().Rename(r.old, r.name); err != nil {
			return fail(err)
		}
		undo = append(undo, func() error { return e.Gate().Rename(r.name, r.old) })
	}
	srcBox, dstBox := r.from.Mailbox(r.old), r.to.Mailbox(r.name)
	letters, err := moveMail(srcBox, dstBox, mail.List(srcBox))
	undo = append(undo, func() error { _, err := moveMail(dstBox, srcBox, letters); return err })
	if err != nil {
		return fail(err)
	}
	where := ""
	if live {
		l, err := eng.revive(&dst, &n, ReviveOptions{stay: true})
		if err != nil {
			return fail(err)
		}
		if err := dst.startDrone(&n, coord, l); err != nil {
			return fail(err)
		}
		where = l.where
		if err := self.write(&n); err != nil {
			undo = append(undo, func() error { _, err := e.Core.Kill(ctx, n.Terminal); return err })
			return fail(err)
		}
	}

	// Done. What is left only tells of it.
	r.data["live"] = live
	dst.emit(r.event, r.name, r.data)
	briefPath, report := filepath.Join(dstDir, "brief.md"), filepath.Join(dstDir, "report.md")
	// Claude Code and codex go on with the instructions their conversation began with.
	body := r.body + " Your files moved with you: the brief is " + briefPath + ", the report goes to " + report +
		". This holds against the front, the name and the paths in your instructions and in this conversation: nobody looks at the old paths. Nothing else changed."
	if _, err := mail.Put(dstBox, mail.Letter{From: "coord", To: r.name, Kind: "msg", Subject: r.subject, Body: body}); err != nil {
		fmt.Fprintf(e.Err, "%s: warning — %s was not told, tell it yourself: %v\n%s\n", r.cmd, r.name, err, body)
	}
	if r.from.Name != r.to.Name {
		runs := "It goes on in its conversation."
		if !live {
			runs = "It does not run: hc-hive revive " + r.name + " brings it back."
		}
		state := "no report yet"
		if regularFile(report) {
			state = "report: " + report
		}
		if _, err := mail.Put(r.to.Mailbox("coord"), mail.Letter{From: "hc-hive", To: "coord", Kind: "msg",
			Subject: "drone " + r.name + " is yours now, moved from front '" + r.from.Label() + "'",
			Body:    runs + "\nbrief: " + briefPath + "\n" + state + "\nWhat it asked or reported before is in the mail of " + r.from.Label() + ":coord."}); err != nil {
			fmt.Fprintf(e.Err, "%s: warning — the coordinator of front %s was not told: %v\n", r.cmd, r.to.Label(), err)
		}
	}
	// A letter on its way when the mailbox moved.
	if _, err := moveMail(srcBox, dstBox, mail.List(srcBox)); err != nil {
		fmt.Fprintf(e.Err, "%s: warning — letters stayed behind in %s: %v\n", r.cmd, srcBox, err)
	}
	dropMailbox(srcBox)
	fmt.Fprintf(e.Out, "%s: %s of front %s is %s of front %s now\n", r.cmd, r.old, r.from.Label(), r.name, r.to.Label())
	if !live {
		fmt.Fprintf(e.Out, "%s: %s does not run. To bring it back: hc-hive --front %s revive %s\n", r.cmd, r.name, r.to.Label(), r.name)
		return nil
	}
	fmt.Fprintf(e.Out, "%s: %s goes on in %s under the coordinator %s (%s)\n", r.cmd, r.name, n.Terminal, coord.Terminal, where)
	dst.emit(hiveplugin.EventDroneSpawned, r.name, map[string]any{"resumed": true, "engine": n.engineName(), "cwd": n.Cwd, "account": n.Account})
	return nil
}

// moveMail moves letters, by their file names in mailbox src, to dst, which may have some already. It
// returns those that it moved.
func moveMail(src, dst string, letters []string) (moved []string, err error) {
	if len(letters) == 0 {
		return nil, nil
	}
	if err := os.MkdirAll(dst, 0o777); err != nil {
		return nil, err
	}
	for _, p := range letters {
		base := filepath.Base(p)
		if err := os.Rename(filepath.Join(src, base), filepath.Join(dst, base)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return moved, err
		}
		moved = append(moved, base)
	}
	return moved, nil
}
