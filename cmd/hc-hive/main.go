// Command hc-hive runs a swarm of Claude Code agents in herdr-core (hc) and the Herdr app: a
// coordinator, and drones nested under it. It does only what hc cannot: briefs with mandatory
// boundaries, the drones' environment and hooks, and mail with a hook wake-up instead of typing.
// Listing, reading and ending terminals is plain hc (hc ls, hc read, hc kill).
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/hc/hive"
)

// Set by a release build: -ldflags "-X main.version=<tag>".
var version = "dev"

// selfName stands for "named after the session" in --remote-control without a value.
const selfName = "\x00self"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	root := newRoot()
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return 0
	}
	var ee *hive.ExitError
	if errors.As(err, &ee) {
		if ee.Msg != "" {
			fmt.Fprintf(os.Stderr, "hc-hive: %s\n", ee.Msg)
		}
		return ee.Code
	}
	fmt.Fprintf(os.Stderr, "hc-hive: %s\n", err)
	return 2
}

func env() (*hive.Env, error) {
	return hive.Load(os.Getenv, os.Stdout, os.Stderr)
}

// launchFlags are the flags of a Claude Code start: model and Remote Control.
func launchFlags(c *cobra.Command, o *hive.LaunchOptions) {
	c.Flags().StringVar(&o.Model, "model", "", "Claude Code model (default opus, HIVE_MODEL / HIVE_COORD_MODEL)")
	c.Flags().StringVar(&o.RemoteControl, "remote-control", "", "start with Claude Code's Remote Control, under this name (default: the session's name)")
	c.Flags().Lookup("remote-control").NoOptDefVal = selfName
}

// positional checks that exactly want words come before "--" and resolves --remote-control's
// default name. A bare --remote-control followed by a word leaves that word as an extra positional
// (the flag's value is optional): it is refused instead of reaching claude as a prompt.
func positional(c *cobra.Command, args []string, want int, o *hive.LaunchOptions, self string) ([]string, error) {
	n := c.ArgsLenAtDash()
	if n < 0 {
		n = len(args)
	}
	if n != want {
		if n > want && o.RemoteControl == selfName {
			return nil, &hive.ExitError{Code: 2, Msg: fmt.Sprintf("--remote-control takes its name as --remote-control=NAME; %q is not a %s argument", args[want], c.Name())}
		}
		return nil, &hive.ExitError{Code: 2, Msg: fmt.Sprintf("%s wants %d arguments before -- (usage: %s)", c.Name(), want, c.Use)}
	}
	if o.RemoteControl == selfName {
		o.RemoteControl = self
	}
	return args[n:], nil
}

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:           "hc-hive",
		Short:         "a swarm of Claude Code agents in herdr-core (hc) and the Herdr app",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.CompletionOptions.DisableDefaultCmd = true

	var co hive.LaunchOptions
	coordStart := &cobra.Command{
		Use:   "coord-start [--model M] [--remote-control[=name]] [-- <claude args>...]",
		Short: "start the coordinator in a terminal of its own (the app shows it in a 'hive' space)",
		RunE: func(c *cobra.Command, args []string) error {
			var err error
			if co.Extra, err = positional(c, args, 0, &co, hive.CoordName); err != nil {
				return err
			}
			e, err := env()
			if err != nil {
				return err
			}
			return e.CoordStart(co)
		},
	}
	launchFlags(coordStart, &co)

	var to hive.TaskOptions
	task := &cobra.Command{
		Use:   "task <drone> <brief|-> [--cwd DIR] [--model M] [--remote-control[=name]] [-- <claude args>...]",
		Short: "give a drone its brief: starts it under the coordinator, or wakes the running one with a letter",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			var err error
			if to.Extra, err = positional(c, args, 2, &to.LaunchOptions, args[0]); err != nil {
				return err
			}
			e, err := env()
			if err != nil {
				return err
			}
			return e.Task(args[0], args[1], os.Stdin, to)
		},
	}
	launchFlags(task, &to.LaunchOptions)
	task.Flags().StringVar(&to.Cwd, "cwd", "", "the drone's working directory (default: here)")

	var body, kind string
	send := &cobra.Command{
		Use:   "send <coord|drone|all> <subject> [--body TEXT]",
		Short: "write a letter; the recipient's hook hears it, nothing is typed",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env()
			if err != nil {
				return err
			}
			return e.Send(args[0], args[1], body, kind)
		},
	}
	send.Flags().StringVar(&body, "body", "", "the letter's text")
	send.Flags().StringVar(&kind, "kind", "msg", "the letter's kind (msg, decision …)")

	inbox := &cobra.Command{
		Use:   "inbox",
		Short: "read your letters (the coordinator's, or HIVE_DRONE's); they move to mail/.archive",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env()
			if err != nil {
				return err
			}
			return e.Inbox()
		},
	}

	hook := &cobra.Command{
		Use:    "hook <coord-ear|drone-ear|drone-stop>",
		Short:  "a Claude Code hook of the settings files hc-hive writes",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env()
			if err != nil {
				return nil // a hook never fails its session
			}
			if code := e.Hook(args[0], os.Stdin, os.Stderr); code != 0 {
				return &hive.ExitError{Code: code}
			}
			return nil
		},
	}

	ver := &cobra.Command{
		Use:   "version",
		Short: "print the version",
		Args:  cobra.NoArgs,
		Run:   func(c *cobra.Command, args []string) { fmt.Println("hc-hive " + version) },
	}
	root.AddCommand(coordStart, task, send, inbox, hook, ver)
	return root
}
