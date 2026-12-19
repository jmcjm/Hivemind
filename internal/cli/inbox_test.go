package cli

import (
	"bytes"
	"errors"
	"testing"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// full is stdout on a full disk (/dev/full): every write fails.
type full struct{}

func (full) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

// An inbox whose listing nobody received consumes nothing: the letters stay for the next inbox,
// and the command fails.
func TestInboxKeepsLettersItCouldNotShow(t *testing.T) {
	d := swarm(t)
	f := paths.Machine{Dir: d}.Front("")
	for _, s := range []string{"one", "two"} {
		if _, err := mail.Put(f.Mailbox("coord"), mail.Letter{From: "beta", To: "coord", Kind: "msg", Subject: s}); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	root := NewRoot(&App{Config: cfg, Herdr: herdr.Exec{}, Build: Build{Version: "v9.9.9", Commit: "abc"}})
	var errb bytes.Buffer
	root.SetOut(full{})
	root.SetErr(&errb)
	if code := Main(root, []string{"inbox"}, &errb); code == 0 {
		t.Errorf("inbox to a full stdout: exit 0 (stderr %q)", errb.String())
	}
	if n := len(mail.List(f.Mailbox("coord"))); n != 2 {
		t.Fatalf("%d of 2 letters left in the mailbox after a listing nobody saw", n)
	}
	if code, out, errs := run(t, "inbox"); code != 0 || !bytes.Contains([]byte(out), []byte("   two\n")) {
		t.Fatalf("the next inbox: exit %d\n%s%s", code, out, errs)
	}
	if n := len(mail.List(f.Mailbox("coord"))); n != 0 {
		t.Errorf("%d letters left after a listing that worked", n)
	}
}
