package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// The sweep's retry of a letter stranded for a remote coordinator forwards its subject whole: a
// subject of two lines arrives with both.
func TestSweepForwardsTheWholeSubject(t *testing.T) {
	d := swarm(t)
	t.Setenv("HIVE_DISK_WARN_PCT", "100")
	bin := t.TempDir()
	sent := filepath.Join(bin, "remote-command")
	write := func(p, s string) {
		if err := os.WriteFile(p, []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// An ssh that reaches the host: the remote command line is its last argument.
	write(filepath.Join(bin, "ssh"), "#!/bin/sh\nfor a; do last=$a; done\nprintf '%s' \"$last\" > '"+sent+"'\ncat >/dev/null\n")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	write(filepath.Join(d, "coord.remote"), "coordhost\n")
	f := paths.Machine{Dir: d}.Front("")
	if _, err := mail.Put(f.Mailbox("coord"), mail.Letter{From: "beta", To: "coord", Kind: "done", Subject: "line one\nline two", Body: "b"}); err != nil {
		t.Fatal(err)
	}

	if code, out, errs := run(t, "sweep"); code != 0 {
		t.Fatalf("sweep: exit %d\n%s%s", code, out, errs)
	}
	b, err := os.ReadFile(sent)
	if err != nil {
		t.Fatalf("nothing was forwarded: %v", err)
	}
	if !strings.Contains(string(b), "line two") {
		t.Errorf("forwarded command %q lacks the whole subject", b)
	}
	if n := len(mail.List(f.Mailbox("coord"))); n != 0 {
		t.Errorf("%d letter(s) left in the mailbox after the forward", n)
	}
}

// A turn letter the drone's hook could not deliver (the coordinator's mailbox was not writable)
// is kept and said on stderr; the next sweep delivers it. The sweep looks at no other part of a
// drone with a report, so without that the coordinator would never hear the task finished.
func TestSweepDeliversATurnLetterTheHookCouldNot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	d := swarm(t)
	t.Setenv("HIVE_DISK_WARN_PCT", "100")
	os.WriteFile(filepath.Join(d, "drones/beta/report.md"), []byte("STATUS: DONE\n"), 0o644)
	box := filepath.Join(d, "mail/coord")
	os.MkdirAll(box, 0o755)
	os.Chmod(box, 0o555)
	defer os.Chmod(box, 0o755)

	t.Setenv("HIVE_DRONE", "beta")
	code, out, errs := runIn(t, `{"session_id":"s"}`, "hook", "drone-ping", "done")
	if code != 0 || out != "" {
		t.Fatalf("drone-ping: exit %d, stdout %q", code, out)
	}
	if !strings.Contains(errs, "was not delivered — kept in") {
		t.Errorf("stderr does not say the letter was kept: %q", errs)
	}
	os.Unsetenv("HIVE_DRONE")

	os.Chmod(box, 0o755)
	if code, out, errs := run(t, "sweep"); code != 0 || !strings.Contains(out, "sweep: delivered the unsent letter of beta") {
		t.Fatalf("sweep: exit %d\n%s%s", code, out, errs)
	}
	l := eventLetters(t, d)
	if len(l) != 1 || l[0]["subject"] != "finished a turn (report: DONE)" || l[0]["from"] != "beta" || l[0]["kind"] != "done" {
		t.Fatalf("coord letters %v", l)
	}
	if _, err := os.Stat(filepath.Join(d, "drones/beta/.unsent")); err == nil {
		t.Error("the delivered letter is still kept")
	}
}

// A drone whose brief was written before a night the machine spent off is not reported as
// working all those hours: only the time the sweep saw it working counts.
func TestSweepWorkingTimeLeavesOutTheNightOff(t *testing.T) {
	d := swarm(t)
	t.Setenv("HIVE_DISK_WARN_PCT", "100")
	t.Setenv("FAKE_AGENT_STATUS", "working")
	brief := filepath.Join(d, "drones/beta/brief.md")
	os.WriteFile(brief, []byte("# Brief: beta\n"), 0o644)
	evening := time.Now().Add(-10 * time.Hour)
	os.Chtimes(brief, evening, evening)
	if code, out, errs := run(t, "sweep"); code != 0 || strings.Contains(out, "working") {
		t.Fatalf("sweep: exit %d\n%s%s", code, out, errs)
	}
	if l := eventLetters(t, d); len(l) != 0 {
		t.Errorf("letters after a night off: %v", l)
	}
}

// A sweep that finds another one passing over the front leaves its stranded letters to it: two
// passes at once would forward the same letter twice.
func TestSweepLeavesAFrontAnotherSweepHolds(t *testing.T) {
	d := swarm(t)
	t.Setenv("HIVE_DISK_WARN_PCT", "100")
	bin := t.TempDir()
	sent := filepath.Join(bin, "forwarded")
	os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\necho x >> '"+sent+"'\ncat >/dev/null\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	os.WriteFile(filepath.Join(d, "coord.remote"), []byte("coordhost\n"), 0o644)
	f := paths.Machine{Dir: d}.Front("")
	if _, err := mail.Put(f.Mailbox("coord"), mail.Letter{From: "beta", To: "coord", Kind: "done", Subject: "s", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	unlock, err := lock.Flock(f.SweepLock, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if code, out, errs := run(t, "sweep"); code != 0 {
		t.Fatalf("sweep: exit %d\n%s%s", code, out, errs)
	}
	if _, err := os.Stat(sent); err == nil {
		t.Error("a sweep forwarded a letter while another sweep held the front")
	}
	if n := len(mail.List(f.Mailbox("coord"))); n != 1 {
		t.Errorf("%d letter(s) in the mailbox, want the one left for the other sweep", n)
	}
}
