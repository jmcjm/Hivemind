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
