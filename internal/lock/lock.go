// Package lock takes advisory flock(2) locks on the swarm's lock files.
//
// flock(1), which the bash version uses, takes the same flock(2) lock on the open file, so a Go
// process and a bash script holding the same path exclude each other. Like `exec 9>file`, the
// file is opened for writing and created when missing; its content is never touched.
package lock

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

// ErrTimeout is returned when the lock stayed held by someone else for the whole wait.
var ErrTimeout = errors.New("lock: timed out")

// poll is the retry interval while waiting.
const poll = 20 * time.Millisecond

// Flock takes an exclusive lock on path, waiting up to wait for it (zero: one attempt). The
// returned function releases the lock and closes the file; call it exactly once.
func Flock(path string, wait time.Duration) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o666)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if !time.Now().Before(deadline) {
			f.Close()
			return nil, fmt.Errorf("%w: %s held for %s", ErrTimeout, path, wait)
		}
		time.Sleep(min(poll, time.Until(deadline)))
	}
}

// TryFlock takes the lock only if it is free right now. ok is false when someone else holds it;
// err is set only for a failure to open or lock the file.
func TryFlock(path string) (unlock func(), ok bool, err error) {
	unlock, err = Flock(path, 0)
	if errors.Is(err, ErrTimeout) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return unlock, true, nil
}
