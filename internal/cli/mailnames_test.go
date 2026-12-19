package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Mailbox and drone names become paths under mail/ and drones/: each test below is a name that
// used to reach a file outside the entry it names.

func TestInboxRefusesAMailboxOutsideMail(t *testing.T) {
	d := swarm(t)
	meta := filepath.Join(d, "drones/beta/meta.json")
	code, _, errs := run(t, "inbox", "../drones/beta")
	if code != 1 || !strings.Contains(errs, "is no mailbox") {
		t.Errorf("inbox ../drones/beta: exit %d %s", code, errs)
	}
	if _, err := os.Stat(meta); err != nil {
		t.Fatalf("inbox moved beta's meta.json away: %v", err)
	}
}

func TestSendKeepsTheLetterInTheMailbox(t *testing.T) {
	d := swarm(t)
	meta := filepath.Join(d, "drones/beta/meta.json")
	before, _ := os.ReadFile(meta)
	t.Setenv("HIVE_DRONE", "x/../../../drones/beta/meta")
	if code, out, errs := run(t, "send", "coord", "hello", "--body", "b"); code != 0 {
		t.Fatalf("send: exit %d\n%s%s", code, out, errs)
	}
	if after, _ := os.ReadFile(meta); string(after) != string(before) {
		t.Fatalf("a sender's name overwrote beta's meta.json:\n%s", after)
	}
	letters, _ := filepath.Glob(filepath.Join(d, "mail/coord/*.json"))
	if len(letters) != 1 || !strings.HasSuffix(letters[0], "-x_.._.._.._drones_beta_meta.json") {
		t.Errorf("letters in mail/coord: %q", letters)
	}
	t.Setenv("HIVE_DRONE", "")
	if code, _, errs := run(t, "send", "../drones/beta", "hello", "--body", "b"); code != 1 || !strings.Contains(errs, "is no address") {
		t.Errorf("send to ../drones/beta: exit %d %s", code, errs)
	}
}
