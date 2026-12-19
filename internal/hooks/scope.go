package hooks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Scoping: which session is a front's coordinator (bash coord-scope.sh).

const defaultFront = "default"

// frontDir is the directory of a front as the bash hive_front_dir spelled it: HIVE_DIR itself for
// the default front, HIVE_DIR/fronts/<front> for a named one. Spelled, not cleaned: the board
// prints it.
func (e *Env) frontDir(front string) string {
	if front == "" || front == defaultFront {
		return e.Cfg.Dir
	}
	return e.Cfg.Dir + "/fronts/" + front
}

// fronts are the fronts a session is checked against: the one HIVE_FRONT names when it is set
// (even empty, which is the default front), else the default front and every directory under
// HIVE_DIR/fronts.
func (e *Env) fronts() []string {
	if f, set := e.Cfg.Env("HIVE_FRONT"); set {
		if f == "" {
			f = defaultFront
		}
		return []string{f}
	}
	return append([]string{defaultFront}, e.frontDirs()...)
}

// frontDirs are the names of the directories under HIVE_DIR/fronts, sorted (the bash glob
// fronts/*/: hidden entries are not matched, a symlink to a directory is).
func (e *Env) frontDirs() []string {
	entries, err := os.ReadDir(filepath.Join(e.Cfg.Dir, "fronts"))
	if err != nil {
		return nil
	}
	var out []string
	for _, en := range entries {
		n := en.Name()
		if strings.HasPrefix(n, ".") {
			continue
		}
		if fi, err := os.Stat(filepath.Join(e.Cfg.Dir, "fronts", n)); err == nil && fi.IsDir() {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// catFile is $(cat file): the content without its trailing newlines, "" when unreadable.
func catFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}

// nonEmpty is `[ -s file ]`.
func nonEmpty(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Size() > 0
}

// regular is `[ -f file ]`.
func regular(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// frontCoordinator reports whether session sid is the registered coordinator of front: the
// session herdr reports for the front's registered pane. No session id is recorded at
// registration: a /clear, a resume or a restart gives the coordinator a new one, and herdr's own
// SessionStart hook keeps the pane's id current. (The bash hooks read a coord.session file that
// nothing ever wrote; that branch is gone.)
func (e *Env) frontCoordinator(ctx context.Context, front, sid string) bool {
	dir := e.frontDir(front)
	// A coordinator living on another machine has no session here (hive coord --remote).
	if nonEmpty(dir + "/coord.remote") {
		return false
	}
	pane := catFile(dir + "/coord.pane")
	here := e.env("HERDR_PANE_ID")
	if pane == "" {
		return false
	}
	// A hook runs in its session's pane, and herdr names that pane in HERDR_PANE_ID: a session in
	// another pane is not this front's coordinator, and herdr need not be asked.
	if here != "" && here != pane {
		return false
	}
	if _, err := exec.LookPath("herdr"); err != nil {
		return false
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p, err := e.Herdr.PaneGet(cctx, pane)
	if err != nil || p.AgentSession == nil {
		return false
	}
	return p.AgentSession.Value != "" && p.AgentSession.Value == sid
}

// coordinatorSession returns the front whose registered coordinator session sid is. Silence is
// the failure mode: when the registration cannot be confirmed the answer is no, never a guess.
func (e *Env) coordinatorSession(ctx context.Context, sid string) (front string, ok bool) {
	if sid == "" || sid == "-" || e.env("HIVE_DRONE") != "" {
		return "", false
	}
	for _, f := range e.fronts() {
		if e.frontCoordinator(ctx, f, sid) {
			return f, true
		}
	}
	return "", false
}

// listeningCoordinator returns the front whose mail listener was armed for the Claude Code process
// owner, in the pane still registered for the front. The session id herdr keeps for the pane
// cannot decide this alone: a `claude -p` the coordinator runs in a Bash call reports its own id
// for the same pane.
func (e *Env) listeningCoordinator(owner string) (front string, ok bool) {
	here := e.env("HERDR_PANE_ID")
	if owner == "" || here == "" || e.env("HIVE_DRONE") != "" {
		return "", false
	}
	for _, f := range e.fronts() {
		d := e.frontDir(f)
		if !nonEmpty(d+"/coord.remote") && catFile(d+"/coord.pane") == here && catFile(d+"/.watch-coord.for") == owner {
			return f, true
		}
	}
	return "", false
}

var digitsRE = regexp.MustCompile(`^[0-9]+$`)

// siteLine is the first line of a site file the owner keeps beside the coordinator's CLAUDE.md:
// HIVE_COORD_DIR/<front>/<name> for a named front, else HIVE_COORD_DIR/<name>. Trimmed, carriage
// returns removed, and capped at HIVE_COORD_LINE_MAX characters (200). ok is false when neither
// file has a first line that is not blank.
func (e *Env) siteLine(front, name string) (string, bool) {
	base := e.machine().CoordHome
	var files []string
	if front != "" && front != defaultFront {
		files = append(files, base+"/"+front+"/"+name)
	}
	files = append(files, base+"/"+name)
	line := ""
	for _, f := range files {
		if !regular(f) {
			continue
		}
		line = firstLine(f)
		line = strings.ReplaceAll(line, "\r", "")
		line = strings.Trim(line, " \t\n\v\f\r")
		if line != "" {
			break
		}
	}
	if line == "" {
		return "", false
	}
	max := 200
	if v, ok := e.Cfg.Get("HIVE_COORD_LINE_MAX"); ok && v != "" {
		if digitsRE.MatchString(v) {
			if n, err := strconv.Atoi(v); err == nil {
				max = n
			}
		}
	}
	if utf8.RuneCountInString(line) > max {
		r := []rune(line)
		cut := max - 3
		if cut < 0 { // bash ${line:0:-n}: up to n characters from the end
			cut = len(r) + cut
			if cut < 0 {
				cut = 0
			}
		}
		line = string(r[:cut]) + "..."
	}
	return line, true
}

// firstLine is what `IFS= read -r line < file` reads: up to the first newline.
func firstLine(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	s := string(b)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
