package accounts

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A Claude Code that saves its config at the moment a folder is trusted: under the lock it writes back
// what it read before. Neither loses the other's change.
func TestEnsureTrustedBesideClaudeCode(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, ".claude.json")
	write := func(s string) {
		if err := os.WriteFile(cfg, []byte(s), 0o600); err != nil {
			t.Error(err)
		}
	}
	write(`{"projects": {}}`)
	if err := os.Mkdir(cfg+".lock", 0o777); err != nil {
		t.Fatal(err)
	}
	saved := make(chan struct{})
	go func() {
		defer close(saved)
		time.Sleep(200 * time.Millisecond)
		write(`{"numStartups": 7, "projects": {}}`)
		os.Remove(cfg + ".lock")
	}()
	EnsureTrusted("", dir, "/work")
	<-saved
	b, _ := os.ReadFile(cfg)
	for _, want := range []string{`"numStartups": 7`, `"/work"`} {
		if !bytes.Contains(b, []byte(want)) {
			t.Errorf("%s is gone from the config:\n%s", want, b)
		}
	}
	if _, err := os.Stat(cfg + ".lock"); err == nil {
		t.Error("the lock is still there")
	}
}
