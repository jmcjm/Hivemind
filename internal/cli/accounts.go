package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/usage"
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
		Use:   "accounts",
		Short: "accounts table and the one a spawn takes",
		RunE: func(cmd *cobra.Command, _ []string) error {
			e := app.Accounts()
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
			_, noColor := os.LookupEnv("NO_COLOR")
			noColor = noColor && os.Getenv("NO_COLOR") != ""
			accounts.Table(out, conf, e.LoadCache(), accounts.TableOptions{
				Color:  out == os.Stdout && isTerminal(os.Stdout) && !noColor,
				Pinned: app.Config.String("HIVE_ACCOUNT", ""),
				Home:   app.Config.Home,
				Now:    time.Now().Unix(),
			})
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	c.Flags().BoolVar(&refresh, "refresh", false, "measure every enabled account now")
	c.Flags().BoolVar(&pick, "pick", false, "the account a spawn would take, and why")
	badArgs(c, "accounts")
	return c
}

func usageCmd(app *App) *cobra.Command {
	var account, timeoutArg, cwd string
	c := &cobra.Command{
		Use:   "usage",
		Short: "measure the account limits",
		RunE: func(cmd *cobra.Command, _ []string) error {
			e := app.Accounts()
			timeout := e.Timeout()
			if !cmd.Flags().Changed("account") {
				account = app.Config.String("HIVE_ACCOUNT", "")
			}
			if cmd.Flags().Changed("cwd") && cwd == "" {
				return &ExitError{Code: 1, Msg: "--cwd needs a path"}
			}
			if cmd.Flags().Changed("timeout") {
				if timeoutArg == "" {
					return &ExitError{Code: 1, Msg: "--timeout needs seconds"}
				}
				n, err := strconv.Atoi(timeoutArg)
				if err != nil || strings.TrimLeft(timeoutArg, "0123456789") != "" {
					return &ExitError{Code: 2, Msg: "usage: --timeout takes whole seconds, not '" + timeoutArg + "'"}
				}
				timeout = n
			}
			// A codex account listed in accounts.conf reports its limits itself.
			if conf, err := accounts.LoadConf(e.Conf, ""); err == nil {
				if a, ok := conf.Find(accounts.Label(normalAccount(account))); ok && a.Engine == accounts.EngineCodex {
					fmt.Fprintf(cmd.OutOrStdout(), "account: %s (codex)\n", a.Name)
					text, code, why := e.CodexUsage(a, timeout)
					if code != 0 {
						fmt.Fprintln(os.Stderr, "hive: usage: "+why)
						return &ExitError{Code: 1}
					}
					fmt.Fprint(cmd.OutOrStdout(), text)
					return nil
				}
			}
			if code, msg := e.Precheck(account, cwd); code != 0 {
				fmt.Fprintln(os.Stderr, msg)
				return &ExitError{Code: 1}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "account: %s\n", accounts.Label(normalAccount(account)))
			stop := e.Sessions.OnSignal(nil)
			defer stop()
			res := e.Measure(account, timeout, cwd)
			for _, l := range res.Errs {
				fmt.Fprintln(os.Stderr, l)
			}
			if res.Code != 0 {
				return &ExitError{Code: 1}
			}
			// Print the panel compactly: the section label, its percentage and its reset time.
			fmt.Fprint(cmd.OutOrStdout(), usage.Compact(res.Panel))
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	c.Flags().StringVar(&account, "account", "", "the account to measure (default: HIVE_ACCOUNT, else the default account)")
	c.Flags().StringVar(&timeoutArg, "timeout", "", "seconds for each step (default HIVE_USAGE_TIMEOUT, 45)")
	c.Flags().StringVar(&cwd, "cwd", "", "measure in this directory, which the account already trusts")
	_ = c.RegisterFlagCompletionFunc("account", func(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return accountCandidates(app, cmd)
	})
	_ = c.RegisterFlagCompletionFunc("timeout", cobra.NoFileCompletions)
	_ = c.MarkFlagDirname("cwd")
	badArgs(c, "usage")
	return c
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
