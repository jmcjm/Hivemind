package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/jmcjm/Hivemind/internal/accounts"
)

// SkillDir is the directory the running hive binary lives in, through symlinks: the shipped data
// files (accounts.conf.example, the settings files) lie next to it. "" when it cannot be found.
func SkillDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Dir(exe)
}

// Accounts is the accounts engine of this process, on the machine's paths.
func (app *App) Accounts() *accounts.Engine {
	return accounts.New(app.Config, app.Front.Machine, SkillDir(), os.Stderr)
}

// engineExit turns an error of the accounts engine into the exit the command gives, with code
// as the exit code (the bash commands mapped the engine's codes to their own).
func engineExit(err error, code int) error {
	if err == nil {
		return nil
	}
	if _, print := accounts.ExitCode(err); print {
		msg := err.Error()
		var ae *accounts.Error
		if errors.As(err, &ae) {
			msg = "accounts: " + ae.Msg
		}
		return &ExitError{Code: code, Msg: msg}
	}
	return &ExitError{Code: code}
}

// badArgs makes a command answer an unknown flag or argument as the bash hive did: exit 2 with
// "hive: <prefix>: unknown argument <arg>".
func badArgs(c *cobra.Command, prefix string) {
	c.Args = func(_ *cobra.Command, args []string) error {
		if len(args) > 0 {
			return &ExitError{Code: 2, Msg: prefix + ": unknown argument " + args[0]}
		}
		return nil
	}
	c.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		var ne *pflag.NotExistError
		if errors.As(err, &ne) {
			name := "--" + ne.GetSpecifiedName()
			if len(ne.GetSpecifiedName()) == 1 && ne.GetSpecifiedShortnames() != "" {
				name = "-" + ne.GetSpecifiedName()
			}
			return &ExitError{Code: 2, Msg: prefix + ": unknown argument " + name}
		}
		return &ExitError{Code: 2, Msg: prefix + ": " + err.Error()}
	})
}

func accountsCmd(app *App) *cobra.Command {
	var refresh, pick bool
	c := &cobra.Command{
		Use:   "accounts [--refresh [account...]] [--pick]",
		Short: "accounts table and the one a spawn takes",
		RunE: func(cmd *cobra.Command, names []string) error {
			e := app.Accounts()
			if len(names) > 0 {
				return refreshNamed(app, e, cmd, names)
			}
			conf, err := e.Check()
			if err != nil {
				return engineExit(err, 1)
			}
			if refresh || pick {
				stop := e.Sessions.OnSignal(nil)
				defer stop()
			}
			if refresh {
				if err := e.Refresh(true); err != nil {
					return engineExit(err, 1)
				}
			}
			out := cmd.OutOrStdout()
			if pick {
				// The spawn's own answer, measurement included, not the table's reading of an old cache.
				if pinned := app.Config.String("HIVE_ACCOUNT", ""); pinned != "" {
					fmt.Fprintf(out, "%s — HIVE_ACCOUNT pins it; the automatic selection is off\n", accounts.Label(pinned))
					return nil
				}
				name, reason, err := e.Pick("", "")
				if err != nil {
					return engineExit(err, 1)
				}
				fmt.Fprintf(out, "%s — %s\n", name, reason)
				return nil
			}
			if refresh { // the table reads the config again after a measurement, as bash did
				if conf, err = e.Check(); err != nil {
					return engineExit(err, 1)
				}
			}
			printTable(app, out, conf, e.LoadCache())
			return nil
		},
		ValidArgsFunction: func(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if !refresh {
				return nil, noFiles
			}
			return accountCandidates(app, cmd)
		},
	}
	c.Flags().BoolVar(&refresh, "refresh", false, "measure every enabled account now, or only the accounts named after it")
	c.Flags().BoolVar(&pick, "pick", false, "the account a spawn would take, and why")
	badArgs(c, "accounts")
	// Account names are taken after --refresh only; anything else is refused as before.
	c.Args = func(_ *cobra.Command, args []string) error {
		switch {
		case len(args) > 0 && !refresh:
			return &ExitError{Code: 2, Msg: "accounts: unknown argument " + args[0]}
		case len(args) > 0 && pick:
			return &ExitError{Code: 2, Msg: "accounts: unknown argument " + args[0] + " (account names go with --refresh, not with --pick)"}
		}
		return nil
	}
	return c
}

// removedUsageCmd answers `hive usage`, folded into `hive accounts`: exit 1 as any unknown
// command, with the line that says where its job went. Hidden: neither help nor completion offers it.
func removedUsageCmd() *cobra.Command {
	c := &cobra.Command{
		Use:                "usage",
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(*cobra.Command, []string) error {
			return &ExitError{Code: 1, Msg: `unknown command "usage": it is part of hive accounts now — the table shows every account's limits, hive accounts --refresh <account> measures one`}
		},
	}
	markSkipSetup(c)
	return c
}

// normalAccount maps "default" to "", the default account's name in accounts.conf.
// printTable writes the accounts table to out.
func printTable(app *App, out io.Writer, conf *accounts.Conf, cache *accounts.Cache) {
	_, noColor := os.LookupEnv("NO_COLOR")
	noColor = noColor && os.Getenv("NO_COLOR") != ""
	accounts.Table(out, conf, cache, accounts.TableOptions{
		Color:  out == os.Stdout && isTerminal(os.Stdout) && !noColor,
		Pinned: app.Config.String("HIVE_ACCOUNT", ""),
		Home:   app.Config.Home,
		Now:    time.Now().Unix(),
	})
}

// refreshNamed is `hive accounts --refresh <account>...`: the named accounts measured now, the
// table when accounts.conf exists, and a line for each named account the table does not show
// (not in accounts.conf, or disabled there): what `hive usage --account` used to answer. Such an
// account is measured without accounts.conf, and its numbers never make it pickable.
func refreshNamed(app *App, e *accounts.Engine, cmd *cobra.Command, names []string) error {
	only := make([]string, 0, len(names))
	for _, n := range names {
		if !accounts.ValidName(n) {
			return &ExitError{Code: 1, Msg: "accounts: '" + n + "' is not an account name: [a-z0-9][a-z0-9_-]{0,31}"}
		}
		if n = accounts.Label(normalAccount(n)); !slices.Contains(only, n) {
			only = append(only, n)
		}
	}
	stop := e.Sessions.OnSignal(nil)
	defer stop()
	if err := e.RefreshAccounts(only); err != nil {
		return engineExit(err, 1)
	}
	out := cmd.OutOrStdout()
	conf := &accounts.Conf{}
	if e.Exists() {
		c, err := e.Check()
		if err != nil {
			return engineExit(err, 1)
		}
		conf = c
	}
	cache := e.LoadCache()
	if len(conf.Accounts) > 0 {
		printTable(app, out, conf, cache)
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
		fmt.Fprintf(out, "%s%s: %s\n", n, where, accounts.Describe(cache.Get(n), now))
	}
	return nil
}

func normalAccount(a string) string {
	if a == "default" {
		return ""
	}
	return a
}

// usageParseCmd is `hive _usage-parse <file> [epoch]`: the panel parser on its own, for the tests.
func usageParseCmd() *cobra.Command {
	c := &cobra.Command{
		Use:    "_usage-parse <file> [epoch]",
		Hidden: true,
		Args:   cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 || args[0] == "" {
				return &ExitError{Code: 1, Msg: "missing panel file"}
			}
			at := time.Now().Unix()
			if len(args) > 1 && args[1] != "" {
				n, err := strconv.ParseInt(strings.TrimSpace(args[1]), 10, 64)
				if err != nil {
					return &ExitError{Code: 1, Msg: "accounts: not an epoch: " + args[1]}
				}
				at = n
			}
			data, err := os.ReadFile(args[0])
			if err != nil {
				var pe *os.PathError
				if errors.As(err, &pe) {
					err = pe.Err
				}
				return &ExitError{Code: 1, Msg: fmt.Sprintf("accounts: %s cannot be read: %v", args[0], err)}
			}
			p, why := accounts.ParsePanel(accounts.Decode(data), at)
			if why != "" {
				return &ExitError{Code: 1, Msg: "accounts: " + why}
			}
			_, err = cmd.OutOrStdout().Write(p.JSON())
			return err
		},
	}
	c.FParseErrWhitelist.UnknownFlags = true
	c.DisableFlagParsing = true
	return c
}

// isTerminal reports whether f is a terminal.
func isTerminal(f *os.File) bool {
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&t)))
	return errno == 0
}
