package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jmcjm/Hivemind/internal/paths"
)

// A site's coord-settings.local.json (what the fkwt patch of coord-settings.json did) lies over
// the shipped settings: objects merge, other values replace, new members follow in their order.
func TestCoordSettingsMergesTheLocalFile(t *testing.T) {
	skill, hive := t.TempDir(), t.TempDir()
	m := paths.Machine{Dir: hive}
	shipped := `{
  "autoCompactEnabled": true,
  "env": {"A": "1", "B": "2"},
  "hooks": {"Stop": [{"command": "guard"}], "UserPromptSubmit": [{"command": "remind"}]}
}`
	os.WriteFile(filepath.Join(skill, "coord-settings.json"), []byte(shipped), 0o644)

	got, err := CoordSettings(m, skill, true)
	if err != nil || got != filepath.Join(skill, "coord-settings.json") {
		t.Fatalf("without a local file: %q, %v; want the shipped file", got, err)
	}

	os.WriteFile(filepath.Join(hive, "coord-settings.local.json"), []byte(`{
  "preferredNotifChannel": "notifications_disabled",
  "env": {"B": "two", "GUARD_MSG": "Kontekst ~{k}k"},
  "hooks": {"Stop": [{"command": "site guard"}]}
}`), 0o644)
	got, err = CoordSettings(m, skill, true)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(got)
	want := `{
  "autoCompactEnabled": true,
  "env": {
    "A": "1",
    "B": "two",
    "GUARD_MSG": "Kontekst ~{k}k"
  },
  "hooks": {
    "Stop": [
      {
        "command": "site guard"
      }
    ],
    "UserPromptSubmit": [
      {
        "command": "remind"
      }
    ]
  },
  "preferredNotifChannel": "notifications_disabled"
}
`
	if string(b) != want {
		t.Fatalf("merged settings:\n%s\nwant:\n%s", b, want)
	}
	// The local file may carry secrets in env: the merge is readable by its owner only.
	if fi, _ := os.Stat(got); fi.Mode().Perm() != 0o600 {
		t.Errorf("merged settings are mode %v, want 0600", fi.Mode().Perm())
	}

	os.WriteFile(filepath.Join(hive, "coord-settings.local.json"), []byte(`[1]`), 0o644)
	if _, err := CoordSettings(m, skill, true); err == nil {
		t.Fatal("a local file that is not an object was accepted")
	}
}
