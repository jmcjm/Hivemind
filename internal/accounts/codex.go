package accounts

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// A codex account is a CODEX_HOME directory holding codex's login (auth.json). Its limits are read
// from codex itself (engine.UsageReader), not from a /usage panel, and land in the same cache
// fields: a window of a week or longer is the week, a shorter one the session.

// weekMinutes is the length from which a codex rate-limit window counts as the weekly limit.
const weekMinutes = 7 * 24 * 60

// CodexDir is the CODEX_HOME of a codex account: its dir= in accounts.conf, else ~/.codex for
// "default" (or "") and ~/.codex-<name> for any other name.
func CodexDir(home string, a Account) string {
	switch {
	case a.Dir != "":
		return a.Dir
	case IsDefault(a.Name):
		return filepath.Join(home, ".codex")
	}
	return filepath.Join(home, ".codex-"+a.Name)
}

// ListedCodexDir is the dir= that the machine's accounts.conf gives a codex account of that name;
// ok is false when the file is missing or broken, or does not list the name as a codex account
// with a dir=. The codex engine resolves an account through it, so a drone, its revive and its
// kill all find the same CODEX_HOME.
func ListedCodexDir(name string) (dir string, ok bool) {
	cfg, err := config.Load()
	if err != nil {
		return "", false
	}
	c, err := LoadConf(paths.NewMachine(cfg).AccountsConf, "")
	if err != nil {
		return "", false
	}
	a, found := c.Find(name)
	if !found || a.Engine != EngineCodex || a.Dir == "" {
		return "", false
	}
	return a.Dir, true
}

// usageReader is the engine that measures accounts of that engine without /usage, if any.
func usageReader(name string) (engine.UsageReader, bool) {
	eng, err := engine.Get(name)
	if err != nil {
		return nil, false
	}
	r, ok := eng.(engine.UsageReader)
	return r, ok
}

// outcome is what one measurement produced: a fresh entry, or a failure (Code 1, or 3 when the
// account cannot run its engine at all) with its reason.
type outcome struct {
	fresh *Entry
	code  int
	why   string
	// panel is the raw /usage panel of a Claude Code measurement, kept as evidence when the
	// parser does not understand it.
	panel string
}

// measureCodex reads the limits of a codex account.
func (e *Engine) measureCodex(a Account, timeout int) outcome {
	dir := CodexDir(e.Home, a)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return outcome{code: 3, why: fmt.Sprintf("codex account '%s': no directory %s — create it with: CODEX_HOME=%s codex login", a.Name, dir, dir)}
	}
	r, ok := usageReader(EngineCodex)
	if !ok {
		return outcome{code: 1, why: "this hive has no codex engine"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	defer cancel()
	l, err := r.Usage(ctx, dir)
	if errors.Is(err, engine.ErrLoggedOut) {
		return outcome{code: 3, why: fmt.Sprintf("%s — log in: CODEX_HOME=%s codex login", err, dir)}
	}
	if err != nil {
		return outcome{code: 1, why: err.Error()}
	}
	en := LimitsEntry(l, e.now())
	return outcome{fresh: &en}
}

// LimitsEntry is the cache entry of limits an engine reported at the epoch now. A window of a week
// or longer (or of unknown length) is the week, a shorter one the session; two windows of one kind keep the fuller one.
// An account the engine calls limited is full: when no window shows 100% the fullest one is set
// to 100, so the ranking never takes it. Without a weekly window the week is 0%: no weekly limit.
func LimitsEntry(l engine.Limits, now int64) Entry {
	en := Entry{Measured: true, MeasuredAt: Int(now), fresh: true}
	var session, week *engine.LimitWindow
	for i := range l.Windows {
		w := &l.Windows[i]
		slot := &session
		// A window of unknown length counts as the week: read as a session, a full week would show
		// as 0% and the account as free.
		if w.Minutes >= weekMinutes || w.Minutes <= 0 {
			slot = &week
		}
		if *slot == nil || w.UsedPct > (*slot).UsedPct {
			*slot = w
		}
	}
	if l.Reached {
		fullest := week
		if fullest == nil || session != nil && session.UsedPct > fullest.UsedPct {
			fullest = session
		}
		if fullest == nil {
			week = &engine.LimitWindow{}
			fullest = week
		}
		if (week == nil || week.UsedPct < 100) && (session == nil || session.UsedPct < 100) {
			fullest.UsedPct = 100
		}
	}
	pct := func(w *engine.LimitWindow) *Num {
		p := w.UsedPct
		n := Num{F: p, IsFloat: true}
		if p == math.Trunc(p) && math.Abs(p) < 1e15 {
			n = Int(int64(p))
		}
		return &n
	}
	reset := func(w *engine.LimitWindow) *Num {
		if w.ResetsAt <= 0 {
			return nil
		}
		n := Int(w.ResetsAt)
		return &n
	}
	if session != nil {
		en.SessionPct, en.SessionReset = pct(session), reset(session)
	}
	if week == nil {
		week = &engine.LimitWindow{}
	}
	en.WeekPct, en.WeekReset = pct(week), reset(week)
	return en
}

// CodexUsage is `hive usage` for a codex account: its limits in the compact form of a /usage
// panel. code is 0 measured, 1 failed, 3 the account cannot run codex; why says why.
func (e *Engine) CodexUsage(a Account, timeout int) (text string, code int, why string) {
	o := e.measureCodex(a, timeout)
	if o.fresh == nil {
		return "", o.code, o.why
	}
	en := *o.fresh
	line := func(label string, p, r *Num) string {
		s := label + ": " + p.String() + "% used"
		if r != nil && r.Truthy() {
			s += ", resets " + clockAt(r.Float64())
		}
		return s + "\n"
	}
	if en.SessionPct != nil {
		text += line("Current session", en.SessionPct, en.SessionReset)
	}
	return text + line("Current week", en.WeekPct, en.WeekReset), 0, ""
}
