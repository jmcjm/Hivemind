// Package cli builds the cobra command tree of the hive binary.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
)

// Build identifies the binary; main sets it from -ldflags.
type Build struct {
	Version string
	Commit  string
}

// App is what every command shares. Front is filled in by the root's pre-run, before a
// command's own Run.
type App struct {
	Config *config.Config
	Herdr  herdr.Client
	Build  Build
	Front  paths.Resolved

	plugins *plugin.Registry
	// pluginFront is the --front given before a plugin command's name, nil without one.
	pluginFront *string
}

// ExitError ends the process with Code. A non-empty Msg is printed as "hive: <Msg>" on stderr.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }

// skipSetup marks commands that run without herdr and without front resolution, like version.
// cobra's completion script generator and its hidden __complete requests skip it by name: a Tab
// must be instant and work with herdr absent or down, and it never creates directories.
const skipSetup = "hive/skip-setup"

// NewRoot returns the root command. extra commands (plugins, later work packages) are added
// beside the built-in ones.
func NewRoot(app *App, extra ...*cobra.Command) *cobra.Command {
	root := &cobra.Command{
		Use:   "hive",
		Short: "command a swarm of Claude Code agents in herdr",
		// No argument prints the help and exits 0; install verification relies on it.
		Run: func(cmd *cobra.Command, _ []string) { _ = cmd.Help() },
		// An unknown command is an error (exit 1), not the help with exit 0 as in bash.
		SilenceErrors:     true,
		SilenceUsage:      true,
		PersistentPreRunE: app.setup,
	}
	root.PersistentFlags().String("front", "", "act on that front (default: HIVE_FRONT, the front of this coordinator pane, or the default front)")
	_ = root.RegisterFlagCompletionFunc("front", app.completeFronts)

	root.AddCommand(versionCmd(app))
	root.AddCommand(accountsCmd(app), removedUsageCmd(), usageParseCmd())
	root.AddCommand(sendCmd(app), inboxCmd(app), statusCmd(app), waitCmd(app), reportCmd(app), peekCmd(app), muteCmd(app),
		frontCmd(app), frontsCmd(app))
	root.AddCommand(watchCmd(app), coordCmd(app), coordStartCmd(app))
	root.AddCommand(internalCmds(app)...)
	root.AddCommand(lifecycleCmds(app)...)
	root.AddCommand(gateCmd(app), sweepCmd(app), cleanCmd(app), scheduleCmd(app))
	root.AddCommand(hookCmd(app), installCmd(app))
	root.AddCommand(pluginCmd(app), stateCmd(app))
	root.AddCommand(extra...)
	// Main finds the app through the root's context to add the plugins' commands.
	root.SetContext(context.WithValue(context.Background(), appKey{}, app))
	return root
}

func markSkipSetup(c *cobra.Command) {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[skipSetup] = "1"
	for _, s := range c.Commands() {
		markSkipSetup(s)
	}
}

func needsSetup(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		switch c.Name() {
		case cobra.ShellCompRequestCmd, cobra.ShellCompNoDescRequestCmd, "help":
			return false
		case "completion": // cobra's own, added at Execute
			if c.Parent() != nil && !c.Parent().HasParent() {
				return false
			}
		}
		if c.Annotations[skipSetup] != "" {
			return false
		}
	}
	return true
}

// setup runs before every command: herdr must be on PATH, then the front is resolved and
// exported as HIVE_FRONT so child hive processes act on the same front.
func (app *App) setup(cmd *cobra.Command, _ []string) error {
	if !needsSetup(cmd) {
		return nil
	}
	if marker := filepath.Join(app.Config.Dir, paths.HCHiveMarker); isFile(marker) {
		if paths.NewMachine(app.Config).HasPanes() {
			return fmt.Errorf("HIVE_DIR %s holds this hive's swarm, but an hc-hive command run with that HIVE_DIR marked it as hc-hive's: remove %s", app.Config.Dir, marker)
		}
		return fmt.Errorf("HIVE_DIR %s is hc-hive's data directory (inherited from an hc-hive session): use hc-hive here, or unset HIVE_DIR to reach this hive", app.Config.Dir)
	}
	if _, err := exec.LookPath("herdr"); err != nil {
		return errors.New("herdr not found in PATH")
	}
	flag := cmd.Flag("front")
	fv, fset := flag.Value.String(), flag.Changed
	// A plugin command parses no flags: Main took the --front before its name out of its
	// arguments and left it here.
	if app.pluginFront != nil {
		fv, fset = *app.pluginFront, true
	}
	r, err := paths.Resolve(app.Config, paths.Args{
		Flag:    fv,
		FlagSet: fset,
		Command: topLevel(cmd).Name(),
	})
	if err != nil {
		return err
	}
	app.Front = r
	return os.Setenv("HIVE_FRONT", r.Name)
}

// topLevel returns the child of the root that cmd is, or descends from.
func topLevel(cmd *cobra.Command) *cobra.Command {
	for cmd.HasParent() && cmd.Parent().HasParent() {
		cmd = cmd.Parent()
	}
	return cmd
}

// Main runs the root on args and returns the process exit code, printing errors as
// "hive: <message>" on stderr.
func Main(root *cobra.Command, args []string, stderr io.Writer) int {
	if app := appOf(root); app != nil {
		app.addPluginCommands(root, args)
		args = app.pluginArgs(root, args)
	}
	root.SetArgs(args)
	err := root.Execute()
	if err == nil {
		return 0
	}
	var pc plugin.ExitCode
	if errors.As(err, &pc) {
		return int(pc)
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		if ee.Msg != "" {
			fmt.Fprintf(stderr, "hive: %s\n", ee.Msg)
		}
		return ee.Code
	}
	fmt.Fprintf(stderr, "hive: %s\n", err)
	return 1
}
