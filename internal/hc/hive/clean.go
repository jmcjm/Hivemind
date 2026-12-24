package hive

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// CleanOptions are clean's flags. Without either it only lists.
type CleanOptions struct {
	Apply bool
	// Timer is the daily timer's run: HIVE_CLEAN_TIMER decides (on, dry-run, off), and the
	// coordinator gets a letter about what a person has to look at.
	Timer bool
}

// cleaner is one retention pass over every front.
type cleaner struct {
	*Env
	dry        bool
	work, keep int // HIVE_CLEAN_TMP_DAYS, HIVE_CLEAN_REPORT_DAYS
	coreID     string
	terms      map[string]core.Terminal
	live       map[string]bool // drones with a live terminal here
	known      map[string]paths.Front
	freed      int64
	kept, errs []string
}

// Clean is the retention of HIVE_DIR. A drone is finished when its terminal has ended and its report
// answers its brief. HIVE_CLEAN_TMP_DAYS (7) later its work files and temporary files go; its reports,
// brief and record stay, so it can still be revived. HIVE_CLEAN_REPORT_DAYS (30) after its end these
// move to <front>/archive/<name>-<date>, where nothing removes them, and its mailbox goes. Letters
// read longer ago than that are removed.
//
// Any other drone is left alone with all it has: one that lives, has no report, runs on another
// machine or was started on another core. So are unread letters, what such a drone works in, and what
// may hold work that is nowhere else (saved).
// Without an answer from the core nobody can tell who lives, and nothing is done.
func (e *Env) Clean(o CleanOptions) error {
	if e.inOutpost() {
		return Die("clean: this directory holds drones of a coordinator on another machine — nothing done")
	}
	c := &cleaner{Env: e, dry: !o.Apply && !o.Timer, known: map[string]paths.Front{}}
	if o.Timer {
		switch v := e.Cfg.String("HIVE_CLEAN_TIMER", "on"); v {
		case "on":
		case "off":
			fmt.Fprintln(e.Out, "clean: HIVE_CLEAN_TIMER=off — nothing done")
			return nil
		default:
			if c.dry = true; v != "dry-run" {
				fmt.Fprintf(e.Err, "clean: HIVE_CLEAN_TIMER='%s' is not on, dry-run or off — only listing\n", v)
			}
		}
	}
	// A setting that cannot be read may ask for a longer retention.
	if err := e.Cfg.LoadErr; err != nil && !c.dry {
		fmt.Fprintf(e.Err, "clean: %s could not be read (%v) — only listing\n", config.FileName, err)
		c.dry = true
	}
	for _, k := range []string{"HIVE_CLEAN_TMP_DAYS", "HIVE_CLEAN_REPORT_DAYS"} {
		v := e.Cfg.String(k, "")
		if _, ok := config.Digits(v); v != "" && !ok && !c.dry {
			fmt.Fprintf(e.Err, "clean: %s='%s' is not a number of days — only listing\n", k, v)
			c.dry = true
		}
	}
	c.work, c.keep = e.Cfg.Days("HIVE_CLEAN_TMP_DAYS", 7), e.Cfg.Days("HIVE_CLEAN_REPORT_DAYS", 30)
	if !c.dry {
		unlock, ok, err := lock.TryFlock(filepath.Join(e.Machine.Dir, ".clean.lock"))
		if err != nil {
			return Die("clean: %v", err)
		}
		if !ok {
			return Die("clean: another clean is under way")
		}
		defer unlock()
	}

	if err := c.ask(); err != nil {
		fmt.Fprintf(e.Out, "clean: nothing done: no telling which drones live (%v)\n", err)
		return nil
	}
	for _, fn := range e.Machine.FrontNames() {
		f := e.Machine.Front(fn)
		for _, name := range drone.Names(f) {
			c.known[name] = f
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.known)) {
		f := *e
		f.Front = c.known[name]
		c.Env = &f
		c.drone(name)
	}
	c.Env = e
	for _, fn := range e.Machine.FrontNames() {
		c.letters(e.Machine.Front(fn).MailArchive)
		c.strayMailboxes(e.Machine.Front(fn).Mail)
	}
	c.strayTmp()

	for _, k := range c.kept {
		fmt.Fprintf(e.Out, "clean: kept %s\n", k)
	}
	if c.dry {
		how := ""
		if !o.Apply && !o.Timer {
			how = " (hc-hive clean --apply does it)"
		}
		fmt.Fprintf(e.Out, "clean: would free %s; nothing was removed%s\n", humanSize(c.freed), how)
		return nil
	}
	fmt.Fprintf(e.Out, "clean: freed %s\n", humanSize(c.freed))
	if o.Timer {
		c.tell()
	}
	if len(c.errs) > 0 {
		return Die("clean: %d thing(s) could not be removed", len(c.errs))
	}
	return nil
}

// ask takes in from the core which terminals there are.
func (c *cleaner) ask() error {
	ctx, cancel := c.ctx()
	defer cancel()
	st, err := c.Core.Status(ctx)
	if err != nil {
		return err
	}
	ts, err := c.Core.List(ctx, nil, true)
	if err != nil {
		return err
	}
	c.coreID, c.terms, c.live = st.Core.ID, map[string]core.Terminal{}, map[string]bool{}
	for _, t := range ts {
		c.terms[t.Address] = t
		if d := t.Labels[LabelDrone]; d != "" && t.Live() && t.Local() {
			c.live[d] = true
		}
	}
	return nil
}

// finished is when drone d ended, or why it is none of clean's business ("" with a zero time for one
// that lives).
func (c *cleaner) finished(f paths.Front, name string, d *Session) (end time.Time, why string) {
	t, known := c.terms[d.Terminal]
	switch {
	case d.remote():
		return end, "it runs on another machine"
	case d.CoreID != c.coreID:
		return end, "it was started on another core"
	case c.live[name] || known && t.Live():
		return end, ""
	case d.Terminal == "":
		return end, "its terminal is not on record"
	}
	dir := f.DroneDir(name)
	if !plainFile(filepath.Join(dir, "report.md")) || !reported(dir) {
		return end, "it has no report for its brief"
	}
	if known && t.FinishedMS != nil {
		end = time.UnixMilli(int64(*t.FinishedMS))
	}
	for _, f := range []string{"report.md", "brief.md", "meta.json", ".ended"} {
		if fi, err := os.Stat(filepath.Join(dir, f)); err == nil && fi.ModTime().After(end) {
			end = fi.ModTime()
		}
	}
	return end, ""
}

// older reports whether t is days ago or more; a millennium stands for any number above it.
func (c *cleaner) older(t time.Time, days int) bool {
	return !t.After(c.Now().AddDate(0, 0, -min(days, 365000)))
}

// drone applies the retention to drone name of the front.
func (c *cleaner) drone(name string) {
	dir := c.Front.DroneDir(name)
	leave := func(why string) { fmt.Fprintf(c.Out, "clean: drone %s is left alone: %s\n", name, why) }
	if !c.dry {
		// Held by a task or a revive from its first look at the drone until it runs.
		unlock, ok, err := lock.TryFlock(filepath.Join(dir, ".task.lock"))
		if err != nil || !ok {
			leave("a task or revive for it is under way")
			return
		}
		defer unlock()
		if err := c.ask(); err != nil { // it may have been revived since the last look
			leave(err.Error())
			return
		}
	}
	d, err := readSession(filepath.Join(dir, "meta.json"))
	if err != nil {
		leave("its record cannot be read")
		return
	}
	end, why := c.finished(c.Front, name, d)
	if why != "" {
		leave(why)
	}
	if end.IsZero() || !c.older(end, c.work) {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		c.fail(dir, err)
		return
	}
	var work []string
	for _, en := range entries {
		// Every text beside report.md stays: earlier reports (report.<time>.md) and what a report
		// refers to. The hidden files are hc-hive's marks.
		n, text := en.Name(), strings.HasSuffix(en.Name(), ".md")
		switch {
		case text && !en.Type().IsRegular():
			leave(n + " is not a plain file")
			return
		case en.Type().IsRegular() && (text || n == "meta.json" || strings.HasPrefix(n, ".")):
		default:
			work = append(work, n)
		}
	}
	switch {
	case exists(filepath.Join(dir, ".git")) || gitDir(dir) == nil:
		// Its entries say nothing of its changes, and the report is one of its files.
		c.kept = append(c.kept, fmt.Sprintf("%s (%s): the drone's directory is a git repository itself", dir, name))
		return
	case c.inUse(dir, false) != "":
		leave("somebody works in its directory")
		return
	}
	if d.Engine == EngineCodex && !c.dry {
		// What a codex that was killed left behind its socket, outside the directory.
		(&codexLine{socket: filepath.Join(dir, "codex.sock")}).dropSocket()
	}
	all := true
	for _, n := range work {
		all = c.drop(dir, n, name, "work files of "+name) && all
	}
	if isDir(filepath.Join(c.Machine.Tmp, name)) {
		all = c.drop(c.Machine.Tmp, name, name, "temporary files of "+name) && all
	}
	for _, was := range d.Former {
		if !c.taken(was) && isDir(filepath.Join(c.Machine.Tmp, was)) {
			all = c.drop(c.Machine.Tmp, was, name, "temporary files of "+name) && all
		}
	}
	c.worktrees(append([]string{name}, d.Former...))
	if !c.older(end, c.keep) || !all {
		return
	}
	if n := len(mail.List(c.Front.Mailbox(name))); n > 0 {
		leave(fmt.Sprintf("%d unread letter(s)", n))
		return
	}
	c.archive(name, end)
}

// drop removes dir/n, left by drone name, unless it has to be spared.
func (c *cleaner) drop(dir, n, name, what string) bool {
	return c.spare(filepath.Join(dir, n), name) && c.remove(dir, n, what)
}

// spare reports whether p may go. If not, it says why; what a person has to look at goes into the letter.
func (c *cleaner) spare(p, name string) bool {
	if user := c.inUse(p, true); user != "" {
		fmt.Fprintf(c.Out, "clean: %s is left alone: somebody works in %s\n", p, user)
		return false
	}
	linked, err := saved(p)
	for _, w := range linked {
		if err == nil && !c.dry {
			// Off its repository's list too. git refuses one that is locked or has submodules.
			err = removeWorktree(w)
		}
	}
	if err != nil {
		c.kept = append(c.kept, fmt.Sprintf("%s (%s): %v", p, cmp.Or(name, "of no drone on record"), err))
	}
	return err == nil
}

// inUse is the directory that a live terminal or a drone that is not finished works in, if that is p
// or, with below, one in p.
func (c *cleaner) inUse(p string, below bool) string {
	at := func(cwd string) bool { return cwd != "" && (realPath(cwd) == realPath(p) || below && within(cwd, p)) }
	for _, t := range c.terms {
		if t.Live() && t.Local() && at(t.Cwd) {
			return realPath(t.Cwd)
		}
	}
	for name, f := range c.known {
		d, err := readSession(filepath.Join(f.DroneDir(name), "meta.json"))
		if err != nil || d.remote() || !at(d.Cwd) {
			continue
		}
		if end, _ := c.finished(f, name, d); end.IsZero() {
			return realPath(d.Cwd)
		}
	}
	return ""
}

// archive moves what is left of drone name out of the swarm, and removes its mailbox.
func (c *cleaner) archive(name string, end time.Time) {
	dir := c.Front.DroneDir(name)
	to := filepath.Join(c.Front.Archive, name+"-"+end.Format("20060102"))
	for i := 2; exists(to); i++ {
		to = filepath.Join(c.Front.Archive, fmt.Sprintf("%s-%s-%d", name, end.Format("20060102"), i))
	}
	if c.dry {
		fmt.Fprintf(c.Out, "clean: would move drone %s, its reports and brief, to %s\n", name, to)
		return
	}
	err := os.MkdirAll(c.Front.Archive, 0o777)
	if err == nil {
		err = os.Rename(dir, to)
	}
	if err != nil {
		c.fail(dir, err)
		return
	}
	marks, _ := filepath.Glob(filepath.Join(to, ".*"))
	for _, m := range marks {
		if plainFile(m) {
			os.Remove(m)
		}
	}
	fmt.Fprintf(c.Out, "clean: moved drone %s, its reports and brief, to %s\n", name, to)
	dropMailbox(c.Front.Mailbox(name))
}

// dropMailbox removes a mailbox without letters. One that comes in meanwhile keeps the directory.
func dropMailbox(box string) {
	for _, n := range []string{".ear.lock", ".ear.owner", ".ear.told", ".ear.forget", ".reminded"} {
		os.Remove(filepath.Join(box, n))
	}
	os.Remove(box)
}

// strayMailboxes removes the empty mailboxes of drones that are gone.
func (c *cleaner) strayMailboxes(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, en := range entries {
		n, box := en.Name(), filepath.Join(dir, en.Name())
		if _, ok := c.Machine.DroneFront(n); ok || c.dry || !en.IsDir() || nameProblem(n) != "" || c.live[n] || len(mail.List(box)) > 0 || !c.older(newest(box), c.work) {
			continue
		}
		dropMailbox(box)
	}
}

// letters removes the read letters past their time.
func (c *cleaner) letters(dir string) {
	n, size := 0, int64(0)
	for _, p := range mail.List(dir) {
		fi, err := os.Lstat(p)
		if err != nil || !c.older(fi.ModTime(), c.keep) {
			continue
		}
		if !c.dry {
			if err := os.Remove(p); err != nil {
				c.fail(p, err)
				continue
			}
		}
		n, size = n+1, size+diskSize(fi)
	}
	if n > 0 {
		c.freed += size
		fmt.Fprintf(c.Out, "clean: %s %d read letter(s) older than %d days from %s\n", c.verb(), n, c.keep, dir)
	}
}

// strayTmp removes temporary directories of drones that are no longer on record.
func (c *cleaner) strayTmp() {
	entries, _ := os.ReadDir(c.Machine.Tmp)
	for _, en := range entries {
		n := en.Name()
		if _, _, renamed := c.formerly(n); renamed { // it goes with that drone
			continue
		}
		if _, ok := c.known[n]; ok || !en.IsDir() || !c.older(newest(filepath.Join(c.Machine.Tmp, n)), c.work) {
			continue
		}
		if !c.dry && c.ask() != nil {
			return
		}
		if _, ok := c.Machine.DroneFront(n); !ok && !c.live[n] { // none has got the name meanwhile
			c.drop(c.Machine.Tmp, n, "", "temporary files of no drone on record")
		}
	}
}

// taken reports whether a drone has name.
func (c *cleaner) taken(name string) bool {
	_, ok := c.known[name]
	return ok || c.live[name]
}

// worktrees removes the git worktrees <name> and <name>-* of a finished drone, by its name and the names it
// had before, under HIVE_CLEAN_WORKTREES. One that another drone may call its own stays: it goes with that drone, or
// when that one is off the record.
func (c *cleaner) worktrees(own []string) {
	root := c.Cfg.String("HIVE_CLEAN_WORKTREES", "")
	if root == "" {
		return
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		fmt.Fprintf(c.Err, "clean: HIVE_CLEAN_WORKTREES: %v\n", err)
		return
	}
	names := slices.AppendSeq(slices.Collect(maps.Keys(c.known)), maps.Keys(c.live))
	for name, f := range c.known {
		if d, err := readSession(filepath.Join(f.DroneDir(name), "meta.json")); err == nil && name != own[0] {
			names = append(names, d.Former...)
		}
	}
	for _, en := range entries {
		p := filepath.Join(root, en.Name())
		mine := func(n string) bool { return en.Name() == n || strings.HasPrefix(en.Name(), n+"-") }
		if !en.IsDir() || !slices.ContainsFunc(own, mine) || !plainFile(filepath.Join(p, ".git")) ||
			slices.ContainsFunc(names, func(n string) bool { return n != own[0] && mine(n) }) {
			continue
		}
		size := treeSize(p)
		if c.spare(p, own[0]) && (c.dry || !exists(p)) { // git has removed it
			c.removed(p, size, "worktree of "+own[0])
		}
	}
}

func (c *cleaner) verb() string {
	if c.dry {
		return "would remove"
	}
	return "removed"
}

func (c *cleaner) removed(p string, size int64, what string) {
	c.freed += size
	fmt.Fprintf(c.Out, "clean: %s %7s  %s  (%s)\n", c.verb(), humanSize(size), p, what)
}

func (c *cleaner) fail(p string, err error) {
	c.errs = append(c.errs, fmt.Sprintf("%s: %v", p, err))
	fmt.Fprintf(c.Err, "clean: FAILED %s: %v\n", p, err)
}

// remove deletes dir/name, no link followed.
func (c *cleaner) remove(dir, name, what string) bool {
	p := filepath.Join(dir, name)
	size := treeSize(p)
	if !c.dry {
		err := c.Machine.RemoveAll(dir, name)
		if errors.Is(err, fs.ErrPermission) { // read-only directories, as package caches have them
			filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
				if d != nil && d.IsDir() {
					os.Chmod(q, 0o700)
				}
				return nil
			})
			err = c.Machine.RemoveAll(dir, name)
		}
		if err != nil {
			c.fail(p, err)
			return false
		}
	}
	c.removed(p, size, what)
	return true
}

// tell writes the default front's coordinator what a person has to look at, once as long as it stays
// the same (.clean-told).
func (c *cleaner) tell() {
	body := ""
	if len(c.kept) > 0 {
		body += "Left by finished drones and kept, because it may hold what is nowhere else. Push it, or remove it by hand:\n" + strings.Join(c.kept, "\n") + "\n"
	}
	if len(c.errs) > 0 {
		body += "Could not be removed:\n" + strings.Join(c.errs, "\n") + "\n"
	}
	mark := filepath.Join(c.Machine.Dir, ".clean-told")
	if body == "" {
		os.Remove(mark)
		return
	}
	h := sha256.Sum256([]byte(body))
	sum := hex.EncodeToString(h[:])
	if strings.TrimSpace(string(mustRead(mark))) == sum {
		return
	}
	if _, err := mail.Put(c.Machine.Front("").Mailbox("coord"), mail.Letter{From: "clean", To: "coord", Kind: "msg",
		Subject: fmt.Sprintf("clean: %d thing(s) kept, %d failure(s)", len(c.kept), len(c.errs)), Body: body}); err != nil {
		fmt.Fprintf(c.Err, "clean: no letter to the coordinator: %v\n", err)
		return
	}
	os.WriteFile(mark, []byte(sum+"\n"), 0o644)
}

// saved reports, with a nil error, that nothing is lost with p: it can all be read, nothing is mounted
// in it, its git working copies are clean, and every commit of its repositories and of what is checked
// out is on a remote-tracking branch. Anything git cannot answer for is an error. linked are the
// worktrees in p.
func saved(p string) (linked []string, err error) {
	if err := mounted(p); err != nil {
		return nil, err
	}
	err = filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch err := gitDir(q); {
			case err == nil: // a repository's .git, a bare one, a submodule's under .git/modules
				if err := pushed(q, "--git-dir="+q, "--all"); err != nil {
					return err
				}
				if err := noWorktreeBeyond(q, p); err != nil {
					return err
				}
			case !errors.Is(err, fs.ErrNotExist):
				return err
			}
		}
		if d.Name() != ".git" {
			return nil
		}
		w := filepath.Dir(q)
		out, err := git(w, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
		if err != nil {
			return fmt.Errorf("%s: git status failed: %v", w, err)
		}
		if out != "" {
			return fmt.Errorf("%s: %d uncommitted change(s)", w, strings.Count(out, "\n")+1)
		}
		out, err = git(w, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
		if err != nil {
			return fmt.Errorf("%s: %v", w, err)
		}
		// A linked worktree answers for what it has checked out, a repository or a submodule for all it has.
		own, common, _ := strings.Cut(out, "\n")
		// A paused rebase or merge may hold changes set aside with --autostash, which no ref names.
		for _, n := range []string{"rebase-merge", "rebase-apply", "MERGE_AUTOSTASH"} {
			if exists(filepath.Join(own, n)) {
				return fmt.Errorf("%s: a rebase or merge is under way", w)
			}
		}
		if own != common {
			linked = append(linked, w)
			return pushed(w, "HEAD")
		}
		return pushed(w, "--all")
	})
	return linked, err
}

// gitDir is nil for a directory that is a git repository's own: a .git, or a bare one.
func gitDir(p string) error {
	for _, n := range []string{"HEAD", "objects"} {
		if _, err := os.Lstat(filepath.Join(p, n)); err != nil {
			return err
		}
	}
	return nil
}

// pushed is nil when every commit rev names (--all: refs, stash and the HEAD of every worktree) is on a
// remote-tracking branch.
func pushed(dir string, rev ...string) error {
	args := append([]string{"rev-list", "--max-count=1"}, rev...)
	if g := rev[0]; strings.HasPrefix(g, "--git-dir=") {
		args = append([]string{g, "rev-list", "--max-count=1"}, rev[1:]...)
	}
	out, err := git(dir, append(args, "--not", "--remotes")...)
	if err != nil {
		return fmt.Errorf("%s: git rev-list failed: %v", dir, err)
	}
	if out != "" {
		return fmt.Errorf("%s: commits that are on no remote", dir)
	}
	return nil
}

// noWorktreeBeyond refuses a repository that has a worktree outside p, which would lose it.
func noWorktreeBeyond(repo, p string) error {
	out, err := git(repo, "--git-dir="+repo, "worktree", "list", "--porcelain")
	if err != nil {
		return fmt.Errorf("%s: git worktree list failed: %v", repo, err)
	}
	for _, l := range strings.Split(out, "\n") {
		w, ok := strings.CutPrefix(l, "worktree ")
		if ok && exists(w) && !within(w, p) {
			return fmt.Errorf("%s: it has a worktree at %s", repo, w)
		}
	}
	return nil
}

// mounted refuses p when something is mounted at or below it: a removal would empty what is mounted.
func mounted(p string) error {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	p = realPath(p)
	plain := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 4 {
			// Compared as text: the kernel gives real paths, and asking for one of a dead mount hangs.
			if at := plain.Replace(f[4]); at == p || strings.HasPrefix(at, p+"/") {
				return fmt.Errorf("something is mounted at %s", at)
			}
		}
	}
	return nil
}

// within reports whether p is dir or below it.
func within(p, dir string) bool {
	p, dir = realPath(p), realPath(dir)
	return p == dir || strings.HasPrefix(p, dir+"/")
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// removeWorktree has git remove a linked worktree. Without --force: git looks for changes once more.
func removeWorktree(p string) error {
	common, err := git(p, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err == nil {
		_, err = git(filepath.Dir(p), "--git-dir="+common, "worktree", "remove", p)
	}
	return err
}

// gitLimit is how long one git command may take.
var gitLimit = 5 * time.Minute

// git runs git in dir, without the repository's hooks and without writing its index for a mere look.
func git(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second // a child of git's that hangs still holds the pipe
	// A GIT_DIR of the caller would answer for another repository.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	out, err := cmd.Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		first, _, _ := strings.Cut(strings.TrimSpace(string(ee.Stderr)), "\n")
		err = errors.New(cmp.Or(first, err.Error()))
	}
	return strings.TrimRight(string(out), "\n"), err
}

func plainFile(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// eachFile visits p and everything below it, no link followed.
func eachFile(p string, visit func(fs.FileInfo)) {
	filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if d != nil {
			if fi, err := d.Info(); err == nil {
				visit(fi)
			}
		}
		return nil
	})
}

// treeSize is what p takes on the disk, as du counts it.
func treeSize(p string) (n int64) {
	eachFile(p, func(fi fs.FileInfo) { n += diskSize(fi) })
	return n
}

func diskSize(fi fs.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Blocks * 512
	}
	return fi.Size()
}

// newest is the last change of p or anything below it.
func newest(p string) (t time.Time) {
	eachFile(p, func(fi fs.FileInfo) {
		if fi.ModTime().After(t) {
			t = fi.ModTime()
		}
	})
	return t
}

func humanSize(n int64) string {
	f, units := float64(n), []string{"B", "K", "M", "G", "T"}
	i := 0
	for ; f >= 1024 && i < len(units)-1; i++ {
		f /= 1024
	}
	if i == 0 {
		return fmt.Sprintf("%dB", n)
	}
	return fmt.Sprintf("%.1f%s", f, units[i])
}
