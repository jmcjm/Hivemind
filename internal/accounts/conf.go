// Package accounts chooses the account a drone runs on.
//
// accounts.conf lists the accounts in the human's order of preference, usage-cache.json holds the
// last measurement of each, and the ranking built on both decides which account a new drone lands
// on and whether a revived one has to move. An account belongs to one engine: Claude Code (the
// default, measured with /usage) or codex (engine=codex, measured over codex's app-server). A
// drone is only ever placed on an account of its own engine. For a config with Claude Code
// accounts only, every file and every line of output is the one the bash hive produces, so both
// can share HIVE_DIR during the transition.
package accounts

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Account is one `account` line of accounts.conf.
type Account struct {
	Name             string
	Prio             int
	WeekThreshold    int // percent of the weekly limit at which the account is over its threshold
	SessionThreshold int // the same for the session limit; 100 = only a full session counts
	Hard             bool
	Disabled         bool
	// Engine is the engine the account belongs to: "claude" (no engine= on the line) or "codex".
	Engine string
	// Dir is the dir= of a codex account as written, "~/" expanded; "" means the engine's default
	// (~/.codex for "default", ~/.codex-<name> otherwise).
	Dir   string
	order int // position in the file
}

// Engines that can hold accounts in accounts.conf.
const (
	EngineClaude = "claude"
	EngineCodex  = "codex"
)

// ForEngine is the config narrowed to the accounts of one engine, in the same order.
func (c *Conf) ForEngine(engine string) *Conf {
	out := &Conf{MaxAge: c.MaxAge}
	for _, a := range c.Accounts {
		if a.Engine == engine {
			out.Accounts = append(out.Accounts, a)
		}
	}
	return out
}

// HasEngine reports whether any account belongs to that engine.
func (c *Conf) HasEngine(engine string) bool {
	for _, a := range c.Accounts {
		if a.Engine == engine {
			return true
		}
	}
	return false
}

// Conf is accounts.conf, its accounts sorted by priority, then by position in the file.
type Conf struct {
	MaxAge   int // minutes a measurement stays good for a spawn
	Accounts []Account
}

// Find returns the account of that name.
func (c *Conf) Find(name string) (Account, bool) {
	for _, a := range c.Accounts {
		if a.Name == name {
			return a, true
		}
	}
	return Account{}, false
}

// Format is the description of accounts.conf that the refusals print.
const Format = `one account per line, lower prio = preferred:

  max_age = 10                                    # minutes a measurement stays good for a spawn
  account alt      prio=1  week_threshold=80      # "alt" = ~/.claude-alt; 80% of the WEEKLY limit = over threshold
  account default  prio=2  week_threshold=60  hard       # hard: over the threshold = never used
  account spare    prio=3  disabled                      # disabled: never used, never measured
  account cx       engine=codex  dir=~/.codex-cx         # a codex account (its CODEX_HOME), for codex drones only

The threshold is on the weekly limit (default 90); a week at 100% makes an account UNAVAILABLE.
session_threshold=<percent> applies only to a /usage panel that still has a "Current session"
section (a 5-hour limit, which blocks at 100% by default); a panel without one has no session limit.`

// Error is a failure of the engine. Msg is printed as "hive: accounts: <Msg>"; Code is the exit
// code the bash engine gave it (the commands map it to their own).
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return "accounts: " + e.Msg }

func fail(code int, format string, a ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

var (
	nameRE   = regexp.MustCompile(`^(default|[a-z0-9][a-z0-9_-]{0,31})$`)
	maxAgeRE = regexp.MustCompile(`^max_age[` + pySpaceClass + `]*=[` + pySpaceClass + `]*([0-9]+)$`)
)

// LoadConf reads and validates accounts.conf. examplePath is the commented example shipped next
// to hive; a missing config names it in the refusal when it exists. A missing config is Code 2,
// a broken or unreadable one Code 1.
func LoadConf(path, examplePath string) (*Conf, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		start := "Create it, "
		if fi, e := os.Stat(examplePath); examplePath != "" && e == nil && fi.Mode().IsRegular() {
			start = "Start from the commented example:\n\n  cp " + shlexQuote(examplePath) + " " +
				shlexQuote(path) + "\n\nThe format: "
		}
		return nil, fail(2, "no config at %s — without it a drone stays on the default account.\n%s%s", path, start, Format)
	}
	if err != nil {
		return nil, fail(1, "%s cannot be read: %s", path, readError(err))
	}
	text, ok := strictUTF8(raw)
	if !ok {
		return nil, fail(1, "%s cannot be read: %s", path, text)
	}
	return ParseConf(text, path)
}

// readError is the reason a read failed, without the path Go puts in front of it.
func readError(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

// strictUTF8 returns the text, or the reason it is not UTF-8 and false.
func strictUTF8(b []byte) (string, bool) {
	s := string(b)
	for i, r := range s {
		if r == '\uFFFD' && !strings.HasPrefix(s[i:], "\uFFFD") {
			return fmt.Sprintf("not UTF-8 text (byte 0x%02x at position %d)", b[i], i), false
		}
	}
	return s, true
}

// ParseConf parses the text of accounts.conf; path names it in the messages.
func ParseConf(text, path string) (*Conf, error) { return parseConf(text, path, os.Getenv("HOME")) }

func parseConf(text, path, home string) (*Conf, error) {
	conf := &Conf{MaxAge: 10}
	var errs []string
	for i, line := range pySplitLines(text) {
		no := i + 1
		line = pyStrip(strings.SplitN(line, "#", 2)[0])
		if line == "" {
			continue
		}
		if m := maxAgeRE.FindStringSubmatch(line); m != nil {
			n, err := strconv.Atoi(m[1])
			if err != nil {
				n = 0 // past the range of an int: no sane number of minutes
			}
			conf.MaxAge = n
			if n < 1 {
				errs = append(errs, fmt.Sprintf("line %d: max_age is in minutes, 1 or more", no))
			}
			continue
		}
		tok := pyFields(line)
		if tok[0] != "account" || len(tok) < 2 {
			errs = append(errs, fmt.Sprintf(`line %d: expected "account <name> ..." or "max_age = <minutes>"`, no))
			continue
		}
		// The threshold belongs to the weekly limit. A session is a 5-hour window that comes back
		// by itself, so by default it only counts when it is full (100 = no session threshold).
		acc := Account{Name: tok[1], Prio: -1, WeekThreshold: 90, SessionThreshold: 100, Engine: EngineClaude, order: len(conf.Accounts)}
		dirNo := ""
		if !nameRE.MatchString(acc.Name) {
			errs = append(errs, fmt.Sprintf("line %d: account name %s rejected: default or [a-z0-9][a-z0-9_-]{0,31}", no, pyRepr(acc.Name)))
		}
		if _, dup := conf.Find(acc.Name); dup {
			errs = append(errs, fmt.Sprintf("line %d: account %s is listed twice", no, pyRepr(acc.Name)))
		}
		for _, t := range tok[2:] {
			key, val, _ := strings.Cut(t, "=")
			val = strings.TrimRight(val, "%")
			n, numErr := strconv.Atoi(val)
			switch {
			case t == "hard":
				acc.Hard = true
			case t == "disabled":
				acc.Disabled = true
			case key == "prio" && isASCIIDigits(val) && numErr == nil:
				acc.Prio = n
			case (key == "week_threshold" || key == "session_threshold") && isASCIIDigits(val) && numErr == nil && n >= 1 && n <= 100:
				if key == "week_threshold" {
					acc.WeekThreshold = n
				} else {
					acc.SessionThreshold = n
				}
			case key == "engine" && (val == EngineClaude || val == EngineCodex):
				acc.Engine = val
			case strings.HasPrefix(t, "dir=") && len(t) > len("dir="):
				acc.Dir, dirNo = expandHome(t[len("dir="):], home), t
			default:
				errs = append(errs, fmt.Sprintf("line %d: %s not understood — prio=<n>, week_threshold=<1-100>, "+
					"session_threshold=<1-100>, hard, disabled, engine=claude|codex, dir=<codex home>", no, pyRepr(t)))
			}
		}
		// A Claude Code account's directory follows from its name (~/.claude-<name>); dir= is a
		// codex home only, and it has to be absolute: a relative one would depend on where hive runs.
		switch {
		case dirNo != "" && acc.Engine != EngineCodex:
			errs = append(errs, fmt.Sprintf("line %d: %s needs engine=codex — a Claude Code account lives in ~/.claude-<name>", no, pyRepr(dirNo)))
		case dirNo != "" && !strings.HasPrefix(acc.Dir, "/"):
			errs = append(errs, fmt.Sprintf("line %d: %s is not an absolute path (~/ is allowed)", no, pyRepr(dirNo)))
		}
		conf.Accounts = append(conf.Accounts, acc)
	}
	if len(conf.Accounts) == 0 && len(errs) == 0 {
		errs = append(errs, `no "account" line`)
	}
	if len(errs) > 0 {
		return nil, fail(1, "%s is broken:\n  %s\nFormat — %s", path, strings.Join(errs, "\n  "), Format)
	}
	for i := range conf.Accounts {
		if conf.Accounts[i].Prio < 0 {
			conf.Accounts[i].Prio = conf.Accounts[i].order + 1 // no prio = the position in the file
		}
	}
	sort.SliceStable(conf.Accounts, func(i, j int) bool { return conf.Accounts[i].Prio < conf.Accounts[j].Prio })
	return conf, nil
}

// expandHome expands a leading "~/" (or a bare "~") to home.
func expandHome(p, home string) string {
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/") && home != "":
		return strings.TrimRight(home, "/") + p[1:]
	}
	return p
}

// limits is the thresholds of an account as the human reads them: "week 80%", plus the session
// one when set.
func (a Account) limits() string {
	s := fmt.Sprintf("week %d%%", a.WeekThreshold)
	if a.SessionThreshold < 100 {
		s += fmt.Sprintf(", session %d%%", a.SessionThreshold)
	}
	return s
}

func (a Account) threshold(key string) int {
	if key == "session" {
		return a.SessionThreshold
	}
	return a.WeekThreshold
}
