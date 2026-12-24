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
	var o accounts.Command
	c := &cobra.Command{
		Use:   "accounts [--refresh [account...]] [--pick]",
		Short: "accounts table and the one a spawn takes",
		RunE: func(cmd *cobra.Command, names []string) error {
			o.Names = names
			return engineExit(app.Accounts().Run(cmd.OutOrStdout(), o), 1)
		},
		ValidArgsFunction: func(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if !o.Refresh {
				return nil, noFiles
			}
			return accountCandidates(app, cmd)
		},
	}
	c.Flags().BoolVar(&o.Refresh, "refresh", false, "measure every enabled account now, or only the accounts named after it")
	c.Flags().BoolVar(&o.Pick, "pick", false, "the account a spawn would take, and why")
	badArgs(c, "accounts")
	c.Args = func(_ *cobra.Command, args []string) error {
		o.Names = args
		if why := o.CheckArgs(); why != "" {
			return &ExitError{Code: 2, Msg: why}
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
