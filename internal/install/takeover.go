package install

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/gate"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// The takeover of the classic hive's data, a step of hc-hive install: what the machine and the owner have in
// ~/.herdr-hive (the gate, accounts, boundary blocks, settings, style files, plugins and their state) is copied
// to ~/.hc-hive, and the old directory gets another name. Until then hc-hive reads it where it is
// (internal/hc/hive/shared.go), and shares its gate with whatever else runs on the machine.
//
// It happens when nothing of the classic hive is installed any more, and again when something writes the old
// directory anew. Everything is copied before the rename, so an install that is killed is finished by the next
// one, and going back is the rename back.

// The two directories under the home directory.
const (
	hcDirName      = ".hc-hive"
	classicDirName = ".herdr-hive"
)

// takenDirs and takenFiles are what is copied, where ~/.hc-hive does not have it, with whatever else in the
// old directory a setting names. The classic drones, their mail and archives stay in the retired directory.
var (
	takenFiles = []string{"accounts.conf", "usage-cache.json", "slack-watch.conf", "slack-watch-last.txt"}
	takenDirs  = []string{"rules", "text", "coord", "plugins/bin", "clickup", "slack-watch", "slack"}
	// pathFiles are the copied settings in which a path into the old directory is changed to the new one.
	pathFiles = []string{"clickup/config", "slack-watch.conf"}
)

// tmpPrefix names the temporary files of a takeover, so that the next one can remove those of a killed one.
const tmpPrefix = ".hc-takeover."

// goneKeys are the settings of the classic hive alone.
var goneKeys = regexp.MustCompile(`^HIVE_(DRONE_LAYOUT|WAKE_TTL|UNWATCHED_GRACE|MAIL_OVERDUE_BUSY|WATCH_[A-Z_]+|SWEEP_NOSCAN|SWEEP_AUTOUNBLOCK|DISK_[A-Z_]+|COORD_PANE|MACHINE)$`)

var (
	confLine   = regexp.MustCompile(`^\s*(HIVE_[A-Z0-9_]+)=(.*)$`)
	hiveInText = regexp.MustCompile("(^|[\\s`'\"(])hive (spawn|say|send|inbox|status|task|report|kill|revive|coord|coord-start|gate|ct|fronts?|move|peek|accounts|ctx|wait)\\b")
	// hiveUnit is a unit's line that runs the classic hive, hiveHook the command of one of its hooks in the
	// text of a settings.json.
	hiveUnit = regexp.MustCompile(`(?m)^\s*ExecStart\s*=.*(skills/hivemind|\.local/bin)/hive(["'\s]|$)`)
	hiveHook = regexp.MustCompile(`(skills/hivemind|\.local/bin)/hive\\?["']?\s+hook\s|["'\s]hive hook\s|skills/hivemind/(coord|drone)-[a-z-]+\.sh`)
	// swarmDirs are the drones, mail and archives of a swarm, which are never copied; the directories of the
	// fronts hold them.
	swarmDirs = regexp.MustCompile(`^(fronts/[^/]+/)?(drones|mail|archive)(/|$)|^fronts(/[^/]+)?$`)
)

// classicDir is ~/.herdr-hive, when it is a directory hc-hive reads and could take over: not when
// HIVE_SHARED_DIR names another place, or when a link makes it more than that. why says so.
func (r *run) classicDir() (old, own string, ok bool, why string, err error) {
	old, own = filepath.Join(r.Home, classicDirName), filepath.Join(r.Home, hcDirName)
	if r.getenv("HIVE_SHARED_DIR") != "" {
		return old, own, false, "", nil // the owner named the place
	}
	fi, err := os.Lstat(old)
	if errors.Is(err, fs.ErrNotExist) {
		return old, own, false, "", nil
	}
	if err != nil {
		return old, own, false, "", err
	}
	if !fi.IsDir() {
		return old, own, false, old + " is no directory of its own", nil
	}
	if a, err := filepath.EvalSymlinks(own); err == nil {
		if b, err := filepath.EvalSymlinks(old); err == nil && within(a, b) {
			return old, own, false, own + " is a link to it or into it", nil
		}
	}
	return old, own, true, "", nil
}

// within reports whether path is dir or below it.
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, "/")+"/")
}

// WarnClassicDir tells, before a coordinator starts, that ~/.herdr-hive is there although nothing of the
// classic hive is installed: a dotfile manager writes it, and what it writes mostly has no effect.
func WarnClassicDir(o Options) {
	r := &run{Options: &o}
	if r.Home == "" {
		return
	}
	old, own, ok, _, err := r.classicDir()
	if err != nil || !ok || len(r.classicLeft()) > 0 || !hasGateOrData(old) {
		return
	}
	r.warn("%s is there, but the classic hive is not: what %s has itself counts, not the file there. Move what you still change there, then run hc-hive install", old, own)
}

// TakeOver runs the takeover for the home directory of o, which reads Home, Getenv, Out, Err and Now. It
// changes nothing while something of the classic hive is there, and says what.
func TakeOver(o Options) error {
	r := &run{Options: &o}
	if r.Home == "" {
		return errors.New("no home directory")
	}
	old, own, ok, why, err := r.classicDir()
	if why != "" {
		r.warn("the data in %s is not taken over: %s", old, why)
	}
	if err != nil || !ok {
		return err
	}
	if left := r.classicLeft(); len(left) > 0 {
		r.ok("the classic hive is still installed: its data stays in %s, and both use the gate there", old)
		for _, l := range left {
			r.ok("  %s", l)
		}
		return nil
	}
	if !hasGateOrData(old) {
		r.warn("%s has nothing hc-hive reads: left as it is", old)
		return nil
	}
	if err := os.MkdirAll(own, 0o755); err != nil {
		return err
	}
	// The gate in force stands still meanwhile. An old directory without a gate gets none: a lock file there
	// would be one to everybody else, and hide the windows open in the new place.
	hasGate := gate.In(old)
	dirs := []string{own}
	if hasGate {
		dirs = []string{old, own}
	}
	for _, d := range dirs {
		unlock, err := lock.Flock(filepath.Join(d, ".gate-lock"), 10*time.Second)
		if err != nil {
			return fmt.Errorf("cannot take over %s: the gate in %s is locked: %v", old, d, err)
		}
		defer unlock()
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}

	stamp := old + ".retired-" + now().Format("20060102-150405")
	retired := stamp
	for i := 2; ; i++ { // two in one second
		if _, err := os.Lstat(retired); err != nil {
			break
		}
		retired = fmt.Sprintf("%s-%d", stamp, i)
	}

	t := &taking{run: r, old: old, own: own, retired: retired, done: map[string]bool{}}
	for _, rel := range pathFiles {
		t.ownPaths(rel)
	}
	for _, rel := range slices.Concat(takenFiles, takenDirs) {
		t.take(rel)
	}
	fronts, _ := filepath.Glob(filepath.Join(old, "fronts", "*", "description"))
	for _, f := range fronts {
		rel, _ := filepath.Rel(old, f)
		t.take(rel)
	}
	t.settings()
	if t.err != nil {
		return fmt.Errorf("cannot take over %s: %v — nothing changed there, install again", old, t.err)
	}
	t.leftovers()
	// The gate last: from the moment its files are gone from here, everybody goes to the new place.
	if hasGate {
		if err := t.gate(); err != nil {
			return fmt.Errorf("cannot take over the gate: %v", err)
		}
	}
	if err := os.Rename(old, t.retired); err != nil {
		return err
	}
	for _, s := range t.said {
		r.ok("%s", s)
	}
	r.ok("the classic hive's data is taken over into %s", own)
	if isDir(filepath.Join(t.retired, "drones")) || isDir(filepath.Join(t.retired, "mail")) {
		r.ok("  the old directory is %s, with the classic drones, mail and archives: delete it when nothing in it is needed", t.retired)
		back := "back to the classic hive: "
		if prev := filepath.Join(r.BinDir(), "hc-hive.prev"); isFile(prev) {
			back = "back to an older hc-hive: hc-hive.prev install, after "
		}
		r.ok("  %smv %s %s", back, t.retired, old)
	} else {
		r.ok("  the old directory is %s: delete it when nothing in it is needed", t.retired)
	}
	for _, w := range t.warned {
		r.warn("%s", w)
	}
	return nil
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// classicLeft names what of the classic hive is still installed.
func (r *run) classicLeft() (left []string) {
	for _, p := range []string{filepath.Join(r.BinDir(), "hive"), filepath.Join(r.Home, ".claude", "skills", "hivemind", "hive")} {
		if _, err := os.Lstat(p); err == nil {
			left = append(left, p)
		}
	}
	services, _ := filepath.Glob(filepath.Join(r.unitDir(), "*.service"))
	for _, s := range services {
		if b, _ := os.ReadFile(s); hiveUnit.Match(b) {
			left = append(left, s+" (runs the classic hive)")
		}
	}
	return left
}

func hasGateOrData(dir string) bool {
	if gate.In(dir) {
		return true
	}
	for _, n := range slices.Concat([]string{config.FileName}, takenFiles, takenDirs) {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
}

// taking is one takeover: err is its first failure, after which nothing more is copied.
type taking struct {
	*run
	old, own, retired string
	done              map[string]bool // what was looked at, relative to old
	stage             string          // where rules/ is put together, "" for its own place
	said, warned      []string
	err               error
}

// to is where rel goes.
func (t *taking) to(rel string) string {
	if t.stage != "" && (rel == "rules" || strings.HasPrefix(rel, "rules/")) {
		return t.stage + strings.TrimPrefix(rel, "rules")
	}
	return filepath.Join(t.own, rel)
}

func (t *taking) warnf(format string, a ...any) {
	t.warned = append(t.warned, fmt.Sprintf(format, a...))
}

// leftovers warns of what the takeover leaves to the owner.
func (t *taking) leftovers() {
	if _, err := os.Stat(filepath.Join(t.old, "coord-settings.local.json")); err == nil {
		t.warnf("coord-settings.local.json is not taken over: hc-hive has nothing like it")
	}
	for _, dir := range []string{".claude", ".claude-*"} {
		files, _ := filepath.Glob(filepath.Join(t.Home, dir, "settings*.json"))
		for _, f := range files {
			if b, _ := os.ReadFile(f); hiveHook.Match(b) {
				t.warnf("%s still runs hooks of the classic hive: take them out", f)
			}
		}
	}
	for _, d := range t.liveDrones() {
		t.warnf("the classic drone %s still runs, and its directory is now in %s: end it", d, t.retired)
	}
}

// liveDrones are the classic drones that run now, by the environment of their processes.
func (t *taking) liveDrones() (names []string) {
	files, _ := filepath.Glob("/proc/[0-9]*/environ")
	for _, f := range files {
		b, _ := os.ReadFile(f) // another user's cannot be read
		env := map[string]string{}
		for _, kv := range strings.Split(string(b), "\x00") {
			k, v, _ := strings.Cut(kv, "=")
			env[k] = v
		}
		dir := env["HIVE_DIR"]
		if env["HIVE_DRONE"] != "" && env[paths.HCHiveRoleEnv] == "" && env["HOME"] == t.Home && (dir == "" || filepath.Clean(dir) == t.old) {
			names = append(names, env["HIVE_DRONE"])
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// gate copies the log and the queue. Windows open now stay open in the new place; a log that has one is from
// before this gate was in use.
func (t *taking) gate() error {
	var log []byte
	for _, d := range []string{t.own, t.old} {
		b, err := os.ReadFile(filepath.Join(d, "gate.log"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if d == t.old && bytes.HasPrefix(b, log) { // an earlier try copied it
			log = nil
		}
		log = append(log, b...)
	}
	if err := t.write("gate.log", log, 0o644); err != nil {
		return err
	}
	queue, err := os.ReadFile(filepath.Join(t.old, "gate.queue"))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return t.write("gate.queue", queue, 0o644)
}

// take copies the file or directory rel where the new directory does not have it. Links are followed, and
// named: the copy is a file or directory of its own.
func (t *taking) take(rel string) {
	if t.err != nil || t.done[rel] {
		return
	}
	t.done[rel] = true
	src := filepath.Join(t.old, rel)
	li, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	link := err == nil && li.Mode()&fs.ModeSymlink != 0
	fi, err := os.Stat(src)
	switch {
	case link && errors.Is(err, fs.ErrNotExist):
		t.warnf("%s is a link to nothing: not taken over", filepath.Join(t.retired, rel))
		return
	case err != nil:
		t.err = err
		return
	}
	if link {
		target, err := filepath.EvalSymlinks(src)
		if err != nil {
			t.err = err
			return
		}
		if parent, err := filepath.EvalSymlinks(filepath.Dir(src)); err == nil && within(parent, target) {
			t.warnf("%s is a link to %s, which it is in: not taken over", filepath.Join(t.retired, rel), target)
			return
		}
		t.warnf("%s is a link to %s: %s has a copy, or what was there before", filepath.Join(t.retired, rel), target, filepath.Join(t.own, rel))
	}
	switch {
	case rel == "rules" && fi.IsDir() && !isDir(filepath.Join(t.own, rel)):
		// Whole or not at all: hc-hive reads this directory instead of the old one as soon as it is there.
		stage := filepath.Join(t.own, tmpPrefix+"rules")
		if t.err = os.RemoveAll(stage); t.err != nil {
			return
		}
		t.stage = stage
		t.dir(rel, fi)
		t.stage = ""
		if t.err == nil {
			t.err = os.Rename(stage, filepath.Join(t.own, rel))
		}
		if t.err != nil {
			os.RemoveAll(stage)
		}
	case fi.IsDir():
		t.dir(rel, fi)
	case fi.Mode().IsRegular():
		t.file(rel, fi)
	default:
		t.warnf("%s is no file: not taken over", filepath.Join(t.retired, rel))
	}
}

// file copies one file the new directory does not have.
func (t *taking) file(rel string, fi fs.FileInfo) {
	dst := t.to(rel)
	data, err := os.ReadFile(filepath.Join(t.old, rel))
	if err != nil {
		t.err = err
		return
	}
	settings := slices.Contains(pathFiles, rel)
	_, err = os.Lstat(dst)
	if err == nil {
		have, err := os.ReadFile(dst)
		switch {
		case err != nil:
			t.warnf("%s was there and stays, though it cannot be read (%v); the classic hive's is %s", dst, err, filepath.Join(t.retired, rel))
		case !bytes.Equal(have, data) && !(settings && bytes.Equal(have, t.newPaths(data))):
			t.warnf("%s was there and stays; the classic hive's is another one, now in the retired directory", dst)
		}
		return
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.err = err
		return
	}
	if settings {
		data = t.movedText(data)
	}
	if t.err != nil {
		return
	}
	if t.err = t.write(rel, data, fi.Mode().Perm()); t.err != nil {
		return
	}
	os.Chtimes(dst, fi.ModTime(), fi.ModTime()) // the plugins' state goes by it
	if strings.HasSuffix(rel, ".md") && hiveInText.Match(data) {
		t.warnf("%s names commands of the classic hive: edit it", filepath.Join(t.own, rel))
	}
}

// dir copies what of a directory the new one does not have.
func (t *taking) dir(rel string, fi fs.FileInfo) {
	created, err := t.mkdir(rel)
	if err != nil {
		t.err = err
		return
	}
	entries, err := os.ReadDir(filepath.Join(t.old, rel))
	if err != nil {
		t.err = err
		return
	}
	for _, e := range entries {
		t.take(filepath.Join(rel, e.Name()))
	}
	if created && t.err == nil {
		t.err = os.Chmod(t.to(rel), fi.Mode().Perm()) // after the files: it may forbid writing
	}
}

// mkdir makes the directory rel with those above it, each as private as the old one is.
func (t *taking) mkdir(rel string) (created bool, err error) {
	if rel == "." {
		return false, nil
	}
	if _, err := t.mkdir(filepath.Dir(rel)); err != nil {
		return false, err
	}
	dst := t.to(rel)
	if _, err := os.Stat(dst); !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	fi, err := os.Stat(filepath.Join(t.old, rel))
	if err != nil {
		return false, err
	}
	mode := fi.Mode().Perm() | 0o700
	if err := os.Mkdir(dst, mode); err != nil {
		return false, err
	}
	return true, os.Chmod(dst, mode) // whatever the umask
}

// write puts a file into the new directory. The gate's lock is held, so a temporary file there is one that a
// killed takeover left.
func (t *taking) write(rel string, data []byte, mode fs.FileMode) error {
	if _, err := t.mkdir(filepath.Dir(rel)); err != nil {
		return err
	}
	dst := t.to(rel)
	killed, _ := filepath.Glob(filepath.Join(filepath.Dir(dst), tmpPrefix+"*"))
	for _, f := range killed {
		os.Remove(f)
	}
	return tmpfile.Write(dst, tmpPrefix, data, mode)
}

// homes are the ways a setting writes the home directory.
func (t *taking) homes() []string { return []string{"~", "$HOME", "${HOME}", t.Home} }

// newPaths is b with the old directory's path changed to the new one's.
func (t *taking) newPaths(b []byte) []byte {
	for _, home := range t.homes() {
		b = regexp.MustCompile(regexp.QuoteMeta(home+"/"+classicDirName)+"([/\\s\"'`,;:)]|$)").ReplaceAll(b, []byte(strings.ReplaceAll(home, "$", "$$")+"/"+hcDirName+"${1}"))
	}
	return b
}

// moved is a line of settings with its paths into the old directory changed to the new one, where it copies
// the files they name. A path to nothing is one that is written to later: a report's copy, for one.
func (t *taking) moved(line string, copies bool) string {
	for _, home := range t.homes() {
		_, rest, ok := strings.Cut(line, home+"/"+classicDirName+"/")
		for ; ok; _, rest, ok = strings.Cut(rest, home+"/"+classicDirName+"/") {
			rel := t.named(rest)
			switch {
			case rel == "" || rel == config.FileName || rel == "gate.log" || rel == "gate.queue" || rel == ".gate-lock":
			case swarmDirs.MatchString(rel) && (rel == "fronts" || !strings.Contains(strings.TrimPrefix(rel, "fronts/"), "/")):
				// a place every swarm has
			case swarmDirs.MatchString(rel) || !copies:
				t.warnf("%s: what it names is not copied, it is now %s", strings.TrimSpace(line), filepath.Join(t.retired, rel))
			default:
				t.take(rel)
			}
		}
	}
	return string(t.newPaths([]byte(line)))
}

func (t *taking) movedText(text []byte) []byte {
	lines := strings.Split(string(text), "\n")
	for i := range lines {
		lines[i] = t.moved(lines[i], true)
	}
	return []byte(strings.Join(lines, "\n"))
}

// ownPaths changes the paths into the old directory in a file of settings that the new one has already.
func (t *taking) ownPaths(rel string) {
	dst := filepath.Join(t.own, rel)
	have, err := os.ReadFile(dst)
	if t.err != nil || err != nil || bytes.Equal(t.newPaths(have), have) {
		return // one that cannot be read is named when the old one is looked at
	}
	fi, err := os.Lstat(dst)
	if err != nil || !fi.Mode().IsRegular() {
		t.warnf("%s names files in %s, and is a link, which install does not write through: edit it", dst, t.old)
		return
	}
	if have = t.movedText(have); t.err == nil {
		t.err = t.write(rel, have, fi.Mode().Perm())
	}
	t.said = append(t.said, dst+": the paths into the old directory are changed")
}

// named is the path in the old directory that text begins with, "" when nothing there has such a name. A
// name can have blanks in it, and a sentence can go on after it, so the longest one that exists counts.
func (t *taking) named(text string) string {
	const ends = " \t\r\"'`.,;:)"
	for end := len(text); end > 0; end = strings.LastIndexAny(text[:end], ends) {
		rel := filepath.Clean(strings.TrimRight(text[:end], ends))
		if !filepath.IsLocal(rel) || rel == "." {
			continue
		}
		if _, err := os.Lstat(filepath.Join(t.old, rel)); err == nil {
			return rel
		}
	}
	return ""
}

// settings adds the lines of the old hive.conf whose keys the new one does not have, and changes the paths
// into the old directory in both.
func (t *taking) settings() {
	if t.err != nil {
		return
	}
	src, dst := filepath.Join(t.old, config.FileName), filepath.Join(t.own, config.FileName)
	data, err := os.ReadFile(src)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.err = err
		return
	}
	have, err := os.ReadFile(dst)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.err = err
		return
	}
	// Worktrees are not copied: git knows them by their path.
	copies := func(key string) bool { return key != "HIVE_CLEAN_WORKTREES" }

	var fixed, add []string
	lines := strings.Split(string(have), "\n")
	for i, l := range lines {
		if m := confLine.FindStringSubmatch(l); m != nil {
			if n := t.moved(l, copies(m[1])); n != l {
				lines[i] = n
				fixed = append(fixed, n)
				t.said = append(t.said, "hive.conf: "+strings.TrimSpace(n)+" now, it named the old directory")
			}
		}
	}
	have = []byte(strings.Join(lines, "\n"))
	keys := config.Parse(have, t.Home)
	seen := map[string]bool{}
	for _, l := range strings.Split(string(data), "\n") {
		m := confLine.FindStringSubmatch(strings.TrimRight(l, "\r"))
		if m == nil || seen[m[1]] { // the first line of a key is the one that counts
			continue
		}
		k, v := m[1], strings.TrimSpace(m[2])
		seen[k] = true
		if k == "HIVE_PLUGINS" {
			var names []string
			for _, n := range strings.FieldsFunc(strings.Trim(v, `"'`), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
				if n != "peers" {
					names = append(names, n)
				}
			}
			if len(names) == 0 {
				continue
			}
			v = strings.Join(names, ",")
		}
		mine, own := keys[k]
		switch {
		case goneKeys.MatchString(k):
			t.said = append(t.said, "hive.conf: "+k+" is left out, hc-hive has no use for it")
		case own:
			if theirs := config.Parse(t.newPaths([]byte(k+"="+v)), t.Home)[k]; theirs != mine {
				t.warnf("hive.conf: %s=%s stays; the classic hive had %s", k, mine, theirs)
			}
		default:
			n := t.moved(k+"="+v, copies(k))
			add = append(add, n)
			t.said = append(t.said, "hive.conf: "+n+" taken over")
		}
	}
	if t.err != nil || len(add)+len(fixed) == 0 {
		return
	}
	// As private as the stricter of the files its lines are from.
	mode := fs.FileMode(0o777)
	if fi, err := os.Lstat(dst); err == nil {
		if !fi.Mode().IsRegular() {
			t.err = fmt.Errorf("%s is a link, which install does not write through; put these lines in it yourself:\n%s", dst, strings.Join(append(fixed, add...), "\n"))
			return
		}
		mode = fi.Mode().Perm()
	}
	if len(add) > 0 {
		if fi, err := os.Stat(src); err == nil {
			mode &= fi.Mode().Perm()
		}
		if len(have) > 0 && !bytes.HasSuffix(have, []byte("\n")) {
			have = append(have, '\n')
		}
		have = append(have, "# taken over from the classic hive\n"+strings.Join(add, "\n")+"\n"...)
	}
	t.err = t.write(config.FileName, have, mode)
}
