package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Drone names become paths under drones/ and mail/ and addresses of the swarm: each test below is
// a name that used to reach something it does not name.

func TestReservedNames(t *testing.T) {
	d := swarm(t)
	for _, n := range []string{"coord", "all", "lock"} {
		if code, _, errs := run(t, "spawn", n); code != 1 || !strings.Contains(errs, "the swarm's own addresses") {
			t.Errorf("spawn %s: exit %d %s", n, code, errs)
		}
	}
	// A drone that got the name coord before it was reserved: purging it leaves the coordinator's mail.
	os.MkdirAll(filepath.Join(d, "drones/coord"), 0o755)
	os.WriteFile(filepath.Join(d, "drones/coord/meta.json"), []byte(`{"name": "coord", "pane_id": "w1:p7"}`), 0o644)
	letter := filepath.Join(d, "mail/coord/1-beta.json")
	os.MkdirAll(filepath.Dir(letter), 0o755)
	os.WriteFile(letter, []byte(`{"from": "beta"}`), 0o644)
	run(t, "kill", "coord", "--purge")
	if _, err := os.Stat(letter); err != nil {
		t.Errorf("kill coord --purge took the coordinator's mail: %v", err)
	}
	// Renaming or moving such a drone, the way to get rid of the name, leaves the coordinator's
	// mailbox where it is.
	os.MkdirAll(filepath.Join(d, "drones/coord"), 0o755)
	os.WriteFile(filepath.Join(d, "drones/coord/meta.json"), []byte(`{"name": "coord", "pane_id": "w1:p7"}`), 0o644)
	t.Setenv("FAKE_DEAD_PANES", "w1:p7")
	if code, out, errs := run(t, "rename", "coord", "oldcoord"); code != 0 {
		t.Fatalf("rename coord: exit %d\n%s%s", code, out, errs)
	}
	if _, err := os.Stat(letter); err != nil {
		t.Errorf("rename coord took the coordinator's mail: %v", err)
	}
	os.Rename(filepath.Join(d, "drones/oldcoord"), filepath.Join(d, "drones/coord"))
	if code, out, errs := run(t, "move", "coord", "ops"); code != 0 {
		t.Fatalf("move coord: exit %d\n%s%s", code, out, errs)
	}
	if _, err := os.Stat(letter); err != nil {
		t.Errorf("move coord took the coordinator's mail: %v", err)
	}
	t.Setenv("FAKE_DEAD_PANES", "")
	// A drone named lock: its inbox must never unlink the senders' flock.
	os.WriteFile(filepath.Join(d, ".wake-lock"), nil, 0o644)
	t.Setenv("HIVE_DRONE", "lock")
	run(t, "inbox")
	if _, err := os.Stat(filepath.Join(d, ".wake-lock")); err != nil {
		t.Errorf("inbox of drone lock removed .wake-lock: %v", err)
	}
}

func TestRenameAndMoveTakeOnlyADrone(t *testing.T) {
	d := swarm(t)
	os.MkdirAll(filepath.Join(d, "rules"), 0o755)
	if code, _, errs := run(t, "move", "../rules", "web"); code != 1 || !strings.Contains(errs, "unknown drone") {
		t.Errorf("move ../rules web: exit %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(d, "rules")); err != nil {
		t.Errorf("move took the rules directory: %v", err)
	}
	t.Setenv("FAKE_DEAD_PANES", "w2:p5")
	if code, _, errs := run(t, "rename", "../fronts/web/drones/alpha", "gamma"); code != 1 {
		t.Errorf("rename of a path: exit %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(d, "fronts/web/drones/alpha")); err != nil {
		t.Errorf("rename took alpha out of front web: %v", err)
	}
}

// A running drone keeps the name it was started with (HIVE_DRONE, mailbox, report path): renaming
// only its directory would leave its hooks and mail under the old name. A dead one is renamed with
// its mailbox and its brief's paths, and nothing in herdr is touched: its old ids may be another's.
func TestRenameFollowsTheDronesIdentity(t *testing.T) {
	d := swarm(t)
	code, _, errs := run(t, "rename", "beta", "gamma")
	if code != 1 || !strings.Contains(errs, "beta is running") {
		t.Errorf("rename of a running drone: exit %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(d, "drones/beta/meta.json")); err != nil {
		t.Fatalf("a refused rename moved beta: %v", err)
	}
	// An adopted agent is renamed live, but only once herdr took the name: say addresses it by it.
	os.WriteFile(filepath.Join(d, "drones/beta/meta.json"), []byte(`{"name": "beta", "pane_id": "w1:p5", "adopted": true}`), 0o644)
	t.Setenv("FAKE_AGENT_RENAME_FAIL", "1")
	if code, _, errs := run(t, "rename", "beta", "gamma"); code != 1 || !strings.Contains(errs, "herdr refused the name 'gamma'") {
		t.Errorf("rename herdr refused: exit %d %s", code, errs)
	}
	if _, err := os.Stat(filepath.Join(d, "drones/beta")); err != nil {
		t.Fatalf("rename moved beta although herdr refused the name: %v", err)
	}
	t.Setenv("FAKE_AGENT_RENAME_FAIL", "")

	os.WriteFile(filepath.Join(d, "drones/beta/meta.json"), []byte(`{"name": "beta", "pane_id": "w1:p5", "tab_id": "w1:t5"}`), 0o644)
	os.WriteFile(filepath.Join(d, "drones/beta/brief.md"), []byte("report to "+filepath.Join(d, "drones/beta")+"/report.md\n"), 0o644)
	os.MkdirAll(filepath.Join(d, "mail/beta"), 0o755)
	os.WriteFile(filepath.Join(d, "mail/beta/1-coord.json"), []byte(`{"from": "coord"}`), 0o644)
	t.Setenv("FAKE_DEAD_PANES", "w1:p5")
	os.Truncate(os.Getenv("FAKE_HERDR_LOG"), 0)
	if code, out, errs := run(t, "rename", "beta", "gamma"); code != 0 {
		t.Fatalf("rename of a dead drone: exit %d\n%s%s", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(d, "mail/gamma/1-coord.json")); err != nil {
		t.Errorf("the mailbox stayed under the old name: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(d, "drones/gamma/brief.md")); !strings.Contains(string(b), "drones/gamma/report.md") {
		t.Errorf("brief still names the old paths: %s", b)
	}
	if log, _ := os.ReadFile(os.Getenv("FAKE_HERDR_LOG")); strings.Contains(string(log), "rename") {
		t.Errorf("a dead drone's old herdr ids were renamed:\n%s", log)
	}
}

// A drone directory copied from another carries that drone's temp path: killing the copy must not
// take the original's live temp files, nor a plain file that sits where a temp directory would.
func TestKillLeavesATempDirectoryItDoesNotOwnAlone(t *testing.T) {
	d := swarm(t)
	tmp := filepath.Join(d, "tmp/beta.abc123")
	os.MkdirAll(tmp, 0o700)
	os.WriteFile(filepath.Join(tmp, "work"), []byte("live"), 0o644)
	meta := `{"name": "%s", "pane_id": "w1:p%s", "tmp": "` + tmp + `"}`
	os.WriteFile(filepath.Join(d, "drones/beta/meta.json"), []byte(strings.ReplaceAll(strings.Replace(meta, "%s", "beta", 1), "%s", "5")), 0o644)
	os.MkdirAll(filepath.Join(d, "drones/copy"), 0o755)
	os.WriteFile(filepath.Join(d, "drones/copy/meta.json"), []byte(strings.ReplaceAll(strings.Replace(meta, "%s", "copy", 1), "%s", "6")), 0o644)
	if code, out, errs := run(t, "kill", "copy", "--purge"); code != 0 {
		t.Fatalf("kill: exit %d\n%s%s", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(tmp, "work")); err != nil {
		t.Errorf("killing the copy removed beta's temp files: %v", err)
	}
}
