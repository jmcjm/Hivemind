package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What a start would refuse is refused while the drone still runs: revive closes it only once the
// relaunch is sure to be accepted.
func TestReviveChecksTheLaunchBeforeClosing(t *testing.T) {
	d := swarm(t)
	fakeCodex(t, true)
	cwd := t.TempDir()
	if code, out, errs := run(t, "spawn", "kappa", "--engine", "codex", "--cwd", cwd); code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	closes := func() int { return len(callsOf(t, "tab", "close")) + len(callsOf(t, "workspace", "close")) }
	before := closes()
	os.WriteFile(filepath.Join(d, "hive.conf"), []byte("HIVE_DRONE_DISALLOWED_TOOLS=Agent\n"), 0o644)
	code, _, errs := run(t, "revive", "kappa")
	if code != 1 || !strings.Contains(errs, "codex cannot take 'Agent' away — codex drones honour only PushNotification — nothing closed") {
		t.Errorf("revive with a tool codex cannot drop: exit %d %s", code, errs)
	}
	os.Remove(filepath.Join(d, "hive.conf"))
	os.RemoveAll(cwd)
	code, _, errs = run(t, "revive", "kappa")
	if code != 1 || !strings.Contains(errs, "cwd does not exist: "+cwd+" — nothing closed") {
		t.Errorf("revive without its cwd: exit %d %s", code, errs)
	}
	if closes() != before {
		t.Errorf("a revive refused at launch closed the drone")
	}
}

// A spawn that fails leaves nothing behind: no drone directory, no temp directory, no profile the
// engine staged for it.
func TestFailedSpawnLeavesNothing(t *testing.T) {
	d := swarm(t)
	fakeCodex(t, true)
	t.Setenv("FAKE_AGENT_START_FAIL", "1")
	if code, _, errs := run(t, "spawn", "kappa", "--engine", "codex", "--cwd", t.TempDir()); code != 1 {
		t.Fatalf("spawn: exit %d %s", code, errs)
	}
	left, _ := filepath.Glob(filepath.Join(d, "tmp/kappa.*"))
	if _, err := os.Stat(filepath.Join(d, "drones/kappa")); err == nil {
		left = append(left, "drones/kappa")
	}
	if p := filepath.Join(os.Getenv("HOME"), ".codex/hive-kappa.config.toml"); fileThere(p) {
		left = append(left, p)
	}
	if len(left) > 0 {
		t.Errorf("a failed spawn left %q", left)
	}
}

func fileThere(p string) bool { _, err := os.Stat(p); return err == nil }

// The working directory is recorded absolute: revive resolves it wherever it runs.
func TestSpawnRecordsAnAbsoluteCwd(t *testing.T) {
	d := swarm(t)
	os.Remove(filepath.Join(d, "accounts.conf"))
	parent := t.TempDir()
	os.MkdirAll(filepath.Join(parent, "repo"), 0o755)
	t.Chdir(parent)
	if code, out, errs := run(t, "spawn", "delta", "--cwd", "repo"); code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	if got := mustMeta(t, filepath.Join(d, "drones/delta/meta.json")).Get("cwd"); got != filepath.Join(parent, "repo") {
		t.Errorf("recorded cwd %q", got)
	}
}
