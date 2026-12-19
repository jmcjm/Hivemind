package cli

import (
	"os"
	"path/filepath"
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
