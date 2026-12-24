package accounts

import (
	"fmt"
	"io"
	"os"
	"slices"
	"syscall"
	"time"
	"unsafe"
)

// Command is one run of the accounts command: the table, after a measurement with Refresh (of every
// enabled account, or of Names), or with Pick the account a drone would start on now, and why.
type Command struct {
	Refresh, Pick bool
	Names         []string
}

// CheckArgs is what an accounts command line with these options refuses: account names go with
// --refresh alone. "" when it is fine.
func (c Command) CheckArgs() string {
	switch {
	case len(c.Names) > 0 && !c.Refresh:
		return "accounts: unknown argument " + c.Names[0]
	case len(c.Names) > 0 && c.Pick:
		return "accounts: unknown argument " + c.Names[0] + " (account names go with --refresh, not with --pick)"
	}
	return ""
}

// Run runs c. An error follows the rules of ExitCode.
func (e *Engine) Run(out io.Writer, c Command) error {
	if len(c.Names) > 0 {
		return e.refreshNamed(out, c)
	}
	conf, err := e.Check()
	if err != nil {
		return err
	}
	if c.Refresh || c.Pick {
		defer e.Sessions.OnSignal(nil)()
	}
	if c.Refresh {
		if err := e.Refresh(true); err != nil {
			return err
		}
	}
	if c.Pick {
		// The start's own answer, measurement included, not the table's reading of an old cache.
		if pinned := e.Config.String("HIVE_ACCOUNT", ""); pinned != "" {
			fmt.Fprintf(out, "%s — HIVE_ACCOUNT pins it; the automatic selection is off\n", Label(pinned))
			return nil
		}
		name, reason, err := e.Pick("", "")
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "%s — %s\n", name, reason)
		return nil
	}
	if c.Refresh { // the file may have changed during the measurement
		if conf, err = e.Check(); err != nil {
			return err
		}
	}
	e.table(out, conf, e.LoadCache())
	return nil
}

func (e *Engine) table(out io.Writer, conf *Conf, cache *Cache) {
	Table(out, conf, cache, TableOptions{Color: isTerminal(out) && os.Getenv("NO_COLOR") == "", Prog: e.prog(),
		Pinned: e.Config.String("HIVE_ACCOUNT", ""), Home: e.Config.Home, Now: time.Now().Unix()})
}

// refreshNamed measures the named accounts now and prints the table when accounts.conf exists, and
// a line for each named account the table does not show (not in accounts.conf, or disabled there).
// Such an account is measured without accounts.conf, and its numbers never make it pickable.
func (e *Engine) refreshNamed(out io.Writer, c Command) error {
	only := make([]string, 0, len(c.Names))
	for _, n := range c.Names {
		if !ValidName(n) {
			return fail(1, "'%s' is not an account name: [a-z0-9][a-z0-9_-]{0,31}", n)
		}
		if n = Label(normal(n)); !slices.Contains(only, n) {
			only = append(only, n)
		}
	}
	defer e.Sessions.OnSignal(nil)()
	if err := e.RefreshAccounts(only); err != nil {
		return err
	}
	conf := &Conf{}
	if e.Exists() {
		var err error
		if conf, err = e.Check(); err != nil {
			return err
		}
	}
	cache := e.LoadCache()
	if len(conf.Accounts) > 0 {
		e.table(out, conf, cache)
	}
	now := time.Now().Unix()
	for _, n := range only {
		where := " (not in accounts.conf)"
		if a, ok := conf.Find(n); ok {
			if !a.Disabled {
				continue
			}
			where = " (disabled in accounts.conf)"
		}
		fmt.Fprintf(out, "%s%s: %s\n", n, where, Describe(cache.Get(n), now))
	}
	return nil
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&t)))
	return errno == 0
}
