package slack

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/pytext"
)

// sender is the identity the watch's letters come from.
const sender = "slack-watch"

// watch is one run.
type watch struct {
	p           *Plugin
	dry         bool
	work        string
	marks       string
	threads     string
	settings    *Settings
	failLimit   int
	okLimit     int
	readTimeout int
	killAfter   int
	reader      Reader
	// accountLabel names the reader's account in the DOWN letter.
	accountLabel string
}

func (w *watch) now() time.Time { return w.p.now() }

func (w *watch) logf(format string, a ...any) {
	fmt.Fprintf(w.p.Stderr, "slack-watch: "+format+"\n", a...)
}

// mail sends one letter to the coordinator of front; false when it was not delivered.
func (w *watch) mail(ctx context.Context, subject, body, front string) bool {
	return w.p.Send(ctx, sender, front, "coord", subject, body) == nil
}

var accountRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// newReader is the reader a run uses: the plugin's own when a test set one, a replay of
// HIVE_SLACK_REPLAY when that is set, else a headless claude on the configured account.
func (w *watch) newReader() (Reader, error) {
	w.accountLabel = "the default account"
	if w.p.NewReader != nil {
		return w.p.NewReader(w.settings), nil
	}
	if f := w.p.getenv("HIVE_SLACK_REPLAY"); f != "" {
		return ReplayReader{File: f}, nil
	}
	home := w.p.getenv("HOME")
	cmd := w.settings.Command
	if cmd == "" {
		cmd = defaultCommand
	}
	r := &ClaudeReader{Command: cmd, Home: home, KillAfter: time.Duration(w.killAfter) * time.Second}
	switch a := w.settings.Account; {
	case a == "":
		r.Inherit = true
	case a == "default":
	case filepath.IsAbs(a):
		r.ConfigDir = a
		w.accountLabel = "the account at " + a
	case accountRE.MatchString(a):
		r.ConfigDir = filepath.Join(home, ".claude-"+a)
		w.accountLabel = "account " + a
	default:
		return nil, fmt.Errorf("account %q in %s: a name ([a-z0-9][a-z0-9_-]{0,31}), default, or an absolute path", a, w.settings.Path)
	}
	return r, nil
}

// Watch runs the watch once: it tells the coordinators about new Slack messages they wait on. A
// non-nil error is a failed run (the reader could not read, the state could not be processed);
// silence when nothing is new. dry prints the letters and touches no marker and no counter.
func (p *Plugin) Watch(ctx context.Context, dry bool) error {
	conf := p.getenv("HIVE_SLACK_CONF")
	if conf == "" {
		conf = filepath.Join(p.HiveDir, confName)
	}
	w := &watch{p: p, dry: dry, work: filepath.Join(p.HiveDir, workName), marks: filepath.Join(p.HiveDir, marksName),
		settings: &Settings{Path: conf, tun: map[string]string{}}}
	w.threads = filepath.Join(w.work, "threads.txt")
	if _, err := os.Stat(conf); err != nil {
		fmt.Fprintf(p.Stderr, "slack-watch: no %s — nothing to watch\n", conf)
		return nil
	}
	// The reader's output holds raw Slack messages, whole conversations with their history: the
	// owner's eyes only.
	if err := os.MkdirAll(w.work, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(w.work, 0o700); err != nil {
		return err
	}
	// One run at a time, also against the shell watch while a machine switches over: both take
	// this lock.
	unlock, free, err := lock.TryFlock(filepath.Join(w.work, ".lock"))
	if err != nil {
		return err
	}
	if !free {
		fmt.Fprintln(p.Stdout, "slack-watch: previous run still going — skipped")
		return nil
	}
	defer unlock()

	fronts := readFronts(p.HiveDir)
	s, confErr := loadSettings(conf, fronts)
	if confErr == nil {
		w.settings = s
	}
	w.failLimit = w.settings.tunable(p.getenv, "fail_limit", defaultFailLimit)
	w.okLimit = w.settings.tunable(p.getenv, "ok_limit", defaultOKLimit)
	w.readTimeout = w.settings.tunable(p.getenv, "read_timeout", defaultReadTimeout)
	w.killAfter = w.settings.tunable(p.getenv, "kill_after", defaultKillAfter)
	reader, err := w.newReader()
	if err != nil {
		return w.fail(ctx, err.Error())
	}
	w.reader = reader
	if pf, ok := reader.(Preflighter); ok {
		if why := pf.Preflight(w.work); why != "" {
			return w.fail(ctx, why)
		}
	}
	for _, x := range w.settings.warnings {
		w.logf("%s", x)
	}
	if confErr != nil {
		return w.fail(ctx, fmt.Sprintf("cannot read %s / %s", conf, w.marks))
	}
	pl, err := buildPlan(w.settings, fronts, w.marks, w.threads, unixFloat(w.now()), w.logf)
	if err != nil {
		return w.fail(ctx, fmt.Sprintf("cannot read %s / %s", conf, w.marks))
	}
	if len(pl.Tasks) == 0 {
		fmt.Fprintln(p.Stdout, "slack-watch: no DM and no thread to watch")
		w.succeeded(ctx)
		return nil
	}

	for _, f := range []string{"last-output-threads.json", "last-stderr-threads.txt"} {
		os.Remove(w.path(f))
	}
	tStart := w.now().Unix()
	ans, why := w.read(ctx, pl, "last-output.json", "last-stderr.txt", w.readTimeout)
	if why != "" {
		return w.fail(ctx, why)
	}

	// The threads answered in the watched conversations. A thread reader that fails does not fail
	// the run: its threads stay due, and they count as failed reads of their conversation.
	p2 := threadPlan(pl, ans, unixFloat(w.now()), w.logf)
	w.savePlan(p2)
	var ans2 []*result
	why2 := ""
	if len(p2.Tasks) > 0 {
		left := w.readTimeout - int(w.now().Unix()-tStart)
		if left < 60 {
			why2 = fmt.Sprintf("no time left for the thread reader (%d s of %d)", left, w.readTimeout)
		} else {
			ans2, why2 = w.read(ctx, p2, "last-output-threads.json", "last-stderr-threads.txt", left)
		}
		if why2 != "" {
			w.logf("thread reads failed: %s", why2)
			ans2 = nil
		}
	}

	dec := decide(pl, p2, ans, ans2, unixFloat(w.now())+tsAhead, w.logf)
	w.succeeded(ctx)
	if !dry {
		w.readHealth(ctx, pl, p2, ans, ans2, why2)
	}

	sent := true
	for i, l := range dec.Letters {
		// The shell watch passed each body through a pipe that cut one trailing newline, and all of
		// them after the last letter.
		body := strings.TrimSuffix(l.Body, "\n")
		if i == len(dec.Letters)-1 {
			body = strings.TrimRight(l.Body, "\n")
		}
		if dry {
			if l.Front != "default" {
				fmt.Fprintf(p.Stdout, "[front %s] ", l.Front)
			}
			fmt.Fprintf(p.Stdout, "%s\n%s\n---\n", l.Subject, body)
			continue
		}
		if !w.mail(ctx, l.Subject, body, l.Front) {
			w.logf("could not mail the coordinator of front %s: %s", l.Front, l.Subject)
			sent = false
		}
	}
	if dry || !sent {
		return nil
	}
	// The markers move only once every letter is in the mailbox: a failed send is retried next run
	// (a duplicate at worst, never a lost message). The thread state goes with them.
	if err := mergeMarks(w.marks, dec.Marks, unixFloat(w.now())+tsAhead); err != nil {
		return w.fail(ctx, "could not write "+w.marks+": "+err.Error())
	}
	if err := writeAtomic(w.threads, []byte(dec.Threads)); err != nil {
		return w.fail(ctx, "could not write "+w.threads+": "+err.Error())
	}
	return nil
}

// read runs the reader on a plan and checks its answer; why is empty when the answer is usable.
func (w *watch) read(ctx context.Context, pl *plan, session, stderr string, budget int) ([]*result, string) {
	out := w.reader.Read(ctx, ReadRequest{Prompt: pl.prompt(), Model: pl.Model, Budget: time.Duration(budget) * time.Second,
		Dir: w.work, SessionFile: w.path(session), StderrFile: w.path(stderr)})
	if out.Why != "" {
		return nil, out.Why
	}
	res, denied, why := checkAnswer(pl, out, w.logf)
	w.mailDenials(ctx, denied)
	if why != "" {
		return nil, why
	}
	w.saveAnswer(pl, res)
	return res, ""
}

// saveAnswer keeps the checked answer next to the reader's output, for the human who wants to see
// what the watch made of it.
func (w *watch) saveAnswer(pl *plan, res []*result) {
	name := "answer.json"
	if pl.ReadFrom != "" {
		name = "answer-threads.json"
	}
	b, err := json.Marshal(map[string]any{"results": res})
	if err == nil {
		_ = os.WriteFile(w.path(name), b, 0o600)
	}
}

// savePlan keeps the thread reader's plan in plan-threads.json: which threads were due, from where.
func (w *watch) savePlan(p2 *plan) {
	type t struct {
		Key       string `json:"key"`
		Who       string `json:"who"`
		Tool      string `json:"tool"`
		ChannelID string `json:"channel_id"`
		MessageTS string `json:"message_ts"`
	}
	tasks := []t{}
	for _, x := range p2.Tasks {
		tasks = append(tasks, t{x.Key, x.Who, x.Tool, x.Channel, x.MessageTS})
	}
	b, err := json.Marshal(map[string]any{"tasks": tasks, "last": p2.Last, "conv": p2.Conv, "read_from": p2.ReadFrom})
	if err == nil {
		_ = os.WriteFile(w.path("plan-threads.json"), b, 0o600)
	}
}

// mergeMarks moves markers into the file as it is now: the coordinator may have added or removed a
// thread meanwhile. Only ever forward, except over a marker in the future, which is no marker at
// all; never past limit. A conversation seen for the first time gets its line; a THREAD- key missing
// from the file was taken off the watch list during the run and stays off. A thread's front (the
// third field) stays with it.
func mergeMarks(path string, next map[string]string, limit float64) error {
	upd := map[string]string{}
	for k, v := range next {
		if fts(v) <= limit {
			upd[k] = v
		}
	}
	if len(upd) == 0 {
		return nil
	}
	var lines []string
	if b, err := os.ReadFile(path); err == nil {
		lines = pytext.SplitLines(string(b))
	}
	done := map[string]bool{}
	for i, l := range lines {
		w := pytext.Fields(l)
		if len(w) != 2 && len(w) != 3 {
			continue
		}
		v, ok := upd[w[0]]
		if !ok {
			continue
		}
		if fts(v) > fts(w[1]) || fts(w[1]) > limit {
			lines[i] = strings.Join(append([]string{w[0], v}, w[2:]...), " ")
		}
		done[w[0]] = true
	}
	for _, k := range sortedKeys(upd) {
		if !done[k] && !strings.HasPrefix(k, threadPrefix) {
			lines = append(lines, k+" "+upd[k])
		}
	}
	return writeAtomic(path, []byte(strings.Join(lines, "\n")+"\n"))
}

func writeAtomic(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	return os.Rename(f.Name(), path)
}
