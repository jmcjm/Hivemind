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
func pos(gens ...Candidates) func(*App) cobra.CompletionFunc {
	return func(app *App) cobra.CompletionFunc { return Positional(app, nil, gens...) }
}
func all(g Candidates) func(*App) cobra.CompletionFunc {
	return func(app *App) cobra.CompletionFunc { return Positional(app, g) }
}

var stubs = []stubSpec{
	{use: "spawn", short: "new drone", flags: []flagSpec{{name: "cwd", valued: true, dir: true}, vc("account", accounts), b("resume"), b("force")}},
	{use: "task", short: "send a brief to a drone", args: pos(drones, files)},
	{use: "say", short: "ad-hoc message to a drone", args: pos(drones)},
	{use: "clear", short: "clear a drone's input field", args: pos(drones)},
	{use: "send", short: "swarm mail", flags: []flagSpec{v("body")}, args: pos(targets)},
	{use: "inbox", short: "read and consume a mailbox", flags: []flagSpec{b("keep")}, args: pos(boxes)},
	{use: "watch", short: "the coordinator's mail watcher", flags: []flagSpec{b("once"), b("replace"),
		{name: "for", valued: true, hidden: true}, {name: "hook", valued: true, hidden: true}}},
	{use: "coord", short: "register this pane as the coordinator", flags: []flagSpec{v("remote")}},
	{use: "coord-start", short: "start the coordinator session in this pane", flags: []flagSpec{b("dry-run")}},
	{use: "front", short: "add, describe or remove a front", args: func(app *App) cobra.CompletionFunc {
		return Tree(app, map[string]Candidates{
			"":         static("add", "describe", "rm", "list"),
			"describe": namedFronts,
			"rm":       namedFronts,
		})
	}},
	{use: "fronts", short: "every front and its state"},
	{use: "move", short: "hand a drone to another front", flags: []flagSpec{b("force")}, args: pos(drones, fronts)},
	{use: "status", short: "swarm state table", flags: []flagSpec{b("all")}, args: all(drones)},
	{use: "wait", short: "wait for reports", flags: []flagSpec{v("timeout")}, args: all(drones)},
	{use: "report", short: "show a drone's report", args: pos(drones)},
	{use: "mute", short: "silence a drone's wake-ups", flags: []flagSpec{b("off")}, args: pos(drones)},
	{use: "ctx", short: "a drone's context and its limit", args: pos(drones, static("allow"))},
	{use: "peek", short: "view a drone's terminal", args: pos(drones)},
	{use: "kill", short: "kill a drone", flags: []flagSpec{b("purge")}, args: pos(drones)},
	{use: "prune", short: "clear out dead drones", flags: []flagSpec{b("purge"), b("dry-run")}, args: all(drones)},
	{use: "clean", short: "retention for the swarm's data", flags: []flagSpec{b("dry-run"), b("timer")}},
	{use: "rename", short: "rename a drone", args: pos(drones)},
	{use: "revive", short: "resurrect a drone with its history", flags: []flagSpec{vc("account", accounts)}, args: pos(drones)},
	{use: "adopt", short: "pull an outside Claude Code into the swarm", flags: []flagSpec{vc("account", accounts)}},
	{use: "unblock", short: "answer the dialog a drone is stuck on", args: pos(drones)},
	{use: "sweep", short: "reconciliation pass"},
	{use: "gate", short: "the machine window for full gates", args: func(app *App) cobra.CompletionFunc {
		return Tree(app, map[string]Candidates{
			"":              static("enter", "release", "status", "queue", "force-release"),
			"queue":         static("set", "pop", "clear", "list"),
			"force-release": drones,
			"queue set *":   drones,
		})
	}},
	{use: "usage", short: "measure the account limits", flags: []flagSpec{vc("account", accounts), v("timeout"), {name: "cwd", valued: true, dir: true}}},
	{use: "accounts", short: "accounts table and the one a spawn takes", flags: []flagSpec{b("refresh"), b("pick")}},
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
