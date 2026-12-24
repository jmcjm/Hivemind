package accounts

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/usage"
)

// Engine is the accounts machinery of one hive process: the config, the cache, measurement and
// the pick. Progress and refusals go to Stderr, as the bash engine printed them; an error it
// returns has been reported there already, unless it is an *Error, which the caller prints.
type Engine struct {
	Conf    string // accounts.conf
	Cache   string // usage-cache.json
	Lock    string // .usage-lock
	Dir     string // HIVE_DIR
	Home    string // $HOME
	Example string // accounts.conf.example shipped next to hive; "" when unknown
	Config  *config.Config
	Stderr  io.Writer
	// Prog is the program its messages name; "hive" when empty.
	Prog string

	// Sessions are the measurement sessions open in this process; the commands kill them when
	// the process is terminated (Sessions.OnSignal).
	Sessions *usage.Sessions
	// Capture tunes the tmux polling; the zero value is hive's.
	Capture usage.Options
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// New returns the engine for the machine's paths. skillDir is the directory hive was run from,
// where accounts.conf.example lies; "" when unknown.
func New(cfg *config.Config, m paths.Machine, skillDir string, stderr io.Writer) *Engine {
	e := &Engine{Conf: m.AccountsConf, Cache: m.UsageCache, Lock: m.UsageLock, Dir: m.Dir, Home: m.Home,
		Config: cfg, Stderr: stderr, Sessions: &usage.Sessions{}}
	if skillDir != "" {
		e.Example = filepath.Join(skillDir, "accounts.conf.example")
	}
	return e
}

func (e *Engine) now() int64 {
	if e.Now != nil {
		return e.Now().Unix()
	}
	return time.Now().Unix()
}

func (e *Engine) say(format string, a ...any) { fmt.Fprintf(e.Stderr, format+"\n", a...) }

func (e *Engine) prog() string {
	if e.Prog == "" {
		return "hive"
	}
	return e.Prog
}

// complain is say for what went wrong, with the program's name in front.
func (e *Engine) complain(format string, a ...any) {
	e.say("%s: accounts: %s", e.prog(), fmt.Sprintf(format, a...))
}

// reported is an error whose message is on Stderr already.
type reported struct{ code int }

func (r reported) Error() string { return fmt.Sprintf("exit %d", r.code) }

// ExitCode is the exit code an error of the engine stands for, and whether its message still has
// to be printed (as "hive: <err>").
func ExitCode(err error) (code int, print bool) {
	var r reported
	if errors.As(err, &r) {
		return r.code, false
	}
	var ae *Error
	if errors.As(err, &ae) {
		return ae.Code, true
	}
	return 1, true
}

func (e *Engine) report(err error) error {
	var ae *Error
	if errors.As(err, &ae) {
		e.complain("%s", ae.Msg)
		return reported{ae.Code}
	}
	return err
}

// Exists reports whether there is anything named accounts.conf: a directory there is a broken
// config to refuse, not a missing one.
func (e *Engine) Exists() bool {
	_, err := os.Stat(e.Conf)
	return err == nil
}

// Auto reports whether the account is hive's to choose: accounts.conf exists and HIVE_ACCOUNT does
// not pin one. (--account is the caller's to check: it always wins.)
func (e *Engine) Auto() bool {
	return e.Config.String("HIVE_ACCOUNT", "") == "" && e.Exists()
}

// Check validates accounts.conf and reports what is wrong on Stderr. The error's code is 2 when
// the config is missing, 1 when it is broken.
func (e *Engine) Check() (*Conf, error) {
	c, err := LoadConf(e.Conf, e.Example)
	if err != nil {
		return nil, e.report(err)
	}
	return c, nil
}

// LoadCache reads usage-cache.json.
func (e *Engine) LoadCache() *Cache { return LoadCache(e.Cache) }

// Due names the enabled accounts to measure now: all of them, or (all=false) those whose last
// attempt is older than max_age.
func Due(c *Conf, cache *Cache, all bool, now int64) []string {
	var names []string
	for _, a := range c.Accounts {
		en := cache.Get(a.Name)
		tried := 0.0
		if en.Measured {
			tried = en.MeasuredAt.Float64()
		}
		if en.Error != nil {
			tried = max(tried, en.ErrorAt.Float64())
		}
		if !a.Disabled && (all || float64(now)-tried > float64(c.MaxAge*60)) {
			names = append(names, a.Name)
		}
	}
	return names
}

// Timeout is HIVE_USAGE_TIMEOUT: the bound in seconds on each step of a measurement.
func (e *Engine) Timeout() int { return e.Config.Secs("HIVE_USAGE_TIMEOUT", 45) }

// Refresh measures the enabled accounts (all of them, or those whose measurement is older than
// max_age) in parallel, and stores the result: a Claude Code account in a throwaway /usage session
// each, a codex account over codex's app-server. Serialised by a lock: two spawns that both find
// the cache stale measure once. The wait for the lock covers a whole measurement: both steps and
// the rest.
func (e *Engine) Refresh(all bool) error { return e.refresh(all, "", nil) }

// RefreshFor is Refresh for the accounts of one engine.
func (e *Engine) RefreshFor(all bool, eng string) error { return e.refresh(all, eng, nil) }

// RefreshAccounts measures the named accounts now, whatever the age of their measurement: the
// on-demand measurement of one account. It needs no accounts.conf, and also measures an account the
// file lists disabled or does not list (as a Claude Code account): its numbers are stored under its
// name, where no pick reads them, since a pick ranks only the enabled accounts the file lists.
func (e *Engine) RefreshAccounts(names []string) error { return e.refresh(true, "", names) }

// ValidName reports whether name can be an account: "default" or [a-z0-9][a-z0-9_-]{0,31}.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// named is the config a measurement of the named accounts runs on: each name as accounts.conf
// lists it, enabled for the measurement, or as a Claude Code account when the file does not list
// it. A missing accounts.conf is an empty one; a broken one is refused.
func (e *Engine) named(only []string) (*Conf, error) {
	c, err := LoadConf(e.Conf, e.Example)
	var ae *Error
	switch {
	case errors.As(err, &ae) && ae.Code == 2:
		c = &Conf{MaxAge: 10}
	case err != nil:
		return nil, e.report(err)
	}
	out := &Conf{MaxAge: c.MaxAge}
	for _, n := range only {
		a, ok := c.Find(n)
		if !ok {
			a = Account{Name: n, Engine: EngineClaude}
		}
		a.Disabled = false
		out.Accounts = append(out.Accounts, a)
	}
	return out, nil
}

// refresh is Refresh for the accounts of one engine ("" for every engine), or of the named
// accounts only (only not nil).
func (e *Engine) refresh(all bool, eng string, only []string) error {
	timeout := e.Timeout()
	patience := 2*timeout + 60
	unlock, err := lock.Flock(e.Lock, time.Duration(patience)*time.Second)
	if err != nil {
		e.complain("another measurement holds the lock (%d s) — nothing measured", patience)
		return reported{1}
	}
	defer unlock()
	// Decided under the lock: a measurement another process has just stored makes this one a no-op.
	var c *Conf
	if only != nil {
		c, err = e.named(only)
	} else {
		c, err = e.Check()
	}
	if err != nil {
		return err
	}
	if eng != "" {
		c = c.ForEngine(eng)
	}
	names := Due(c, e.LoadCache(), all, e.now())
	if len(names) == 0 {
		return nil
	}
	var claude, codex []string
	for _, n := range names {
		if a, _ := c.Find(n); a.Engine == EngineCodex {
			codex = append(codex, n)
		} else {
			claude = append(claude, n)
		}
	}
	if len(claude) > 0 {
		usage.Sweep()
		e.say("accounts: measuring %s — /usage in a throwaway session each, up to %ds per step", strings.Join(claude, " "), timeout)
	}
	if len(codex) > 0 {
		e.say("accounts: measuring %s — codex rate limits over its app-server, up to %ds", strings.Join(codex, " "), timeout)
	}
	results := make([]outcome, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		a, _ := c.Find(n)
		wg.Go(func() {
			if a.Engine == EngineCodex {
				results[i] = e.measureCodex(a, timeout)
				return
			}
			results[i] = e.measureClaude(n, timeout)
		})
	}
	wg.Wait()
	return e.store(names, results)
}

// measureClaude measures a Claude Code account with /usage and parses the panel.
func (e *Engine) measureClaude(name string, timeout int) outcome {
	r := e.Measure(name, timeout)
	if r.Code == 0 {
		fresh, why := ParsePanel(pyDecode([]byte(r.Panel)), e.now())
		if why != "" {
			return outcome{code: 1, why: why, panel: r.Panel}
		}
		en := fresh.Entry()
		return outcome{fresh: &en}
	}
	why := fmt.Sprintf("measurement failed (exit %d)", r.Code)
	for j := len(r.Errs) - 1; j >= 0; j-- {
		if l := pyStrip(r.Errs[j]); l != "" {
			why = errPrefix.ReplaceAllString(l, "")
			break
		}
	}
	return outcome{code: r.Code, why: why}
}

// store puts the results of a refresh into the cache.
func (e *Engine) store(names []string, results []outcome) error {
	cache := e.LoadCache()
	now := e.now()
	for i, name := range names {
		o := results[i]
		if o.fresh != nil {
			cache.Set(name, *o.fresh)
			continue
		}
		why := o.why
		if o.panel != "" {
			// Evidence for whoever has to teach the parser the new panel.
			keep := filepath.Join(filepath.Dir(e.Cache), "usage-panel-"+name+".txt")
			if os.WriteFile(keep, []byte(o.panel), 0o666) == nil {
				why += " (raw panel kept in " + keep + ")"
			}
		}
		// A failed attempt keeps the last good numbers: usage only grows inside a window, so they
		// still say something. An account that cannot run its engine at all has nothing to keep.
		var en Entry
		if o.code != 3 {
			en = cache.Get(name)
			en.fresh = false
		}
		en.Error, en.ErrorAt, en.Unusable = &why, Int(now), o.code == 3
		cache.Set(name, en)
		e.say("accounts: %s: %s", name, why)
	}
	if err := cache.Save(e.Cache); err != nil {
		e.complain("cannot write %s: %s", e.Cache, readError(err))
		return reported{1}
	}
	return nil
}

var errPrefix = regexp.MustCompile(`^hive: (usage: )?`)

// UsageHome is the directory /usage is measured in, created when missing. It is hive's own and empty:
// no project hooks, MCP servers or CLAUDE.md load there, and trusting it for an account trusts
// nothing else. Never $HOME: Claude Code looks for trust in the parent directories too.
func (e *Engine) UsageHome() (string, error) {
	d := filepath.Join(e.Dir, "usage-cwd")
	if fi, err := os.Stat(d); err == nil && fi.IsDir() {
		return d, nil
	}
	if err := os.MkdirAll(filepath.Dir(d), 0o777); err != nil {
		return "", fmt.Errorf("hive: usage: cannot create %s", d)
	}
	if err := os.Mkdir(d, 0o700); err != nil && !os.IsExist(err) {
		return "", fmt.Errorf("hive: usage: cannot create %s", d)
	}
	_ = os.Chmod(d, 0o700)
	return d, nil
}

// precheck is what must hold before a measurement: tmux and the account. code is 3 when the
// account cannot run Claude Code at all, 1 otherwise; msg is the line for stderr.
func (e *Engine) precheck(account string) (code int, msg string) {
	if _, err := exec.LookPath("tmux"); err != nil {
		return 1, "hive: usage: tmux not found"
	}
	if _, err := AccountDir(e.Home, account); err != nil {
		return 3, "hive: " + err.Error()
	}
	// AccountDir vouches for a named account only. The default one has to be past its onboarding
	// too: /usage typed into the first-run screens would answer their questions.
	if IsDefault(account) && !Onboarded(ConfigFile(e.Home, "")) {
		return 3, "hive: account 'default' never finished onboarding — run once interactively: claude"
	}
	return 0, ""
}

// Measure captures the /usage panel of one account, in hive's own measurement directory,
// pre-trusted for the account.
func (e *Engine) Measure(account string, timeout int) usage.Result {
	cwd, err := e.UsageHome()
	if err != nil {
		return usage.Result{Code: 1, Errs: []string{err.Error()}}
	}
	if code, msg := e.precheck(account); code != 0 {
		return usage.Result{Code: code, Errs: []string{msg}}
	}
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs // the trust key in .claude.json is the absolute path
	}
	dir, _ := AccountDir(e.Home, account)
	EnsureTrusted(e.Home, dir, cwd)
	return usage.Capture(e.Sessions, usage.Target{Label: Label(normal(account)), ConfigDir: dir}, timeout, cwd, e.Capture)
}

// normal maps "default" to "".
func normal(account string) string {
	if account == "default" {
		return ""
	}
	return account
}

// Room says whether the named account has room for a drone, on the stored measurements: what a
// spawn on a named account checks, after Refresh(false). ok is false when the account is disabled,
// unusable, full or over its threshold; why says which.
func (e *Engine) Room(name string) (bool, string, error) { return e.RoomFor(EngineClaude, name) }

// RoomFor is Room for a drone of the engine eng: an account accounts.conf lists for another
// engine has no room for it.
func (e *Engine) RoomFor(eng, name string) (bool, string, error) {
	c, err := e.Check()
	if err != nil {
		return false, "", err
	}
	if a, ok := c.Find(name); ok && a.Engine != eng {
		return false, fmt.Sprintf("%s is a %s account in accounts.conf, not a %s one", name, a.Engine, eng), nil
	}
	ok, why := Room(c, e.LoadCache(), name, e.now())
	return ok, why, nil
}

// Pick is the account a Claude Code drone lands on when nobody named one: its name and the reason
// for it. Stale measurements are refreshed first: landing a drone on an account that filled up an
// hour ago costs more than the seconds /usage takes.
// A revive passes the drone's session id and the account it runs on (own, "default" for the
// default one). The drone then keeps its account for as long as that account has room, and moves
// only off one that is over its threshold, full, unusable or disabled, to an account that sees
// the session's transcript.
// Progress and refusals go to Stderr; an error has been reported there.
func (e *Engine) Pick(sid, own string) (name, reason string, err error) {
	return e.PickFor(EngineClaude, sid, own)
}

// PickFor is Pick among the accounts of one engine. A codex drone never moves (sid and own are
// "" for it): its session belongs to the account it ran on.
func (e *Engine) PickFor(eng, sid, own string) (name, reason string, err error) {
	if _, err := e.Check(); err != nil { // a broken accounts.conf is reported once, before anything is measured
		return "", "", toReported(err)
	}
	if err := e.refresh(false, eng, nil); err != nil {
		e.complain("picking on the measurements already stored")
	}
	all, err := e.Check()
	if err != nil {
		return "", "", toReported(err)
	}
	c := all.ForEngine(eng)
	cache, now := e.LoadCache(), e.now()
	left := ""
	if own != "" {
		ok, why := Room(c, cache, own, now)
		if ok {
			return own, why, nil
		}
		left = own + " has no room (" + why + "); "
	}
	ranked := Rank(c, cache, now)
	if len(ranked) == 0 {
		if len(c.Accounts) == 0 {
			e.complain("accounts.conf lists no %s account", eng)
		} else {
			e.complain("%s", Refusal(c, cache, now))
		}
		return "", "", reported{1}
	}
	note := ""
	for _, r := range ranked {
		if eng == EngineCodex {
			a, _ := c.Find(r.Name)
			if fi, err := os.Stat(CodexDir(e.Home, a)); err != nil || !fi.IsDir() {
				note += "; " + r.Name + " has no codex home"
				continue
			}
			return r.Name, r.Reason + note, nil
		}
		// AccountDir has the last word on whether an account can run a drone; the cache may be behind.
		dir, err := AccountDir(e.Home, r.Name)
		if err != nil {
			note += "; " + r.Name + " cannot run Claude Code"
			continue
		}
		if sid != "" && !e.SeesSession(dir, sid) {
			note += "; " + r.Name + " does not see session " + sid
			continue
		}
		reason := r.Reason
		// Its own account can still top the ranking, as the last resort: then the drone stays after all.
		if left != "" && r.Name != own {
			reason = left + r.Name + ": " + reason
		}
		return r.Name, reason + note, nil
	}
	e.complain("no selectable account can take this drone%s", note)
	return "", "", reported{1}
}

// SeesSession reports whether the account with this config dir ("" the default account) sees the
// transcript of a session: projects/*/<sid>.jsonl.
func (e *Engine) SeesSession(configDir, sid string) bool {
	if configDir == "" {
		configDir = filepath.Join(e.Home, ".claude")
	}
	m, _ := filepath.Glob(filepath.Join(configDir, "projects", "*", sid+".jsonl"))
	return len(m) > 0
}

// toReported maps an error of the pick to exit code 1, as account_pick returned.
func toReported(err error) error {
	if _, print := ExitCode(err); print {
		return err
	}
	return reported{1}
}
