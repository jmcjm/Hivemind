// Package clean is the swarm's retention (hive clean, run daily by a timer) and the disk check the
// sweep and clean share.
//
// The swarm's data grows without bound: a drone's worktree copies, build output, test evidence and
// temp files stay on disk long after the drone is gone. Reports are what is worth keeping, and only
// for a while. The rules:
//
//	dead drone   everything but report.md, brief.md, meta.json (and the empty .killed/.mute/.sweep-*
//	             markers the sweep reads) goes at once; the whole directory once its report is older
//	             than HIVE_CLEAN_REPORT_DAYS (30)
//	tmp/         entries of dead drones (the recorded temp dir, or a name that is the drone's name or
//	             starts with it plus . - _) at once; the rest once nothing in them is newer than
//	             HIVE_CLEAN_TMP_DAYS (7), except the coordinator's *.sh.txt and *.py
//	archive/     tarballs are reduced to the reports they hold; then the drone rule above
//	worktrees    <drone> or <drone>-* under HIVE_CLEAN_WORKTREES of a dead drone: removed with git
//	             worktree remove (never --force) when clean, untracked files counted, otherwise kept
//	             and named in a letter. Without
//	             HIVE_CLEAN_WORKTREES set no worktree is looked at.
//
// A living drone (any state but dead) and everything that matches its name is never touched.
// Without a reachable herdr server nothing reads as dead, as in prune.
package clean

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// Mailer delivers a letter to the default front's coordinator as sender from, kind sweep; it
// reports whether the letter reached the mailbox.
type Mailer func(ctx context.Context, from, subject, body string) bool

// Cleaner runs one retention pass.
type Cleaner struct {
	Cfg     *config.Config
	Machine paths.Machine
	Herdr   herdr.Client
	Mail    Mailer
	Out     io.Writer
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Fstrim trims the root filesystem after a large removal; sudo -n fstrim / when nil.
	Fstrim func(ctx context.Context) error

	dry          bool
	rdays, tdays int
	repCut       float64
	tmpCut       float64
	freed        int64
	errs         []string
	kept         []string
}

// Options of a pass.
type Options struct {
	DryRun bool
	// Timer: what the daily timer does, decided by HIVE_CLEAN_TIMER (on, dry-run or off).
	Timer bool
}

// ErrFailed is returned when the pass could not start.
var ErrFailed = errors.New("clean: the retention pass failed")

var (
	nameRE   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	markerRE = regexp.MustCompile(`^\.(killed|mute|sweep-[A-Za-z0-9_-]+)$`)
	memberRE = regexp.MustCompile(`^(?:[a-z][a-z0-9_-]*/)?drones/[a-z][a-z0-9_-]{0,31}/(?:report\.md|brief\.md|meta\.json)$`)
	keep     = []string{"report.md", "brief.md", "meta.json"}
)

func (c *Cleaner) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

type inv struct {
	front, name, state, tmp string
}

// Run is `hive clean [--dry-run] [--timer]`.
func (c *Cleaner) Run(ctx context.Context, o Options) error {
	c.dry = o.DryRun
	if err := c.Cfg.LoadErr; err != nil && !c.dry {
		// HIVE_CLEAN_TIMER=dry-run or off, or a longer retention, may be what could not be read.
		fmt.Fprintf(c.Cfg.Warn, "clean: %s could not be read (%v) — dry run\n", config.FileName, err)
		c.dry = true
	}
	if o.Timer {
		switch v := c.Cfg.String("HIVE_CLEAN_TIMER", "on"); v {
		case "on":
		case "dry-run":
			c.dry = true
		case "off":
			fmt.Fprintln(c.Out, "clean: HIVE_CLEAN_TIMER=off — nothing done")
			c.DiskCheck(ctx, false)
			return nil
		default:
			fmt.Fprintf(c.Cfg.Warn, "clean: HIVE_CLEAN_TIMER='%s' is not on, dry-run or off — dry run\n", v)
			c.dry = true
		}
	}
	c.rdays = c.Cfg.Days("HIVE_CLEAN_REPORT_DAYS", 30)
	c.tdays = c.Cfg.Days("HIVE_CLEAN_TMP_DAYS", 7)
	now := float64(c.now().UnixNano()) / 1e9
	c.repCut = now - float64(c.rdays)*86400
	c.tmpCut = now - float64(c.tdays)*86400

	up := c.Herdr.Reachable(ctx)
	if !up {
		fmt.Fprintln(c.Out, "clean: herdr server unreachable — every drone counts as alive; only the archive and old temp files are cleaned")
	}
	var drones []inv
	for _, fn := range c.Machine.FrontNames() {
		f := c.Machine.Front(fn)
		for _, n := range droneDirs(f) {
			st := "unknown"
			if up {
				st = drone.State(ctx, c.Herdr, f, n)
			}
			t, _ := drone.Tmp(c.Machine, f, n)
			if nameRE.MatchString(n) {
				drones = append(drones, inv{f.Dir, n, st, t})
			}
		}
	}
	c.pass(drones)

	if c.dry {
		c.DiskCheck(ctx, true)
		return nil
	}
	// Deleted blocks reach a thin-provisioned disk only when trimmed: on a VM image the host gets
	// nothing back without it.
	if c.freed > 1<<30 {
		trim := c.Fstrim
		if trim == nil {
			trim = func(ctx context.Context) error {
				return exec.CommandContext(ctx, "sudo", "-n", "fstrim", "/").Run()
			}
		}
		if trim(ctx) == nil {
			fmt.Fprintln(c.Out, "clean: fstrim /")
		} else {
			fmt.Fprintln(c.Out, "clean: fstrim / skipped (no passwordless sudo)")
		}
	}
	c.letter(ctx)
	c.DiskCheck(ctx, false)
	return nil
}

// letter tells the coordinator about worktrees kept and removals that failed. The same worktrees
// stay day after day: the letter goes when the list changes (.clean-kept holds a hash of the
// last one) or something failed.
func (c *Cleaner) letter(ctx context.Context) {
	seen := filepath.Join(c.Machine.Dir, ".clean-kept")
	kept := strings.Join(c.kept, "\n")
	errs := strings.Join(c.errs, "\n")
	h := sha256.Sum256([]byte(kept + "\n"))
	sum := hex.EncodeToString(h[:])[:16]
	if kept == "" {
		os.Remove(seen)
	}
	if kept != "" && readTrimmed(seen) == sum && errs == "" {
		kept = ""
	}
	if kept == "" && errs == "" {
		return
	}
	body := ""
	if kept != "" {
		body += "Worktrees of dead drones left in place (commit or drop the changes, then remove them by hand):\n" + kept + "\n"
	}
	if errs != "" {
		body += "Failed:\n" + errs + "\n"
	}
	if c.Mail(ctx, "clean", "clean: worktrees kept or failures", body) {
		if kept != "" {
			os.WriteFile(seen, []byte(sum+"\n"), 0o666)
		}
		return
	}
	fmt.Fprintln(c.Out, "clean: letter to the coordinator NOT delivered")
}

// droneDirs lists F/drones/*/ as the shell glob did: entries not starting with a dot that are
// directories or links to directories, in name order.
func droneDirs(f paths.Front) []string {
	entries, err := os.ReadDir(f.Drones)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if fi, err := os.Stat(filepath.Join(f.Drones, e.Name())); err == nil && fi.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func (c *Cleaner) pass(drones []inv) {
	live, dead := map[string]bool{}, map[string]bool{}
	liveTmp, deadTmp := map[string]bool{}, map[string]bool{}
	for _, d := range drones {
		if d.state != "dead" {
			live[d.name] = true
			if d.tmp != "" {
				liveTmp[realpath(d.tmp)] = true
			}
		}
	}
	for _, d := range drones {
		if d.state == "dead" {
			if !live[d.name] {
				dead[d.name] = true
			}
			if d.tmp != "" {
				deadTmp[realpath(d.tmp)] = true
			}
		}
	}
	owners := func(entry, seps string) (l, dd []string) {
		for n := range live {
			if owns(n, entry, seps) {
				l = append(l, n)
			}
		}
		for n := range dead {
			if owns(n, entry, seps) {
				dd = append(dd, n)
			}
		}
		sort.Strings(dd)
		return
	}

	// 1. dead drones
	for _, d := range drones {
		if d.state != "dead" || live[d.name] {
			continue
		}
		p := filepath.Join(d.front, "drones", d.name)
		if !isDir(p) {
			continue
		}
		c.engineCleanup(p, d.name)
		c.droneDir(p, "dead drone "+d.name, true)
	}

	// 2. temp files
	tmp := filepath.Join(c.Machine.Dir, "tmp")
	if isDir(tmp) {
		for _, e := range listDir(tmp) {
			p := filepath.Join(tmp, e)
			if strings.HasSuffix(e, ".sh.txt") || strings.HasSuffix(e, ".py") {
				continue // the coordinator's scripts
			}
			rp := p
			if !isLink(p) {
				rp = realpath(p)
			}
			l, dd := owners(e, ".-_")
			if liveTmp[rp] || len(l) > 0 {
				continue
			}
			if deadTmp[rp] || len(dd) > 0 {
				who := strings.Join(dd, ", ")
				if who == "" {
					who = "?"
				}
				c.remove(p, "temp of dead drone "+who)
			} else if newest(p) < c.tmpCut {
				c.remove(p, fmt.Sprintf("temp older than %d days", c.tdays))
			}
		}
	}

	// 3. archives
	fronts := []string{c.Machine.Dir}
	fdir := filepath.Join(c.Machine.Dir, "fronts")
	if isDir(fdir) {
		var named []string
		for _, f := range listDir(fdir) {
			if isDir(filepath.Join(fdir, f)) {
				named = append(named, filepath.Join(fdir, f))
			}
		}
		sort.Strings(named)
		fronts = append(fronts, named...)
	}
	for _, front := range fronts {
		adir := filepath.Join(front, "archive")
		if !isDir(adir) {
			continue
		}
		for _, e := range listDir(adir) {
			p := filepath.Join(adir, e)
			if strings.HasSuffix(e, ".tar.gz") && isFile(p) && !isLink(p) {
				c.reduce(p, strings.TrimSuffix(p, ".tar.gz"))
			}
		}
		for _, e := range listDir(adir) {
			p := filepath.Join(adir, e)
			if isDir(p) {
				c.archiveTree(p, "archive "+e)
			}
		}
	}

	// 4. worktrees of dead drones
	root, _ := c.Cfg.Get("HIVE_CLEAN_WORKTREES")
	if root != "" && isDir(root) {
		for _, e := range listDir(root) {
			p := filepath.Join(root, e)
			if !isDir(p) {
				continue
			}
			l, dd := owners(e, "-")
			if len(l) > 0 || len(dd) == 0 {
				continue
			}
			c.worktree(p, strings.Join(dd, ", "))
		}
	}

	for _, k := range c.kept {
		fmt.Fprintf(c.Out, "clean: kept %s\n", k)
	}
	verb := "freed"
	if c.dry {
		verb = "would free"
	}
	fmt.Fprintf(c.Out, "clean: %s %s (reports kept %d days, temp files %d days)\n", verb, Human(c.freed), c.rdays, c.tdays)
}

func owns(n, entry, seps string) bool {
	if entry == n {
		return true
	}
	for _, s := range seps {
		if strings.HasPrefix(entry, n+string(s)) {
			return true
		}
	}
	return false
}

// remove deletes p (recursively for a directory, never following a link) and prints the line.
func (c *Cleaner) remove(p, why string) bool {
	n := size(p)
	verb := "removed"
	if c.dry {
		verb = "would remove"
	}
	fmt.Fprintf(c.Out, "clean: %s %7s  %s  (%s)\n", verb, Human(n), p, why)
	if c.dry {
		c.freed += n
		return true
	}
	var err error
	switch {
	case !paths.Component(filepath.Base(p)) || c.Machine.Protected(p):
		err = fmt.Errorf("%w: %s", paths.ErrProtected, p)
	case isDir(p):
		err = c.removeTree(p)
	default:
		err = os.Remove(p)
	}
	if err != nil {
		c.errs = append(c.errs, fmt.Sprintf("%s: %s", p, errText(err)))
		fmt.Fprintf(c.Out, "clean: FAILED %s: %s\n", p, errText(err))
		return false
	}
	c.freed += n
	return true
}

// removeTree removes a directory tree. Read-only directories (package caches, extracted
// tarballs) refuse their entries' removal: they are made writable and the removal tried again.
func (c *Cleaner) removeTree(p string) error {
	if err := c.Machine.RemovePath(p); err == nil || errors.Is(err, paths.ErrProtected) {
		return err
	}
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			os.Chmod(q, 0o700)
		}
		return nil
	})
	return c.Machine.RemovePath(p)
}

// reportAge is the mtime retention counts from: the report, else the newest of brief and meta;
// ok is false when the directory holds none of the three.
func reportAge(d string) (float64, bool) {
	if fi, err := os.Lstat(filepath.Join(d, "report.md")); err == nil && isFile(filepath.Join(d, "report.md")) {
		return mtime(fi), true
	}
	var best float64
	found := false
	for _, k := range keep {
		p := filepath.Join(d, k)
		if !isFile(p) {
			continue
		}
		if fi, err := os.Lstat(p); err == nil {
			if t := mtime(fi); !found || t > best {
				best = t
			}
			found = true
		}
	}
	return best, found
}

// engineCleanup removes what a dead drone's engine staged outside its directory (engine.Cleaner),
// as kill and prune do: a drone that died without either leaves it behind otherwise.
func (c *Cleaner) engineCleanup(d, name string) {
	if c.dry {
		return
	}
	m, err := drone.LoadMeta(filepath.Join(d, "meta.json"))
	if err != nil {
		return
	}
	eng, err := engine.ForMeta(m)
	if err != nil {
		return
	}
	if cl, ok := eng.(engine.Cleaner); ok {
		if err := cl.Cleanup(context.Background(), m); err != nil {
			c.errs = append(c.errs, fmt.Sprintf("dead drone %s: %s left files behind: %s", name, eng.Name(), err))
		}
	}
}

// droneDir applies the dead-drone rule: the whole directory once its report is too old (or it
// holds none of the three files), otherwise everything but the three files and, with markers, the
// sweep's markers.
func (c *Cleaner) droneDir(d, label string, markers bool) {
	age, ok := reportAge(d)
	if !ok {
		c.remove(d, label+": no report, brief or meta")
		return
	}
	if age < c.repCut {
		c.remove(d, fmt.Sprintf("%s: report older than %d days", label, c.rdays))
		return
	}
	entries, err := os.ReadDir(d)
	if err != nil {
		c.errs = append(c.errs, fmt.Sprintf("%s: %s", d, errText(err)))
		return
	}
	for _, e := range entries {
		n := e.Name()
		if isKeep(n) && isFile(filepath.Join(d, n)) {
			continue
		}
		if markers && markerRE.MatchString(n) {
			continue
		}
		c.remove(filepath.Join(d, n), label+": not a report")
	}
}

func isKeep(n string) bool { return n == keep[0] || n == keep[1] || n == keep[2] }

// reduce extracts the reports, briefs and metas of a kill/prune tarball into target, next to it,
// then removes the tarball. A tarball that cannot be read is kept and reported.
func (c *Cleaner) reduce(tb, target string) {
	n := size(tb)
	if c.dry {
		fmt.Fprintf(c.Out, "clean: would reduce %7s  %s  to the reports it holds, in %s/\n", Human(n), tb, target)
		c.freed += n
		return
	}
	dest, err := extract(tb, target)
	if err != nil {
		c.errs = append(c.errs, fmt.Sprintf("%s: %s (tarball kept)", tb, err))
		fmt.Fprintf(c.Out, "clean: FAILED to read %s: %s — kept\n", tb, err)
		return
	}
	os.Remove(tb)
	c.freed += n
	fmt.Fprintf(c.Out, "clean: reduced %7s  %s  to its reports in %s/\n", Human(n), tb, dest)
}

// extract unpacks the report members of tb into a fresh private directory next to target, then
// publishes that directory as target (target-2, -3, … when that name is taken) with a rename. No
// file is ever written through a path that existed before: a link planted under target cannot
// redirect a write. It returns the directory the reports landed in.
func extract(tb, target string) (string, error) {
	f, err := os.Open(tb)
	if err != nil {
		return "", errors.New(errText(err))
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	tmp, err := os.MkdirTemp(filepath.Dir(target), "."+filepath.Base(target)+".part-")
	if err != nil {
		return "", errors.New(errText(err))
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(tmp)
		}
	}()
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if !(h.Typeflag == tar.TypeReg || h.Typeflag == tar.TypeCont) || !memberRE.MatchString(h.Name) {
			continue
		}
		dest := filepath.Join(tmp, h.Name)
		if err := os.MkdirAll(filepath.Dir(dest), 0o777); err != nil {
			return "", errors.New(errText(err))
		}
		out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o666)
		if err != nil {
			return "", errors.New(errText(err))
		}
		_, err = io.Copy(out, tr)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return "", err
		}
		os.Chtimes(dest, h.ModTime, h.ModTime)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", errors.New(errText(err))
	}
	for i := 1; i < 100; i++ {
		dest := target
		if i > 1 {
			dest = fmt.Sprintf("%s-%d", target, i)
		}
		if _, err := os.Lstat(dest); err == nil {
			continue
		}
		// rename(2) replaces at most an empty directory: never a file, a link or a tree.
		if err := os.Rename(tmp, dest); err == nil {
			done = true
			return dest, nil
		}
	}
	return "", fmt.Errorf("no free directory name for %s", target)
}

// archiveTree walks an unpacked archive: drone directories get the drone rule, anything else
// goes; a directory left empty is removed.
func (c *Cleaner) archiveTree(d, label string) {
	entries, err := os.ReadDir(d)
	if err != nil {
		c.errs = append(c.errs, fmt.Sprintf("%s: %s", d, errText(err)))
		return
	}
	for _, e := range entries {
		p := filepath.Join(d, e.Name())
		switch {
		case filepath.Base(d) == "drones" && isDir(p) && nameRE.MatchString(e.Name()):
			c.droneDir(p, label+" "+e.Name(), false)
		case isDir(p):
			c.archiveTree(p, label)
		default:
			c.remove(p, label+": not a report")
		}
	}
	if !c.dry {
		if rest, err := os.ReadDir(d); err == nil && len(rest) == 0 {
			os.Remove(d)
		}
	}
}

// worktree removes the linked git worktree p of dead drone(s) who when it holds nothing
// uncommitted; otherwise it is kept and named in the coordinator's letter.
func (c *Cleaner) worktree(p, who string) {
	if !isFile(filepath.Join(p, ".git")) {
		c.kept = append(c.kept, fmt.Sprintf("%s (dead drone %s): not a linked git worktree, left alone", p, who))
		return
	}
	// Untracked files are asked for explicitly: status.showUntrackedFiles=no would hide a dead
	// drone's new, never-added source files, and they would go with the worktree.
	out, errOut, err := git(120*time.Second, "-C", p, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			c.kept = append(c.kept, fmt.Sprintf("%s (dead drone %s): git status failed: %s", p, who, cut(strings.TrimSpace(errOut), 200)))
		} else {
			c.kept = append(c.kept, fmt.Sprintf("%s (dead drone %s): git status failed: %s", p, who, err))
		}
		return
	}
	changes := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" {
			changes++
		}
	}
	if changes > 0 {
		c.kept = append(c.kept, fmt.Sprintf("%s (dead drone %s): %d uncommitted change(s), kept", p, who, changes))
		return
	}
	n := size(p)
	if c.dry {
		fmt.Fprintf(c.Out, "clean: would remove %7s  %s  (worktree of dead drone %s, nothing uncommitted)\n", Human(n), p, who)
		c.freed += n
		return
	}
	common, _, _ := git(120*time.Second, "-C", p, "rev-parse", "--path-format=absolute", "--git-common-dir")
	common = strings.TrimSpace(common)
	msg := "no git common dir"
	ok := false
	if common != "" {
		// Without --force: git checks once more, at removal time, and refuses a worktree that
		// got changes since the status above.
		_, e, err := git(300*time.Second, "--git-dir", common, "worktree", "remove", p)
		ok = err == nil
		msg = strings.TrimSpace(e)
	}
	if !ok {
		msg = cut(msg, 200)
		c.errs = append(c.errs, fmt.Sprintf("%s: git worktree remove failed: %s", p, msg))
		fmt.Fprintf(c.Out, "clean: FAILED %s: %s\n", p, msg)
		return
	}
	c.freed += n
	fmt.Fprintf(c.Out, "clean: removed %7s  %s  (worktree of dead drone %s, nothing uncommitted)\n", Human(n), p, who)
}

func git(limit time.Duration, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	var o, e strings.Builder
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Stdout, cmd.Stderr = &o, &e
	err = cmd.Run()
	return o.String(), e.String(), err
}

// cut is Python's s[:n] on a str: the first n characters.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// Human is the size as clean prints it: bytes whole, then K, M, G with one decimal (1024-based).
func Human(n int64) string {
	f := float64(n)
	for _, unit := range []string{"B", "K", "M", "G"} {
		if f < 1024 || unit == "G" {
			if unit == "B" {
				return fmt.Sprintf("%.0f%s", f, unit)
			}
			return fmt.Sprintf("%.1f%s", f, unit)
		}
		f /= 1024
	}
	return ""
}

// errText is an OS error as Python printed it: "[Errno N] <strerror>: '<path>'".
func errText(err error) string {
	var pe *fs.PathError
	var le *os.LinkError
	var errno syscall.Errno
	switch {
	case errors.As(err, &pe) && errors.As(pe.Err, &errno):
		return fmt.Sprintf("[Errno %d] %s: '%s'", int(errno), strerror(errno), pe.Path)
	case errors.As(err, &le) && errors.As(le.Err, &errno):
		return fmt.Sprintf("[Errno %d] %s: '%s' -> '%s'", int(errno), strerror(errno), le.Old, le.New)
	}
	return err.Error()
}

// strerror is the C library's message: Go's text with a capital first letter.
func strerror(e syscall.Errno) string {
	s := e.Error()
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// walkSizes visits p and everything under it, links never followed.
func walk(p string, visit func(fi fs.FileInfo)) {
	fi, err := os.Lstat(p)
	if err != nil {
		return
	}
	visit(fi)
	if !fi.IsDir() {
		return
	}
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() && q != p {
				return fs.SkipDir
			}
			return nil
		}
		if q == p {
			return nil
		}
		if i, err := d.Info(); err == nil {
			visit(i)
		}
		return nil
	})
}

// size is the disk usage of p: allocated blocks, as du counts them.
func size(p string) int64 {
	var n int64
	walk(p, func(fi fs.FileInfo) {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			n += st.Blocks * 512
		}
	})
	return n
}

// newest is the latest mtime of p and everything under it, 0 when p is gone.
func newest(p string) float64 {
	var t float64
	walk(p, func(fi fs.FileInfo) {
		if m := mtime(fi); m > t {
			t = m
		}
	})
	return t
}

func mtime(fi fs.FileInfo) float64 { return float64(fi.ModTime().UnixNano()) / 1e9 }

func isDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

// isFile follows links, as Python's os.path.isfile.
func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

func isLink(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode()&fs.ModeSymlink != 0
}

// listDir is the sorted names of a directory, nothing when it cannot be read.
func listDir(d string) []string {
	entries, err := os.ReadDir(d)
	if err != nil {
		return nil
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return out
}

// realpath resolves links as far as they exist, as Python's os.path.realpath (which does not
// fail on a missing path).
func realpath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	dir, base := filepath.Split(filepath.Clean(p))
	if dir == "" || dir == p {
		return filepath.Clean(p)
	}
	return filepath.Join(realpath(filepath.Clean(dir)), base)
}

func readTrimmed(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}
