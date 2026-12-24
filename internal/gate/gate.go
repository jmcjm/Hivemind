// Package gate is the machine gate: a small number of exclusive windows (HIVE_GATE_CAPACITY,
// default 2) for anything that eats the whole machine, such as full test gates and browser proofs,
// and the coordinator's queue of who goes next.
//
// gate.log holds one line per act, "<date -Is> <who> ENTER|RELEASE <desc…>", appended in time
// order, so the state of a window is the last record of its who. The log, the queue and the lock
// are the machine's, shared by every front. Entering and changing the queue take .gate-lock
// (flock, 10 s), the same lock file the bash version took with flock(1).
package gate

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// Exit codes of the gate commands. Scripts and drones read them.
const (
	OK       = 0
	Usage    = 2 // no description, no reason, unknown subcommand
	Refused  = 3 // enter at capacity; status when enter would be refused
	LockWait = 5 // the gate lock was not obtained within 10 s
)

// UsageLine is printed for an unknown subcommand.
const UsageLine = "usage: hive gate enter|release|status|queue|force-release [description]"

// LockTimeout is how long enter, release and queue changes wait for .gate-lock.
const LockTimeout = 10 * time.Second

// Gate runs the gate commands of one caller.
type Gate struct {
	Machine paths.Machine
	// Who is the caller as the log names it: the drone, coord, or <front>:coord.
	Who string
	// Capacity is HIVE_GATE_CAPACITY as given, "" for the default 2. A value that is not a
	// whole number never refuses an entry and never reads as full, as in the bash version.
	Capacity string
	Out, Err io.Writer
	// Prog is the program the hints name; "hive" when empty.
	Prog string
	// Locate, when set, finds the gate's files again: they can move while a call waits for the lock.
	Locate func() paths.Machine
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Who names the caller: HIVE_DRONE when set, else coord, or <front>:coord for a named front. Two
// coordinators both logged as plain coord would release each other's windows.
func Who(drone, front string) string {
	switch {
	case drone != "":
		return drone
	case front != "":
		return front + ":coord"
	}
	return "coord"
}

// In reports whether dir holds a gate.
func In(dir string) bool {
	for _, n := range []string{"gate.log", ".gate-lock"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
}

func (g *Gate) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Stamp is date -Is: local time to the second with a numeric zone, 2026-12-19T00:45:37+01:00.
func Stamp(t time.Time) string { return t.Format("2006-01-02T15:04:05-07:00") }

func (g *Gate) capacity() (int, bool) {
	c := g.Capacity
	if c == "" {
		c = "2"
	}
	n, err := strconv.Atoi(strings.TrimSpace(c))
	return n, err == nil
}

// room reports whether enter lets one more window in beside n open ones.
func (g *Gate) room(n int) bool {
	c, ok := g.capacity()
	return !ok || n < c
}

func blank(s string) bool { return strings.TrimFunc(s, unicode.IsSpace) == "" }

func (g *Gate) prog() string {
	if g.Prog == "" {
		return "hive"
	}
	return g.Prog
}

func (g *Gate) lock() (func(), int) {
	for {
		unlock, err := lock.Flock(g.Machine.GateLock, LockTimeout)
		if g.Locate != nil {
			if m := g.Locate(); m.GateLock != g.Machine.GateLock {
				if err == nil {
					unlock()
				}
				g.Machine = m
				continue
			}
		}
		if err != nil {
			fmt.Fprintln(g.Err, "gate: cannot take the gate lock (10 s) — try again.")
			return nil, LockWait
		}
		return unlock, OK
	}
}

func (g *Gate) append(who, kind, desc string) error { return g.write(g.line(who, kind, desc)) }

// line is one act: a line break in a description would forge a record of its own.
func (g *Gate) line(who, kind, desc string) string {
	return fmt.Sprintf("%s %s %s %s\n", Stamp(g.now()), oneLine(who), kind, oneLine(desc))
}

func (g *Gate) write(lines string) error {
	f, err := os.OpenFile(g.Machine.GateLog, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o666)
	if err != nil {
		return err
	}
	_, err = f.WriteString(lines)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// oneLine is s with its line breaks turned into blanks.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' {
			return ' '
		}
		return r
	}, s)
}

// Enter records an ENTER for the caller, refused without a description and at capacity.
func (g *Gate) Enter(desc string) int {
	if blank(desc) {
		fmt.Fprintln(g.Err, "gate: ENTER WITHOUT A DESCRIPTION — not recording.")
		fmt.Fprintln(g.Err, "      Whoever enters deliberately says WHAT FOR and HOW LONG: "+g.prog()+" gate enter '<desc, ~N min>'")
		fmt.Fprintln(g.Err, "      If you did not invoke this on purpose: check for BACKTICKS in echo messages.")
		return Usage
	}
	unlock, rc := g.lock()
	if rc != OK {
		return rc
	}
	defer unlock()
	open, err := openWindows(g.Machine.GateLog)
	if err != nil {
		fmt.Fprintf(g.Err, "gate: REFUSED — cannot read the gate log, so the open windows are unknown: %v\n", err)
		return Refused
	}
	if c, ok := g.capacity(); ok {
		if !g.room(len(open)) {
			fmt.Fprintf(g.Err, "gate: REFUSED — %d open window(s) at capacity %d:\n", len(open), c)
			for _, l := range open {
				fmt.Fprintln(g.Err, "  "+l)
			}
			fmt.Fprintln(g.Err, "      You do not enter. Wait for a NAMED release or write to the coordinator.")
			fmt.Fprintln(g.Err, "      If a window is DEAD (its drone is gone): "+g.prog()+" gate force-release <drone> '<reason>'")
			return Refused
		}
		if len(open) >= 1 {
			fmt.Fprintf(g.Out, "gate: entering as window %d of %d — already open:\n", len(open)+1, c)
			for _, l := range open {
				fmt.Fprintln(g.Out, "  "+l)
			}
		}
	}
	if err := g.append(g.Who, "ENTER", desc); err != nil {
		fmt.Fprintf(g.Err, "gate: cannot write %s: %v\n", g.Machine.GateLog, err)
		return 1
	}
	fmt.Fprintf(g.Out, "gate: %s ENTER %s\n", g.Who, desc)
	return OK
}

// Release records a RELEASE of the caller's own window.
func (g *Gate) Release(desc string) int {
	unlock, rc := g.lock()
	if rc != OK {
		return rc
	}
	defer unlock()
	if err := g.append(g.Who, "RELEASE", desc); err != nil {
		fmt.Fprintf(g.Err, "gate: cannot write %s: %v\n", g.Machine.GateLog, err)
		return 1
	}
	fmt.Fprintf(g.Out, "gate: %s RELEASE %s\n", g.Who, desc)
	return OK
}

// Rename passes the open window of old, and its places in the queue, on to name.
func (g *Gate) Rename(old, name string) error {
	unlock, rc := g.lock()
	if rc != OK {
		return errors.New("the gate is locked")
	}
	defer unlock()
	recs, err := records(g.Machine.GateLog)
	if err != nil {
		return err
	}
	var last record
	for _, r := range recs {
		if r.who == old {
			last = r
		}
	}
	queue, err := os.ReadFile(g.Machine.GateQueue)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	lines := strings.Split(string(queue), "\n")
	for i, l := range lines {
		if l == old {
			lines[i] = name
		}
	}
	next := strings.Join(lines, "\n")
	if next != string(queue) {
		if err := g.rewriteQueue(next); err != nil {
			return err
		}
	}
	if last.kind != "ENTER" {
		return nil
	}
	_, desc, _ := strings.Cut(last.line, " ENTER ")
	// Both lines in one write: with the first alone the window would be open twice.
	err = g.write(g.line(name, "ENTER", desc) + g.line(old, "RELEASE", "renamed to "+name))
	if err != nil && next != string(queue) {
		err = errors.Join(err, g.rewriteQueue(string(queue)))
	}
	return err
}

// rewriteQueue puts text in the queue's file with the time it has: who had a window since goes by it.
func (g *Gate) rewriteQueue(text string) error {
	fi, err := os.Stat(g.Machine.GateQueue)
	if err != nil {
		return err
	}
	if err := tmpfile.Write(g.Machine.GateQueue, ".gate.queue.", []byte(text), 0o644); err != nil {
		return err
	}
	os.Chtimes(g.Machine.GateQueue, fi.ModTime(), fi.ModTime())
	return nil
}

// ForceRelease closes another's window, the only way out of a window a dead drone left open. A
// reason is required: closing someone else's window without one is ignoring the gate.
func (g *Gate) ForceRelease(victim, reason string) int {
	if blank(reason) {
		fmt.Fprintln(g.Err, "gate: force-release WITHOUT A REASON — not recording.")
		return Usage
	}
	unlock, rc := g.lock()
	if rc != OK {
		return rc
	}
	defer unlock()
	if err := g.append(victim, "RELEASE", "RELEASED BY "+g.Who+": "+reason); err != nil {
		fmt.Fprintf(g.Err, "gate: cannot write %s: %v\n", g.Machine.GateLog, err)
		return 1
	}
	fmt.Fprintf(g.Out, "gate: %s CLOSED the window of drone %s — %s\n", g.Who, victim, reason)
	return OK
}

// Status prints the queue and every open window, and says whether enter would let the caller in
// now: 0 when it would, 3 when the gate is full, in collision or its log cannot be read.
func (g *Gate) Status() int {
	q := g.Machine.GateQueue
	if nonEmpty(q) {
		fmt.Fprintln(g.Out, "queue (coordinator's assignment, top first):")
		var b bytes.Buffer
		g.printQueue(&b)
		for _, l := range splitLines(b.String()) {
			fmt.Fprintln(g.Out, "  "+l)
		}
	} else {
		fmt.Fprintln(g.Out, "queue: empty")
	}
	open, err := openWindows(g.Machine.GateLog)
	if err != nil {
		fmt.Fprintf(g.Out, "gate: UNKNOWN — cannot read the gate log: %v\n", err)
		return Refused
	}
	n := len(open)
	c, _ := g.capacity()
	label := g.Capacity
	if label == "" {
		label = "2"
	}
	rc := Refused
	switch {
	case g.room(n):
		rc = OK
		fmt.Fprintf(g.Out, "gate: FREE — you can enter (%d of %s windows open)\n", n, label)
	case n > c:
		fmt.Fprintf(g.Out, "gate: COLLISION — %d open windows over capacity %s:\n", n, label)
	default:
		fmt.Fprintf(g.Out, "gate: FULL (%d of %s windows):\n", n, label)
	}
	for _, l := range open {
		fmt.Fprintln(g.Out, "  "+l)
	}
	return rc
}

// Queue is `gate queue [list|set <names…>|pop|clear]`. Changes take the gate's lock: with several
// fronts their coordinators share the one queue.
func (g *Gate) Queue(args []string) int {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	qf := g.Machine.GateQueue
	switch sub {
	case "set", "pop", "clear":
		unlock, rc := g.lock()
		if rc != OK {
			return rc
		}
		defer unlock()
	}
	switch sub {
	case "set":
		var b strings.Builder
		for _, a := range args {
			for _, n := range strings.Split(a, " ") {
				for _, w := range strings.Split(n, "\n") {
					if w != "" {
						b.WriteString(w + "\n")
					}
				}
			}
		}
		if err := os.WriteFile(qf, []byte(b.String()), 0o666); err != nil {
			fmt.Fprintf(g.Err, "gate: cannot write %s: %v\n", qf, err)
			return 1
		}
		fmt.Fprintln(g.Out, "queue set:")
		g.printQueue(g.Out)
	case "pop":
		if !nonEmpty(qf) {
			fmt.Fprintln(g.Out, "queue empty")
			return OK
		}
		data, err := os.ReadFile(qf)
		if err != nil {
			fmt.Fprintf(g.Err, "gate: cannot read %s: %v\n", qf, err)
			return 1
		}
		head, rest, _ := bytes.Cut(data, []byte("\n"))
		// A private temporary name and a checked rename: the queue changes, or pop says it did not.
		if err := tmpfile.Write(qf, ".gate.queue.", rest, 0o644); err != nil {
			fmt.Fprintf(g.Err, "gate: cannot write %s: %v — nothing popped\n", qf, err)
			return 1
		}
		fmt.Fprintf(g.Out, "popped: %s\n", head)
	case "clear":
		if err := os.WriteFile(qf, nil, 0o666); err != nil {
			fmt.Fprintf(g.Err, "gate: cannot write %s: %v\n", qf, err)
			return 1
		}
		fmt.Fprintln(g.Out, "queue cleared")
	default:
		if nonEmpty(qf) {
			g.printQueue(g.Out)
		} else {
			fmt.Fprintln(g.Out, "queue empty")
		}
	}
	return OK
}

// printQueue numbers the queue and marks who is in a window now, and who already had one since
// the queue was set (a RELEASE after the queue file's mtime): pop is done by a human, and the
// queue must not go on saying "waiting" about someone the log says is done.
func (g *Gate) printQueue(w io.Writer) {
	qf := g.Machine.GateQueue
	since := "0"
	if fi, err := os.Stat(qf); err == nil {
		since = Stamp(fi.ModTime())
	} else {
		since = Stamp(time.Unix(0, 0))
	}
	recs, _ := records(g.Machine.GateLog)
	released := map[string]bool{}
	last := map[string]string{}
	for _, r := range recs {
		if r.kind == "RELEASE" && r.stamp > since {
			released[r.who] = true
		}
		last[r.who] = r.kind
	}
	data, err := os.ReadFile(qf)
	if err != nil {
		return
	}
	i := 0
	for _, n := range splitLines(string(data)) {
		if n == "" {
			continue
		}
		i++
		switch {
		case last[n] == "ENTER":
			fmt.Fprintf(w, "%2d. %s  <- IN THE WINDOW NOW (not waiting)\n", i, n)
		case released[n]:
			fmt.Fprintf(w, "%2d. %s  (ALREADY HAD A WINDOW — pop it: %s gate queue pop)\n", i, n, g.prog())
		default:
			fmt.Fprintf(w, "%2d. %s  (waiting)\n", i, n)
		}
	}
}

type record struct {
	stamp, who, kind string
	line             string
}

// records reads gate.log as awk split it: fields separated by runs of blanks. A log that does
// not exist holds no records; one that cannot be read is an error, never an empty log.
func records(path string) ([]record, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		fs := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' })
		r := record{line: line}
		if len(fs) > 0 {
			r.stamp = fs[0]
		}
		if len(fs) > 1 {
			r.who = fs[1]
		}
		if len(fs) > 2 {
			r.kind = fs[2]
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

// openWindows lists the last record of every who whose last record is an ENTER, sorted.
func openWindows(path string) ([]string, error) {
	recs, err := records(path)
	if err != nil {
		return nil, err
	}
	last := map[string]record{}
	for _, r := range recs {
		last[r.who] = r
	}
	var open []string
	for _, r := range last {
		if r.kind == "ENTER" {
			open = append(open, r.line)
		}
	}
	slices.Sort(open)
	return open, nil
}

func nonEmpty(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Size() > 0
}

func splitLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
