package hive

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A child of git's that hangs (a filter, a credential helper) keeps the pipe open after git was killed:
// the limit has to end the wait all the same, or the drone's lock stays held.
func TestGitLimitHoldsForAChild(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nsleep 15\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	was := gitLimit
	gitLimit = 100 * time.Millisecond
	defer func() { gitLimit = was }()
	start := time.Now()
	if _, err := git(bin, "status"); err == nil {
		t.Error("a git that ran out of its time is taken for an answer")
	}
	if took := time.Since(start); took > 8*time.Second {
		t.Errorf("git was given up after %s", took)
	}
}
