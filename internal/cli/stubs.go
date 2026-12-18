package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

// The commands of the bash hive that the Go build does not implement yet. Each is in the tree so
// that the help lists it and Tab completes it, and each refuses to run: exit 1 with a message
// saying so. A later work package replaces a stub with the real command, keeping its flags and
// its completion.
//
// `ct` is not here: ClickUp is the external plugin hive-clickup, not part of this binary.

type flagSpec struct {
	name   string
	valued bool       // takes a value
	comp   Candidates // completion of the value (valued flags only)
	dir    bool       // the value is a directory
	hidden bool
}

type stubSpec struct {
	use   string
	short string
	flags []flagSpec
	args  func(app *App) cobra.CompletionFunc
}

func b(name string) flagSpec                { return flagSpec{name: name} }
func v(name string) flagSpec                { return flagSpec{name: name, valued: true} }
func vc(name string, c Candidates) flagSpec { return flagSpec{name: name, valued: true, comp: c} }
func all(g Candidates) func(*App) cobra.CompletionFunc {
	return func(app *App) cobra.CompletionFunc { return Positional(app, g) }
}

var stubs = []stubSpec{
	{use: "wait", short: "wait for reports", flags: []flagSpec{v("timeout")}, args: all(drones)},
	{use: "clean", short: "retention for the swarm's data", flags: []flagSpec{b("dry-run"), b("timer")}},
	{use: "sweep", short: "reconciliation pass"},
	{use: "gate", short: "the machine window for full gates", args: func(app *App) cobra.CompletionFunc {
		return Tree(app, map[string]Candidates{
			"":              static("enter", "release", "status", "queue", "force-release"),
			"queue":         static("set", "pop", "clear", "list"),
			"force-release": drones,
			"queue set *":   drones,
		})
	}},
}

func (app *App) stubCmd(s stubSpec) *cobra.Command {
	c := &cobra.Command{
		Use:   s.use,
		Short: s.short,
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return &ExitError{Code: 1, Msg: fmt.Sprintf("%s: not implemented in the Go build yet — use the bash hive", cmd.Name())}
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	// Whatever the flags, the answer is the refusal above, not a flag error.
	c.FParseErrWhitelist.UnknownFlags = true
	for _, f := range s.flags {
		if f.valued {
			c.Flags().String(f.name, "", "")
		} else {
			c.Flags().Bool(f.name, false, "")
		}
		if f.hidden {
			_ = c.Flags().MarkHidden(f.name)
		}
		switch {
		case f.dir:
			_ = c.MarkFlagDirname(f.name)
		case f.comp != nil:
			g := f.comp
			_ = c.RegisterFlagCompletionFunc(f.name, func(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
				return g(app, cmd)
			})
		case f.valued:
			_ = c.RegisterFlagCompletionFunc(f.name, cobra.NoFileCompletions)
		}
	}
	if s.args != nil {
		c.ValidArgsFunction = s.args(app)
	}
	return c
}
