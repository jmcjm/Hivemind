package schedule

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type schedBox struct {
	s       *Scheduler
	letters []string
	sysLog  string
}

// newSchedBox is a Scheduler on a temporary HIVE_DIR with a systemctl stand-in that logs its
// calls and fails "disable" while the file disable-fails exists next to the log.
func newSchedBox(t *testing.T) *schedBox {
	t.Helper()
	root := t.TempDir()
	b := &schedBox{sysLog: filepath.Join(root, "systemctl.log")}
	sc := filepath.Join(root, "systemctl")
	os.WriteFile(sc, []byte(`#!/bin/sh
echo "$*" >>"`+b.sysLog+`"
case "$*" in *disable*) [ -e "`+root+`/disable-fails" ] && exit 1 ;; esac
exit 0
`), 0o755)
	b.s = &Scheduler{Dir: filepath.Join(root, "hive", "schedule"), UnitDir: filepath.Join(root, "units"),
		Hive: "/bin/hive", HiveDir: filepath.Join(root, "hive"), Systemctl: sc,
		Out: &bytes.Buffer{}, Err: &bytes.Buffer{},
		Mail: func(_ context.Context, _, _, subject, _ string) bool {
			b.letters = append(b.letters, subject)
			return true
		}}
	return b
}

func (b *schedBox) job(t *testing.T, j Job) {
	t.Helper()
	os.MkdirAll(b.s.jobDir(j.Name), 0o700)
	if err := writeJSON(filepath.Join(b.s.jobDir(j.Name), "job.json"), j); err != nil {
		t.Fatal(err)
	}
}

// Removing a job while it runs is refused: the run keeps its directory and its lock, and a job
// added again under the name could not run beside it.
func TestRemoveWhileRunningIsRefused(t *testing.T) {
	b := newSchedBox(t)
	work := t.TempDir()
	b.job(t, Job{Name: "watch", Calendar: "daily", Cwd: work, From: "watch",
		Command: []string{"sh", "-c", "touch started; while [ ! -e go ]; do sleep 0.05; done"}})
	done := make(chan error, 1)
	go func() { done <- b.s.Run(context.Background(), "watch") }()
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(work, "started")); err == nil {
			break
		}
		if i > 200 {
			t.Fatal("the job did not start")
		}
		time.Sleep(25 * time.Millisecond)
	}
	err := b.s.Remove(context.Background(), "watch")
	os.WriteFile(filepath.Join(work, "go"), nil, 0o644)
	if rerr := <-done; rerr != nil {
		t.Errorf("run: %v", rerr)
	}
	if err == nil {
		t.Error("Remove succeeded while the job was running")
	}
	if _, serr := os.Stat(b.s.jobDir("watch")); serr != nil {
		t.Errorf("the running job's directory was removed")
	}
}

// A job past its end date whose timer could not be disabled is not ended: the next run disables
// it, without sending the final letter twice.
func TestEndRetriesATimerThatStayedEnabled(t *testing.T) {
	b := newSchedBox(t)
	b.job(t, Job{Name: "watch", Calendar: "daily", Cwd: t.TempDir(), From: "watch", Until: "2020-01-01",
		Command: []string{"true"}})
	fails := filepath.Join(filepath.Dir(b.sysLog), "disable-fails")
	os.WriteFile(fails, nil, 0o644)
	if err := b.s.Run(context.Background(), "watch"); err == nil {
		t.Error("the run reported the job ended although its timer could not be disabled")
	}
	os.Remove(fails)
	if err := b.s.Run(context.Background(), "watch"); err != nil {
		t.Fatalf("second run: %v", err)
	}
	log, _ := os.ReadFile(b.sysLog)
	if n := strings.Count(string(log), "disable --now hive-schedule-watch.timer"); n != 2 {
		t.Errorf("disable was asked %d times, want 2 (the failure and the retry):\n%s", n, log)
	}
	if len(b.letters) != 1 {
		t.Errorf("final letters: %q, want exactly one", b.letters)
	}
	if !b.s.state("watch").Ended {
		t.Error("the job is not ended after its timer was disabled")
	}
}

// A job.json that is valid JSON but not a job is an error, not a crash of the runner.
func TestRunRefusesAJobWithoutACommand(t *testing.T) {
	b := newSchedBox(t)
	os.MkdirAll(b.s.jobDir("empty"), 0o700)
	os.WriteFile(filepath.Join(b.s.jobDir("empty"), "job.json"), []byte("{}\n"), 0o600)
	if err := b.s.Run(context.Background(), "empty"); err == nil {
		t.Error("Run accepted a job.json without a command")
	}
}
