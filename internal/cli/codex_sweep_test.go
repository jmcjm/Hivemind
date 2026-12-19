package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A codex drone whose account logged out sits on codex's sign-in menu, which herdr reports as
// idle: the sweep says what it is instead of calling the drone idle without a report.
func TestCodexSweepSignInMenu(t *testing.T) {
	d := swarm(t)
	t.Setenv("HIVE_DISK_WARN_PCT", "100")
	os.WriteFile(filepath.Join(d, "drones/beta/meta.json"), []byte(`{"name":"beta","pane_id":"w1:p5","engine":"codex","session_id":""}`), 0o644)
	os.WriteFile(filepath.Join(d, "drones/beta/brief.md"), []byte("# Brief: beta\n"), 0o644)
	screens := t.TempDir()
	t.Setenv("FAKE_SCREENS", screens)
	b, err := os.ReadFile("../../tests/go-fixtures/codex/signin.txt")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(screens, "w1:p5"), b, 0o644)
	t.Setenv("FAKE_AGENT_STATUS", "idle")
	run(t, "sweep")
	letter := coordMail(t, d)
	if !strings.Contains(letter, "SWEEP: drone beta is blocked on a dialog") || !strings.Contains(letter, "codex shows its sign-in menu") ||
		strings.Contains(letter, "without a report") {
		t.Errorf("sweep letter:\n%s", letter)
	}
}
