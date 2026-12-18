package lock

import (
	"bufio"
	"errors"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The bash hive locks with flock(1). These tests run the real flock(1) against this package,
// both ways, on the same file.

func needFlock(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("flock")
	if err != nil {
		t.Skip("flock(1) not installed")
	}
	return p
}

// holdWithFlock1 starts flock(1) holding path until the returned stop is called.
func holdWithFlock1(t *testing.T, flock, path string) (stop func()) {
	t.Helper()
	cmd := exec.Command(flock, path, "sh", "-c", "echo held; exec sleep 60")
	// flock(1) forks the command, which inherits the locked file: the whole group must go.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "held\n" {
		t.Fatalf("flock(1) did not take the lock: %q %v", line, err)
	}
	stop = sync.OnceFunc(func() { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); cmd.Wait() })
	t.Cleanup(stop)
	return stop
}

func TestFlock1HoldsGoWaits(t *testing.T) {
	flock := needFlock(t)
	path := filepath.Join(t.TempDir(), ".gate-lock")
	stop := holdWithFlock1(t, flock, path)

	start := time.Now()
	if _, err := Flock(path, 300*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("Flock while flock(1) holds: err = %v, want ErrTimeout", err)
	}
	if waited := time.Since(start); waited < 300*time.Millisecond {
		t.Errorf("gave up after %s, before the wait was over", waited)
	}
	if _, ok, err := TryFlock(path); ok || err != nil {
		t.Fatalf("TryFlock while flock(1) holds: ok=%v err=%v", ok, err)
	}

	// Released while Go waits: Go gets it.
	go func() { time.Sleep(200 * time.Millisecond); stop() }()
	unlock, err := Flock(path, 5*time.Second)
	if err != nil {
		t.Fatalf("Flock after flock(1) let go: %v", err)
	}
	unlock()
}

func TestGoHoldsFlock1Waits(t *testing.T) {
	flock := needFlock(t)
	path := filepath.Join(t.TempDir(), ".watch-lock")
	unlock, err := Flock(path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := exec.Command(flock, "-n", path, "true").Run(); err == nil {
		t.Fatal("flock(1) -n got the lock Go holds")
	}
	unlock()
	if err := exec.Command(flock, "-n", path, "true").Run(); err != nil {
		t.Fatalf("flock(1) -n after Go released: %v", err)
	}
}
