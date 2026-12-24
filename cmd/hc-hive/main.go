// Command hc-hive runs a swarm of Claude Code agents in herdr-core (hc) and the Herdr app: a
// coordinator, and drones nested under it. It does only what hc cannot: briefs with mandatory
// boundaries, the drones' environment and hooks, and mail with a hook wake-up instead of typing.
// Listing, reading and ending terminals is plain hc (hc ls, hc read, hc kill).
package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/gate"
	"github.com/jmcjm/Hivemind/internal/hc/hive"
	"github.com/jmcjm/Hivemind/internal/install"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Set by a release build: -ldflags "-X main.version=<tag>".
var version = "dev"

const gateUsage = "usage: hc-hive gate enter|release|status|queue|force-release [description]"

// selfName stands for "named after the session" in --remote-control without a value.
const selfName = "\x00self"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	root := newRoot()
	root.SetArgs(addPluginCommands(root, args))
	err := root.Execute()
	if err == nil {
		return 0
	}
	var ee *hive.ExitError
	var pe plugin.ExitCode
	if errors.As(err, &pe) {
		return int(pe)
	}
	if errors.As(err, &ee) {
		if ee.Msg != "" {
			fmt.Fprintf(os.Stderr, "hc-hive: %s\n", ee.Msg)
		}
		return ee.Code
	}
	fmt.Fprintf(os.Stderr, "hc-hive: %s\n", err)
	return 2
}

// front is the global --front flag.
var front string

// env is the environment of a command acting on the front --front or HIVE_FRONT names; create
// lets coord-start make a named front that does not exist yet.
func env(c *cobra.Command, create bool) (*hive.Env, error) {
	e, err := hive.Load(os.Getenv, os.Stdout, os.Stderr)
	if err != nil {
		return nil, err
	}
	if err := e.UseFront(front, c.Flags().Changed("front"), create); err != nil {
		return nil, err
	}
	return e, nil
}

// launchFlags are the flags of a Claude Code start: model and Remote Control.
func launchFlags(c *cobra.Command, o *hive.LaunchOptions) {
	c.Flags().StringVar(&o.Model, "model", "", "Claude Code model (default opus, HIVE_MODEL / HIVE_COORD_MODEL)")
	c.Flags().StringVar(&o.RemoteControl, "remote-control", "", "start with Claude Code's Remote Control, under this name (default: the session's name)")
	c.Flags().Lookup("remote-control").NoOptDefVal = selfName
}

// positional checks that exactly want words come before "--" and resolves --remote-control's
// default name (coord-start passes "" and leaves it to CoordStart). A bare --remote-control
// followed by a word leaves that word as an extra positional (the flag's value is optional): it is
// refused instead of reaching claude as a prompt.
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
	root.PersistentFlags().StringVar(&front, "front", "", "the front to act on (default: HIVE_FRONT, else the default front)")

	var co hive.LaunchOptions
	coordStart := &cobra.Command{
		Use:   "coord-start [--fresh] [--engine E] [--model M] [--remote-control[=name]] [-- <claude args>...]",
		Short: "start the coordinator in a terminal of its own (the app shows it in a 'hive' space), on Claude Code with Remote Control",
		Long: "Start the coordinator in a terminal of its own (the app shows it in a 'hive' space).\n\n" +
			"While it runs, its mail listener watches the front's drones: a letter wakes it when one ended without\n" +
			"a report, or is stuck: silent since its start, blocked on a dialog, idle without a\n" +
			"report, or longer than HIVE_WORKING_WARN (1 h) in one turn or HIVE_SWEEP_BGWAIT (2 h) on its\n" +
			"background shells; again after HIVE_SWEEP_RENOTIFY (1 h).",
		RunE: func(c *cobra.Command, args []string) error {
			var err error
			if co.Extra, err = positional(c, args, 0, &co, ""); err != nil {
				return err
			}
			e, err := env(c, true)
			if err != nil {
				return err
			}
			install.WarnClassicDir(install.Options{Home: e.Machine.Home, Out: e.Out, Err: e.Err})
			return e.CoordStart(co)
		},
	}
	launchFlags(coordStart, &co)
	coordStart.Flags().Lookup("remote-control").Usage = "the session's name in Claude Code's Remote Control, which is always on (default: hive-coord, hive-coord-<front> in a named front)"
	coordStart.Flags().Lookup("model").Usage = "the model (Claude Code: default opus, HIVE_COORD_MODEL; codex: default the account's own; opencode: <provider>/<model>, required)"
	coordStart.Flags().StringVar(&co.Engine, "engine", "", "the agent the coordinator runs on: claude, codex or opencode (default: a lost coordinator's own, else claude)")
	coordStart.Flags().BoolVar(&co.Fresh, "fresh", false, "start a new conversation although the lost coordinator's could be resumed")

	var to hive.TaskOptions
	task := &cobra.Command{
		Use:   "task <drone> <brief file|-|brief text> [--cwd DIR] [--on MACHINE] [--engine E] [--account NAME [--force]] [--model M] [--remote-control[=name]] [-- <claude args>...]",
		Short: "give a drone its brief: starts it under the coordinator, or wakes the running one with a letter",
		Long: "Give a drone its brief: starts it under the coordinator, or wakes the running one with a letter.\n\n" +
			"The brief is a file path, '-' for stdin, or the brief's own text (an argument with whitespace that\n" +
			"is not a file). A drone name is also its hc terminal name: 1-32 of a-z 0-9 - _ starting with a\n" +
			"letter, not coord/all/lock, and not shaped like an hc terminal id (t1, t2b).\n\n" +
			"A drone runs Claude Code unless --engine (or HIVE_ENGINE) says opencode or codex. --account and\n" +
			"--force take Claude or codex accounts, by engine, and do not apply to opencode; --remote-control\n" +
			"and the arguments after -- are for Claude Code only.\n\n" +
			"--on starts a drone on another machine of this core (hc machine ls), in the directory --cwd names\n" +
			"there, on an account logged in there; later tasks and revive find it by its name. The machine can\n" +
			"read the coordinator's screen and write into its prompt: add only one you trust as your own account.\n\n" +
			"HIVE_DRONE_DISALLOWED_TOOLS (comma list, default PushNotification for Claude Code) names the tools\n" +
			"a drone runs without; a --disallowedTools after -- adds to it.",
		Args: cobra.MinimumNArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			var err error
			if to.Extra, err = positional(c, args, 2, &to.LaunchOptions, args[0]); err != nil {
				return err
			}
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.Task(args[0], args[1], os.Stdin, to)
		},
	}
	launchFlags(task, &to.LaunchOptions)
	task.Flags().StringVar(&to.Cwd, "cwd", "", "the drone's working directory (default: here)")
	task.Flags().StringVar(&to.On, "on", "", "the machine a new drone runs on, by its name in hc machine ls (default: this one); needs --cwd")
	task.Flags().StringVar(&to.Engine, "engine", "", "the agent a new drone runs: claude, opencode or codex (default HIVE_ENGINE, else claude); opencode needs --model <provider>/<model> or HIVE_OPENCODE_MODEL")
	task.Flags().StringVar(&to.Account, "account", "", "the account to start on: default, or NAME for ~/.claude-NAME (codex: ~/.codex-NAME); without it HIVE_ACCOUNT (codex: HIVE_CODEX_ACCOUNT), else the pick from accounts.conf")
	task.Flags().BoolVar(&to.Force, "force", false, "start on a named account that has no room")

	var body, kind string
	send := &cobra.Command{
		Use:   "send <coord|drone|all> <subject> [--body TEXT]",
		Short: "write a letter; the recipient's hook hears it, nothing is typed",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.Send(args[0], args[1], body, kind)
		},
	}
	send.Flags().StringVar(&body, "body", "", "the letter's text")
	send.Flags().StringVar(&kind, "kind", "msg", "the letter's kind (msg, decision …)")

	var from string
	var wait int
	inbox := &cobra.Command{
		Use:   "inbox [--from SENDER] [--wait[=SECONDS]]",
		Short: "read your letters (the coordinator's, or HIVE_DRONE's); the ones shown move to mail/.archive",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.Inbox(from, time.Duration(wait)*time.Second)
		},
	}
	inbox.Flags().StringVar(&from, "from", "", "only letters from this sender (coord, a drone, <front>:<name>); the others stay unread")
	inbox.Flags().IntVar(&wait, "wait", 0, "wait up to this many seconds for a letter (default 600 with a bare --wait); exit 1 when none came")
	inbox.Flags().Lookup("wait").NoOptDefVal = "600"

	var ro hive.ReviveOptions
	revive := &cobra.Command{
		Use:   "revive <drone> [--account NAME] [--force]",
		Short: "bring a drone back in its conversation, in a new terminal under the coordinator (after hc kill, a crash, or to another account)",
		Args:  cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.Revive(args[0], ro)
		},
	}
	revive.Flags().StringVar(&ro.Account, "account", "", "the Claude account to go on on (it must see the session: a shared projects/)")
	revive.Flags().BoolVar(&ro.Force, "force", false, "revive on a named account that has no room")

	var force bool
	move := &cobra.Command{
		Use:   "move <drone> <front> [--force]",
		Short: "hand a drone to another front: its files and mail go along, a running one goes on under that front's coordinator",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.Move(args[0], args[1], force)
		},
	}
	const forceHelp = "also when that loses the turn it is in, a dialog or background work"
	move.Flags().BoolVar(&force, "force", false, forceHelp)
	rename := &cobra.Command{
		Use:   "rename <drone> <new name> [--force]",
		Short: "give a drone another name: its files, mail and gate window go along, a running one goes on in its conversation",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.Rename(args[0], args[1], force)
		},
	}
	rename.Flags().BoolVar(&force, "force", false, forceHelp)
	adopt := &cobra.Command{
		Use:   "adopt <name> <terminal> [--force]",
		Short: "make a drone of a Claude Code somebody started in a terminal of this core",
		Long: "Make a drone of a Claude Code somebody started in a terminal of this core (hc ls).\n\n" +
			"The session is ended and goes on at once in its conversation, in a new terminal under the coordinator,\n" +
			"with a drone's hooks, mail and report. It keeps its account, its directory and the model that answered\n" +
			"last, and runs without permission prompts from then on. Text typed into its prompt but not sent is\n" +
			"lost. In a shell somebody typed claude into, only Claude Code is ended.",
		Args: cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.Adopt(args[0], args[1], force)
		},
	}
	adopt.Flags().BoolVar(&force, "force", false, forceHelp+", or flags the session was started with")

	hook := &cobra.Command{
		Use:    "hook <coord-ear|coord-session|drone-ear|drone-stop|drone-event|drone-deny|resume>",
		Short:  "a hook of the settings files and plugins hc-hive writes",
		Hidden: true,
		// The opencode plugin and codex's hooks are today's hive's too: they name their --engine.
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
		Args:               cobra.MinimumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return nil // a hook never fails its session
			}
			if code := e.Hook(args[0], args[1:], os.Stdin, os.Stdout, os.Stderr); code != 0 {
				return &hive.ExitError{Code: code}
			}
			return nil
		},
	}

	outpost := &cobra.Command{
		Use:    "outpost <check|prepare|revive|link> <sha256>",
		Short:  "a coordinator's request about its drones on this machine, run through hc",
		Hidden: true,
		Args:   cobra.ArbitraryArgs,
		RunE:   func(_ *cobra.Command, args []string) error { return hive.Outpost(args, os.Stdin, os.Stdout) },
	}

	droneRun := &cobra.Command{
		Use:    "drone-run <drone|coord>",
		Short:  "the program of an opencode or codex agent's terminal: reports how to resume it, then runs the agent",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.AgentRun(args[0])
		},
	}

	gateCmd := &cobra.Command{
		Use:   "gate enter|release|status|queue|force-release [description]",
		Short: "the machine window for full gates, one queue with today's hive",
		Long: "The machine gate shared with today's hive (its gate.log, queue and HIVE_GATE_CAPACITY): a window held by\n" +
			"a drone of either hive counts for both. enter '<what, ~N min>' (exit 3 at capacity), release, status\n" +
			"(0 when enter would let you in, 3 when not), queue [list|set <names…>|pop|clear], force-release <drone> '<reason>'.",
		Args: cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if len(args) == 0 || args[0] == "" {
				return &hive.ExitError{Code: gate.Usage, Msg: gateUsage}
			}
			e, err := env(c, false)
			if err != nil {
				return err
			}
			g := e.Gate()
			sub, rest := args[0], args[1:]
			var rc int
			switch sub {
			case "enter":
				rc = g.Enter(strings.Join(rest, " "))
			case "release":
				rc = g.Release(strings.Join(rest, " "))
			case "force-release":
				if len(rest) == 0 || rest[0] == "" {
					return &hive.ExitError{Code: gate.Usage, Msg: "usage: hc-hive gate force-release <drone> '<reason>'"}
				}
				rc = g.ForceRelease(rest[0], strings.Join(rest[1:], " "))
			case "status":
				rc = g.Status()
			case "queue":
				rc = g.Queue(rest)
			default:
				return &hive.ExitError{Code: gate.Usage, Msg: gateUsage}
			}
			if rc != 0 {
				return &hive.ExitError{Code: rc}
			}
			return nil
		},
	}
	// A description is free text: nothing after the subcommand is read as a flag.
	gateCmd.Flags().SetInterspersed(false)

	guide := &cobra.Command{
		Use:   "guide",
		Short: "how to run a swarm: briefs, letters, what to do when something is stuck (for the coordinator)",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			e.Guide()
			return nil
		},
	}

	var ac accounts.Command
	accountsCmd := &cobra.Command{
		Use:   "accounts [--refresh [account...]] [--pick]",
		Short: "the accounts of accounts.conf: limits, resets, and the one a new drone takes",
		Long: "The accounts of accounts.conf with their weekly limits as last measured, when these reset, and the one a\n" +
			"new drone without --account starts on (SELECTED). --refresh measures every enabled account now, or only\n" +
			"the accounts named after it, also one accounts.conf does not list. --pick prints what a new drone would\n" +
			"take and why; it measures first when the last measurement is older than max_age.",
		Args: func(_ *cobra.Command, args []string) error {
			ac.Names = args
			if why := ac.CheckArgs(); why != "" {
				return &hive.ExitError{Code: 2, Msg: why}
			}
			return nil
		},
		RunE: func(c *cobra.Command, _ []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.Accounts(ac)
		},
	}
	accountsCmd.Flags().BoolVar(&ac.Refresh, "refresh", false, "measure every enabled account now, or only the accounts named after it")
	accountsCmd.Flags().BoolVar(&ac.Pick, "pick", false, "the account a new drone would take, and why")

	ver := &cobra.Command{
		Use:   "version",
		Short: "print the version",
		Args:  cobra.NoArgs,
		Run:   func(c *cobra.Command, args []string) { fmt.Println("hc-hive " + version) },
	}
	var asJSON bool
	state := &cobra.Command{
		Use:   "state [--json]",
		Short: "every front, drone, live status and report as JSON (what plugins read, as from hive state --json)",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			b, err := json.Marshal(e.State(ctx), jsontext.WithIndent("  "))
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(append(b, '\n'))
			return err
		},
	}
	state.Flags().BoolVar(&asJSON, "json", true, "JSON output (the only one)")

	pluginRun := &cobra.Command{
		Use:   "run <plugin> <job>",
		Short: "run a job of an enabled plugin (HIVE_PLUGINS), as its systemd timer does",
		Args:  cobra.ExactArgs(2),
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.RunJob(args[0], args[1])
		},
	}
	pluginCmd := &cobra.Command{Use: "plugin <run>", Short: "the machine's plugins (today's hive plugins, unchanged)", Args: cobra.NoArgs}
	pluginCmd.AddCommand(pluginRun)

	var clean hive.CleanOptions
	cleanCmd := &cobra.Command{
		Use:   "clean [--apply]",
		Short: "list what finished drones left behind and may go; --apply removes it",
		Long: "List what finished drones left behind and may go, in every front; --apply removes it, and so does a\n" +
			"daily timer (hc-hive install).\n\n" +
			"A drone is finished when its terminal has ended and its report answers its brief. After\n" +
			"HIVE_CLEAN_TMP_DAYS (7) its work and temporary files go; reports, brief and record stay. After\n" +
			"HIVE_CLEAN_REPORT_DAYS (30) these move to archive/, where they are kept, and its mailbox and old\n" +
			"read letters go. Worktrees of finished drones go only under HIVE_CLEAN_WORKTREES (unset: none).\n" +
			"Left alone: a drone that lives, has no report or is on another machine, and what it works in; unread\n" +
			"letters; git work that is not committed, or on no remote; anything with a mount in it.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, args []string) error {
			e, err := env(c, false)
			if err != nil {
				return err
			}
			return e.Clean(clean)
		},
	}
	cleanCmd.Flags().BoolVar(&clean.Apply, "apply", false, "remove what is listed")
	cleanCmd.Flags().BoolVar(&clean.Timer, "timer", false, "what the daily timer does, as HIVE_CLEAN_TIMER says: on (default), dry-run or off")
	cleanCmd.MarkFlagsMutuallyExclusive("apply", "timer")

	root.AddCommand(coordStart, task, send, inbox, revive, move, rename, adopt, accountsCmd, guide, gateCmd, hook, outpost, droneRun, cleanCmd, installCmd(), ver, state, pluginCmd)
	completions(root)
	return root
}

// addPluginCommands adds the commands of the enabled plugins (hc-hive ct …, hc-hive slack …),
// only when the first word is not a built-in command: a built-in one is never shadowed, and a
// built-in command runs no plugin process. A plugin command runs with HIVE_FRONT set to the
// front --front names, so its own hc-hive calls act on it; --front itself is taken out of the
// arguments it gets, which are the args returned. A Tab (cobra's __complete request) asks no plugin.
func addPluginCommands(root *cobra.Command, args []string) []string {
	w, fr, frSet, at := "", "", false, 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--front" && i+1 < len(args):
			fr, frSet = args[i+1], true
			i++
			continue
		case strings.HasPrefix(a, "--front="):
			fr, frSet = strings.TrimPrefix(a, "--front="), true
			continue
		case strings.HasPrefix(a, "-"):
			return args
		}
		w, at = a, i
		break
	}
	if w == "" || w == "help" || w == cobra.ShellCompRequestCmd || w == cobra.ShellCompNoDescRequestCmd {
		return args
	}
	for _, c := range root.Commands() {
		if c.Name() == w {
			return args
		}
	}
	e, err := hive.Load(os.Getenv, os.Stdout, os.Stderr)
	if err != nil || e.UseFront(fr, frSet, false) != nil {
		return args
	}
	os.Setenv("HIVE_FRONT", e.Front.Label())
	reg := e.Plugins()
	for _, p := range reg.Plugins() {
		cm, ok := p.(plugin.Commander)
		if !ok || !p.Manifest().Has(hiveplugin.CapCommand) {
			continue
		}
		for _, c := range cm.Commands(reg.Host()) {
			if c.Name() == w {
				root.AddCommand(c)
				return args[at:]
			}
		}
	}
	return args
}
