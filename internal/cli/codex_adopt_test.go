package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// adopt takes a codex started outside hive: its thread is the rollout in the account last written
// in the pane's cwd, its model the one its last turn ran on; revive then resumes that thread.
func TestCodexAdopt(t *testing.T) {
	d := swarm(t)
	fakeCodex(t, true)
	home := os.Getenv("HOME")
	cwd := t.TempDir()
	codexRolloutAt(t, filepath.Join(home, ".codex"), cwd)
	t.Setenv("FAKE_PANE_AGENT", "codex")
	t.Setenv("FAKE_PANE_CWD", cwd)

	code, out, errs := run(t, "adopt", "stray", "w4:p2")
	if code != 0 || !strings.Contains(out, "sid="+codexSID) || !strings.Contains(out, "restart with codex's resume") {
		t.Fatalf("adopt: exit %d\n%s%s", code, out, errs)
	}
	m := mustMeta(t, filepath.Join(d, "drones/stray/meta.json"))
	for k, want := range map[string]string{"engine": "codex", "session_id": codexSID, "cwd": cwd, "model": "gpt-6.3-astra", "account": ""} {
		if got := m.Get(k); got != want {
			t.Errorf("meta %s = %q, want %q", k, got, want)
		}
	}

	if code, out, errs := run(t, "revive", "stray"); code != 0 {
		t.Fatalf("revive: exit %d\n%s%s", code, out, errs)
	}
	starts := callsOf(t, "agent", "start", "stray")
	want := append(slices.Clone(yolo), "-p", "hive-stray", "-m", "gpt-6.3-astra", "resume", codexSID)
	if len(starts) != 1 || !slices.Equal(afterDash(starts[0]), want) {
		t.Errorf("revive argv %q, want %q", starts, want)
	}

	// herdr names the pane's thread, and the account given does not hold it: the account is the
	// wrong one. Refused, never replaced by another thread of that account in the same cwd.
	t.Setenv("FAKE_SESSION_ID", "11111111-2222-3333-4444-555555555555")
	code, out, errs = run(t, "adopt", "stray3", "w4:p4")
	if code != 1 || !strings.Contains(errs, "thread 11111111-2222-3333-4444-555555555555 is not in codex account 'default'") {
		t.Errorf("adopt of a thread the account lacks: exit %d\n%s%s", code, out, errs)
	}
	if calls := callsOf(t, "agent", "rename", "w4:p4"); len(calls) != 0 {
		t.Errorf("a refused adopt renamed the agent: %q", calls)
	}
	t.Setenv("FAKE_SESSION_ID", "")

	// A codex account the machine does not have is refused before anything is renamed.
	code, _, errs = run(t, "adopt", "stray2", "w4:p3", "--account", "nosuch")
	if code != 1 || !strings.Contains(errs, "codex account 'nosuch': no directory") {
		t.Errorf("adopt on a missing account: exit %d %s", code, errs)
	}
	if calls := callsOf(t, "agent", "rename", "w4:p3"); len(calls) != 0 {
		t.Errorf("a refused adopt renamed the agent: %q", calls)
	}
}
