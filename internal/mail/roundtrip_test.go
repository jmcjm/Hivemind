package mail

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The fixtures in testdata/bash were written by the bash hive, before it left this repository: letters
// from its `hive send`, hand-broken letters, and what its inbox and its watcher's classification
// made of them. Go must read them the same way and write the same bytes for the same letter, so a
// letter crosses between the two implementations unchanged.

const fixtures = "testdata/bash"

func fixtureLetters(t *testing.T) (dir string, paths []string) {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join(fixtures, "letters"))
	if err != nil {
		t.Fatal(err)
	}
	paths = List(dir)
	if len(paths) < 20 {
		t.Fatalf("only %d fixture letters in %s", len(paths), dir)
	}
	return dir, paths
}

func golden(t *testing.T, name, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixtures, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "<BOX>", dir)
}

func TestInboxReadsLikeBash(t *testing.T) {
	dir, paths := fixtureLetters(t)
	var b bytes.Buffer
	RenderInbox(&b, paths, "")
	if want := golden(t, "inbox.txt", dir); b.String() != want {
		t.Errorf("inbox listing differs from bash's\n got:\n%s\nwant:\n%s", b.String(), want)
	}
}

// A letter from a machine in another time zone shows the reader's time.
func TestInboxShowsLocalTime(t *testing.T) {
	was := time.Local
	defer func() { time.Local = was }()
	box := t.TempDir()
	time.Local = time.FixedZone("CET", 3600)
	p := mustPut(t, box, Letter{From: "coord"})
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	time.Local = time.UTC
	var b bytes.Buffer
	RenderInbox(&b, []string{p}, "")
	line, _, _ := strings.Cut(b.String(), "  from: ")
	got, err := time.Parse("── "+TimeLayout, line)
	if err != nil || fi.ModTime().Sub(got).Abs() > time.Minute {
		t.Errorf("the inbox of a reader in UTC shows %q for a letter written at %v (%v)", line, fi.ModTime().UTC(), err)
	}
}

func TestClassifyLikeBash(t *testing.T) {
	dir, paths := fixtureLetters(t)
	for _, tc := range []struct {
		golden string
		every  bool
	}{{"scan.txt", false}, {"scan-all.txt", true}} {
		var b strings.Builder
		for _, e := range Classify(paths, tc.every) {
			lq := "Q"
			if e.Loud {
				lq = "L"
			}
			b.WriteString(lq + "\t" + e.Path + "\t" + e.Item + "\n")
		}
		if want := golden(t, tc.golden, dir); b.String() != want {
			t.Errorf("classification (every=%v) differs from bash's mail_scan\n got:\n%s\nwant:\n%s", tc.every, b.String(), want)
		}
	}
}

// Every letter bash wrote is re-encoded to the same bytes, and Put writes those bytes too.
func TestLettersWriteLikeBash(t *testing.T) {
	_, paths := fixtureLetters(t)
	box := t.TempDir()
	n := 0
	for _, p := range paths {
		want, _ := os.ReadFile(p)
		v, err := Read(p)
		if err != nil || !bytes.HasPrefix(want, []byte("{\n \"ts\": ")) {
			continue // a hand-made letter: bash did not write it
		}
		field := func(k string) string { f, _ := v.Get(k); return f.Str }
		l := Letter{TS: field("ts"), From: field("from"), To: field("to"), Kind: field("kind"), Subject: field("subject"), Body: field("body")}
		got, err := os.ReadFile(mustPut(t, box, l))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s: Go wrote\n%q\nbash wrote\n%q", filepath.Base(p), got, want)
		}
		n++
	}
	if n < 10 {
		t.Fatalf("only %d bash-written letters compared", n)
	}
}

var letterName = regexp.MustCompile(`^[0-9]{19}-(.*)\.json$`)

func mustPut(t *testing.T, box string, l Letter) string {
	t.Helper()
	p, err := Put(box, l)
	if err != nil {
		t.Fatalf("Put %+v: %v", l, err)
	}
	m := letterName.FindStringSubmatch(filepath.Base(p))
	if m == nil || m[1] != l.From {
		t.Errorf("letter name %q, want <unix-ns>-%s.json", filepath.Base(p), l.From)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("letter mode %v, want 0600 as mktemp left it", fi.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(box, ".tmp.*")); len(left) > 0 {
		t.Errorf("temporary files left: %v", left)
	}
	return p
}

// Python could not write a letter that is not UTF-8 (it failed with "surrogates not allowed"),
// and neither does Go: nothing lands in the mailbox.
func TestPutRefusesInvalidUTF8(t *testing.T) {
	box := t.TempDir()
	if _, err := Put(box, Letter{From: "x", Subject: "latin\xe9"}); err == nil {
		t.Fatal("Put accepted a subject that is not UTF-8")
	}
	if entries, _ := os.ReadDir(box); len(entries) > 0 {
		t.Errorf("left in the mailbox: %v", entries)
	}
}
