package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A kill whose close request herdr refused leaves the drone as it was: the agent may still be
// running, and its directory and temp files are its working state.
func TestKillThatCannotCloseRemovesNothing(t *testing.T) {
	d := swarm(t)
	tmp := filepath.Join(d, "tmp", "beta.Xy12Zz")
	os.MkdirAll(tmp, 0o700)
	os.WriteFile(filepath.Join(d, "drones/beta/meta.json"), []byte(`{"name": "beta", "pane_id": "w1:p5", "tmp": "`+tmp+`"}`), 0o644)
	t.Setenv("FAKE_CLOSE_FAIL", "1")
	code, out, errs := run(t, "kill", "beta", "--purge")
	if code == 0 {
		t.Errorf("kill reported success although the close failed:\n%s%s", out, errs)
	}
	for _, p := range []string{filepath.Join(d, "drones/beta/meta.json"), tmp} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s removed although the drone may still run:\n%s%s", p, out, errs)
		}
	}
}

// A purge that cannot remove the drone's directory says so: the coordinator must not read a
// drone half left on disk as gone.
func TestKillPurgeThatCannotRemoveFails(t *testing.T) {
	d := swarm(t)
	stuck := filepath.Join(d, "drones/beta/stuck")
	os.MkdirAll(stuck, 0o755)
	os.WriteFile(filepath.Join(stuck, "file"), nil, 0o644)
	os.Chmod(stuck, 0o555)
	t.Cleanup(func() { os.Chmod(stuck, 0o755) })
	code, out, errs := run(t, "kill", "beta", "--purge")
	if code == 0 || strings.Contains(out, "removed along with mailbox") {
		t.Errorf("kill --purge reported success although %s stayed:\n%s%s", stuck, out, errs)
	}
}
