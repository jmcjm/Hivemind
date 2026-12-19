package clean

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// fakeHerdr answers Reachable and PaneGet; every other call panics (the embedded nil Client).
type fakeHerdr struct {
	herdr.Client
	up    bool
	panes map[string]herdr.Pane // live panes
	fail  error                 // PaneGet's error for a pane not in panes; pane_not_found when nil
}

func (f *fakeHerdr) Reachable(context.Context) bool { return f.up }

func (f *fakeHerdr) PaneGet(_ context.Context, pane string) (herdr.Pane, error) {
	if p, ok := f.panes[pane]; ok {
		return p, nil
	}
	if f.fail != nil {
		return herdr.Pane{}, f.fail
	}
	return herdr.Pane{}, &herdr.Error{Args: []string{"pane", "get", pane}, Code: "pane_not_found"}
}

type cleanBox struct {
	t      *testing.T
	dir    string
	env    map[string]string
	herdr  *fakeHerdr
	out    bytes.Buffer
	warn   bytes.Buffer
	letter string
}

func newCleanBox(t *testing.T) *cleanBox {
	t.Helper()
	root := t.TempDir()
	b := &cleanBox{t: t, dir: filepath.Join(root, "hive"), herdr: &fakeHerdr{up: true},
		env: map[string]string{"HOME": filepath.Join(root, "home"), "HIVE_DISK_WARN_PCT": "100"}}
	b.env["HIVE_DIR"] = b.dir
	if err := os.MkdirAll(b.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return b
}

// write creates rel under HIVE_DIR with content and, when age is not zero, that age.
func (b *cleanBox) write(rel, content string, age time.Duration) string {
	b.t.Helper()
	p := filepath.Join(b.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		b.t.Fatal(err)
	}
	if age != 0 {
		ts := time.Now().Add(-age)
		os.Chtimes(p, ts, ts)
	}
	return p
}

func (b *cleanBox) run(o Options) {
	b.t.Helper()
	cfg, err := config.LoadEnv(func(k string) (string, bool) { v, ok := b.env[k]; return v, ok })
	if err != nil {
		b.t.Fatal(err)
	}
	cfg.Warn = &b.warn
	c := &Cleaner{Cfg: cfg, Machine: paths.NewMachine(cfg), Herdr: b.herdr, Out: &b.out,
		Mail: func(_ context.Context, _, subject, body string) bool {
			b.letter += subject + "\n" + body
			return true
		},
		Fstrim: func(context.Context) error { return nil },
	}
	if err := c.Run(context.Background(), o); err != nil {
		b.t.Fatal(err)
	}
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// A hive.conf that exists but cannot be read may hold HIVE_CLEAN_TIMER=dry-run: the timer must not
// fall back to its destructive default.
func TestTimerDoesNotDeleteWhenHiveConfIsUnreadable(t *testing.T) {
	b := newCleanBox(t)
	conf := b.write("hive.conf", "HIVE_CLEAN_TIMER=dry-run\n", 0)
	if err := os.Chmod(conf, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(conf); err == nil {
		t.Skip("running with permissions that read a mode-000 file")
	}
	old := b.write("tmp/stale/file", "x", 30*24*time.Hour)
	os.Chtimes(filepath.Dir(old), time.Now().Add(-30*24*time.Hour), time.Now().Add(-30*24*time.Hour))
	b.run(Options{Timer: true})
	if !exists(old) {
		t.Fatalf("the timer deleted with its settings unreadable:\n%s", b.out.String())
	}
}

// A line longer than any scanner buffer does not hide the lines after it.
func TestTimerReadsHiveConfPastAnOverlongLine(t *testing.T) {
	b := newCleanBox(t)
	b.write("hive.conf", "HIVE_X="+string(bytes.Repeat([]byte("a"), 2<<20))+"\nHIVE_CLEAN_TIMER=dry-run\n", 0)
	old := b.write("tmp/stale/file", "x", 30*24*time.Hour)
	os.Chtimes(filepath.Dir(old), time.Now().Add(-30*24*time.Hour), time.Now().Add(-30*24*time.Hour))
	b.run(Options{Timer: true})
	if !exists(old) {
		t.Fatalf("HIVE_CLEAN_TIMER=dry-run after a long line was not seen:\n%s", b.out.String())
	}
}
