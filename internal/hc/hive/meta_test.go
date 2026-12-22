package hive

import (
	"os"
	"path/filepath"
	"testing"
)

// A plugin could write these keys before they were hc-hive's: the drone's record stays readable.
func TestReadSessionWithPluginValues(t *testing.T) {
	p := filepath.Join(t.TempDir(), "meta.json")
	const old = `{"name":"d1","terminal":"t2","settings":"x","briefed":"yes","prompt_id":"P-1","clickup_task":"T"}`
	if err := os.WriteFile(p, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := readSession(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Terminal != "t2" || s.waitsForBrief() || string(s.Extra["clickup_task"]) != `"T"` {
		t.Fatalf("got %+v", s)
	}
	for _, k := range []string{"settings", "briefed", "prompt_id"} {
		if !coreKey(k) {
			t.Errorf("a plugin may write %s", k)
		}
	}
}
