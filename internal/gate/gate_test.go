package gate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/paths"
)

// pop reports success only when the queue lost its head: a queue it could not rewrite still holds
// the entry, and pop says so.
func TestQueuePopThatCannotWriteFails(t *testing.T) {
	dir := t.TempDir()
	m := paths.Machine{Dir: dir, GateQueue: filepath.Join(dir, "gate.queue"), GateLock: filepath.Join(t.TempDir(), ".gate-lock")}
	os.WriteFile(m.GateQueue, []byte("alpha\nbeta\n"), 0o644)
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	if f, err := os.Create(filepath.Join(dir, "probe")); err == nil {
		f.Close()
		t.Skip("running with permissions that write a read-only directory")
	}
	var out, errb bytes.Buffer
	g := &Gate{Machine: m, Who: "coord", Out: &out, Err: &errb}
	if rc := g.Queue([]string{"pop"}); rc == 0 {
		t.Errorf("pop succeeded without rewriting the queue: %s%s", out.String(), errb.String())
	}
	if got, _ := os.ReadFile(m.GateQueue); string(got) != "alpha\nbeta\n" {
		t.Errorf("queue = %q", got)
	}
}

func gateAt(t *testing.T) paths.Machine {
	dir := t.TempDir()
	return paths.Machine{Dir: dir, GateLog: filepath.Join(dir, "gate.log"), GateQueue: filepath.Join(dir, "gate.queue"),
		GateLock: filepath.Join(dir, ".gate-lock")}
}

// A line break in a description cannot forge a RELEASE: the window stays open and counts.
func TestMultiLineDescriptionKeepsTheWindowOpen(t *testing.T) {
	m := gateAt(t)
	var out, errb bytes.Buffer
	alpha := &Gate{Machine: m, Who: "alpha", Capacity: "1", Out: &out, Err: &errb}
	if rc := alpha.Enter("build\nx alpha RELEASE"); rc != OK {
		t.Fatalf("alpha enter: %d %s", rc, errb.String())
	}
	beta := &Gate{Machine: m, Who: "beta", Capacity: "1", Out: &out, Err: &errb}
	if rc := beta.Enter("tests, ~5 min"); rc != Refused {
		t.Errorf("beta entered past capacity 1 (rc %d):\n%s", rc, out.String())
	}
}

// A gate log that cannot be read is not an empty one: nobody enters on it.
func TestUnreadableLogRefusesEntry(t *testing.T) {
	m := gateAt(t)
	os.WriteFile(m.GateLog, []byte("2026-12-19T10:00:00+01:00 alpha ENTER build\n"), 0o644)
	os.Chmod(m.GateLog, 0)
	defer os.Chmod(m.GateLog, 0o644)
	if f, err := os.Open(m.GateLog); err == nil {
		f.Close()
		t.Skip("running with permissions that read an unreadable file")
	}
	var out, errb bytes.Buffer
	g := &Gate{Machine: m, Who: "beta", Capacity: "1", Out: &out, Err: &errb}
	if rc := g.Enter("tests, ~5 min"); rc != Refused {
		t.Errorf("entered on a log it could not read (rc %d): %s%s", rc, out.String(), errb.String())
	}
	if rc := g.Status(); rc != Refused {
		t.Errorf("status on a log it could not read: rc %d: %s", rc, out.String())
	}
}

// The gate's day, act by act: who gets in, what each act answers and with which exit code.
func TestVerdictsAndExitCodes(t *testing.T) {
	m := gateAt(t)
	clock := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, who, capacity string
		act                 func(g *Gate) int
		rc                  int
		says                string // on either output
	}{
		{"empty", "coord", "", (*Gate).Status, OK, "gate: FREE — you can enter (0 of 2 windows open)"},
		{"no description", "a", "", func(g *Gate) int { return g.Enter("   ") }, Usage, "ENTER WITHOUT A DESCRIPTION"},
		{"the first window", "a", "", func(g *Gate) int { return g.Enter("--full suite, ~5 min") }, OK, "gate: a ENTER --full suite, ~5 min"},
		{"the second", "b", "", func(g *Gate) int { return g.Enter("second") }, OK, "gate: entering as window 2 of 2 — already open:"},
		{"full", "coord", "", (*Gate).Status, Refused, "gate: FULL (2 of 2 windows):"},
		{"the third is refused", "c", "", func(g *Gate) int { return g.Enter("third") }, Refused, "gate: REFUSED — 2 open window(s) at capacity 2:"},
		{"over a lowered capacity", "coord", "1", (*Gate).Status, Refused, "gate: COLLISION — 2 open windows over capacity 1:"},
		{"the queue", "coord", "", func(g *Gate) int { return g.Queue([]string{"set", "c", "a"}) }, OK, " 2. a  <- IN THE WINDOW NOW (not waiting)"},
		{"a releases", "a", "", func(g *Gate) int { return g.Release("done") }, OK, "gate: a RELEASE done"},
		{"and has had its window", "coord", "", func(g *Gate) int { return g.Queue(nil) }, OK, " 2. a  (ALREADY HAD A WINDOW"},
		{"another's window needs a reason", "coord", "", func(g *Gate) int { return g.ForceRelease("b", " ") }, Usage, "WITHOUT A REASON"},
		{"with one it closes", "coord", "", func(g *Gate) int { return g.ForceRelease("b", "it is gone") }, OK, "gate: coord CLOSED the window of drone b — it is gone"},
		{"free again", "coord", "", (*Gate).Status, OK, "gate: FREE — you can enter (0 of 2 windows open)"},
		{"pop", "coord", "", func(g *Gate) int { return g.Queue([]string{"pop"}) }, OK, "popped: c"},
		{"pop again", "coord", "", func(g *Gate) int { return g.Queue([]string{"pop"}) }, OK, "popped: a"},
		{"nobody waits", "coord", "", func(g *Gate) int { return g.Queue(nil) }, OK, "queue empty"},
	} {
		clock = clock.Add(time.Minute)
		os.Chtimes(m.GateQueue, clock.Add(-2*time.Minute), clock.Add(-2*time.Minute)) // set before the releases that follow
		var out bytes.Buffer
		g := &Gate{Machine: m, Who: c.who, Capacity: c.capacity, Out: &out, Err: &out, Now: func() time.Time { return clock.Local() }}
		if rc := c.act(g); rc != c.rc || !strings.Contains(out.String(), c.says) {
			t.Errorf("%s: rc %d, want %d with %q; it said:\n%s", c.name, rc, c.rc, c.says, out.String())
		}
	}
}

// A call that waited for the lock of a gate which moved meanwhile goes on in the new place.
func TestAMovedGate(t *testing.T) {
	old, now := gateAt(t), gateAt(t)
	os.RemoveAll(old.Dir) // as hc-hive's takeover leaves it
	var out bytes.Buffer
	g := &Gate{Machine: old, Who: "a", Out: &out, Err: &out, Locate: func() paths.Machine { return now }}
	if rc := g.Enter("build"); rc != OK {
		t.Fatalf("rc %d: %s", rc, out.String())
	}
	if b, _ := os.ReadFile(now.GateLog); !strings.Contains(string(b), " a ENTER build") {
		t.Errorf("the new log: %q", b)
	}
}

// A rename that cannot write the log leaves the queue as it was, too.
func TestAFailedRenameChangesNothing(t *testing.T) {
	m := gateAt(t)
	const log, queue = "2026-12-19T10:00:00+01:00 d1 ENTER build\n", "d0\nd1\n"
	os.WriteFile(m.GateLog, []byte(log), 0o444)
	os.WriteFile(m.GateQueue, []byte(queue), 0o644)
	if f, err := os.OpenFile(m.GateLog, os.O_WRONLY, 0); err == nil {
		f.Close()
		t.Skip("running with permissions that write a read-only file")
	}
	var out bytes.Buffer
	if err := (&Gate{Machine: m, Out: &out, Err: &out}).Rename("d1", "d2"); err == nil {
		t.Error("no error")
	}
	if b, _ := os.ReadFile(m.GateQueue); string(b) != queue {
		t.Errorf("queue = %q", b)
	}
}
