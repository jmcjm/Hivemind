package gate

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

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
