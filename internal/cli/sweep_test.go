package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
