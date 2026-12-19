package clean

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/archive"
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

// A dead drone's worktree holding only new, never-added files is not clean, even in a repository
// whose status.showUntrackedFiles=no hides them from a plain git status.
func TestWorktreeWithUntrackedFilesIsKept(t *testing.T) {
	b := newCleanBox(t)
	root := filepath.Join(filepath.Dir(b.dir), "worktrees")
	repo := filepath.Join(filepath.Dir(b.dir), "repo")
	b.env["HIVE_CLEAN_WORKTREES"] = root
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun("init", "-q", repo)
	gitRun("-C", repo, "commit", "-q", "--allow-empty", "-m", "init")
	gitRun("-C", repo, "config", "status.showUntrackedFiles", "no")
	wt := filepath.Join(root, "alpha")
	gitRun("-C", repo, "worktree", "add", "-q", wt)
	os.WriteFile(filepath.Join(wt, "new.go"), []byte("package main\n"), 0o644)
	b.write("drones/alpha/meta.json", `{"name": "alpha", "pane_id": "w1:p1"}`, 0)
	b.write("drones/alpha/report.md", "done\n", 0)

	b.run(Options{})
	if !exists(filepath.Join(wt, "new.go")) {
		t.Fatalf("the worktree went with an untracked file in it:\n%s", b.out.String())
	}
}

// Reducing a tarball writes no file through a link planted where it unpacks.
func TestReduceDoesNotWriteThroughALink(t *testing.T) {
	b := newCleanBox(t)
	src := filepath.Join(filepath.Dir(b.dir), "src")
	os.MkdirAll(filepath.Join(src, "drones", "alpha"), 0o755)
	os.WriteFile(filepath.Join(src, "drones", "alpha", "report.md"), []byte("the report\n"), 0o644)
	tb := filepath.Join(b.dir, "archive", "prune-20261219-010101.tar.gz")
	os.MkdirAll(filepath.Dir(tb), 0o755)
	if err := archive.TarGz(tb, src, "drones"); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(filepath.Dir(b.dir), "victim")
	os.WriteFile(victim, []byte("precious\n"), 0o644)
	planted := filepath.Join(strings.TrimSuffix(tb, ".tar.gz"), "drones", "alpha")
	os.MkdirAll(planted, 0o755)
	for _, n := range []string{"report.md", "report.md.part"} {
		if err := os.Symlink(victim, filepath.Join(planted, n)); err != nil {
			t.Fatal(err)
		}
	}

	b.run(Options{})
	if got, _ := os.ReadFile(victim); string(got) != "precious\n" {
		t.Fatalf("a write went through the planted link: victim holds %q\n%s", got, b.out.String())
	}
	reports, _ := filepath.Glob(filepath.Join(b.dir, "archive", "prune-*", "drones", "alpha", "report.md"))
	found := false
	for _, r := range reports {
		if data, err := os.ReadFile(r); err == nil && string(data) == "the report\n" {
			found = true
		}
	}
	if !found || exists(tb) {
		t.Fatalf("the report was not unpacked (or the tarball stayed): %v\n%s", reports, b.out.String())
	}
}

// A herdr lookup that fails for any reason but "no such pane" proves nothing: the drone is not
// dead, and its temp directory and working files stay.
func TestFailedPaneLookupIsNotDeath(t *testing.T) {
	b := newCleanBox(t)
	b.herdr.fail = errors.New("herdr pane get: connection reset by peer")
	tmp := filepath.Join(b.dir, "tmp", "alpha.Ab12Cd")
	b.write("drones/alpha/meta.json", `{"name": "alpha", "pane_id": "w1:p1", "tmp": "`+tmp+`"}`, 0)
	work := b.write("drones/alpha/notes.txt", "work in progress\n", 0)
	b.write("tmp/alpha.Ab12Cd/build.log", "x", 0)

	b.run(Options{})
	if !exists(tmp) || !exists(work) {
		t.Fatalf("a drone whose pane lookup failed was cleaned as dead:\n%s", b.out.String())
	}

	b.herdr.fail = nil // now herdr says pane_not_found: dead, and cleaned
	b.run(Options{})
	if exists(tmp) || exists(work) {
		t.Fatalf("a drone herdr reports gone was not cleaned:\n%s", b.out.String())
	}
}

// A drone a living spawn is still starting has a directory without meta.json, exactly like a dead
// drone's: clean leaves it and its temp directory alone.
func TestDroneBeingSpawnedIsNotCleaned(t *testing.T) {
	b := newCleanBox(t)
	marker := b.write("drones/alpha/.spawning", strconv.Itoa(os.Getpid())+"\n", 0)
	tmp := filepath.Dir(b.write("tmp/alpha.Ab12Cd/x", "", 0))

	b.run(Options{})
	if !exists(marker) || !exists(tmp) {
		t.Fatalf("clean removed a drone that is being spawned:\n%s", b.out.String())
	}
}
