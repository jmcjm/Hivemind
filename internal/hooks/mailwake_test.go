package hooks

import (
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A SIGTERM for the mail-wake hook while its watcher waits: the watcher gets the signal and the
// hook ends quietly, with no line, in its own time (not by os.Exit from another goroutine, and
// without a second Wait on the watcher racing the first).
func TestWatchPassesASignalOnAndEndsQuietly(t *testing.T) {
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	exe := filepath.Join(dir, "watcher")
	write(t, exe, "#!/bin/sh\ntouch '"+started+"'\nexec sleep 30\n")
	os.Chmod(exe, 0o755)
	// The test process outlives a SIGTERM that arrives before watch listens for it.
	keep := make(chan os.Signal, 1)
	signal.Notify(keep, syscall.SIGTERM)
	defer signal.Stop(keep)

	e := &Env{Exe: exe}
	got := make(chan string, 1)
	go func() { got <- e.watch("", nil) }()
	for i := 0; ; i++ {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if i > 500 {
			t.Fatal("the watcher never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	syscall.Kill(os.Getpid(), syscall.SIGTERM)
	select {
	case line := <-got:
		if line != "" {
			t.Fatalf("a stopped hook printed %q", line)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watcher did not get the signal")
	}
}
