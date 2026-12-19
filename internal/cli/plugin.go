package cli

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// hiveBin is the running hive, for the plugins that call it back (HIVE_BIN).
func hiveBin() string {
	exe, err := os.Executable()
	if err != nil {
		return "hive"
	}
	return exe
}

// Plugins is the registry of the plugins HIVE_PLUGINS enables, made on first use.
func (app *App) Plugins() *plugin.Registry {
	if app.plugins == nil {
		app.plugins = plugin.Load(app.Config, &plugin.CoreHost{Cfg: app.Config, Herdr: app.Herdr}, hiveBin())
	}
	return app.plugins
}

type appKey struct{}

// appOf is the App a root built by NewRoot carries.
func appOf(root *cobra.Command) *App {
	if ctx := root.Context(); ctx != nil {
		if app, ok := ctx.Value(appKey{}).(*App); ok {
			return app
		}
	}
	return nil
}

// firstWord is the command word of args: the first argument that is neither --front nor its
// value.
func firstWord(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--front":
			i++
		case strings.HasPrefix(a, "--front="):
		default:
			return a
		}
	}
	return ""
}

// pluginArgs takes a --front given before a plugin command's name out of args and keeps it for
// the setup, which resolves and exports it as for any command. A plugin command parses no flags
// itself, so cobra would otherwise hand "--front <f>" to the plugin as its first arguments.
// Arguments after the command's name are the plugin's, --front among them.
func (app *App) pluginArgs(root *cobra.Command, args []string) []string {
	w := firstWord(args)
	if w == "" {
		return args
	}
	c, _, err := root.Find([]string{w})
	if err != nil || c == root || c.Annotations["hive/plugin"] == "" {
		return args
	}
	var front *string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--front" && i+1 < len(args):
			v := args[i+1]
			front = &v
			i++
		case strings.HasPrefix(a, "--front="):
			v := strings.TrimPrefix(a, "--front=")
			front = &v
		default:
			app.pluginFront = front
			return args[i:]
		}
	}
	return args
}

// addPluginCommands puts the plugins' commands beside the built-in ones, only as far as args need
// them: none for a built-in command, the one named otherwise, all of them for the help and for a
// Tab. An enabled plugin's commands come first; any other hive-<x> in $HIVE_DIR/plugins/bin or on
// PATH is the command x (git style). A built-in command is never shadowed.
func (app *App) addPluginCommands(root *cobra.Command, args []string) {
	w := firstWord(args)
	builtin := map[string]bool{}
	for _, c := range root.Commands() {
		builtin[c.Name()] = true
		for _, a := range c.Aliases {
			builtin[a] = true
		}
	}
	all := w == "" || w == "help" || w == cobra.ShellCompRequestCmd || w == cobra.ShellCompNoDescRequestCmd
	if !all && (builtin[w] || strings.HasPrefix(w, "-")) {
		return
	}
	added := map[string]bool{}
	add := func(c *cobra.Command) {
		if builtin[c.Name()] || added[c.Name()] || (!all && c.Name() != w) {
			return
		}
		added[c.Name()] = true
		root.AddCommand(c)
	}
	reg := app.Plugins()
	if len(plugin.Names(app.Config)) > 0 {
		for _, p := range reg.Plugins() {
			cm, ok := p.(plugin.Commander)
			if !ok || !p.Manifest().Has(hiveplugin.CapCommand) {
				continue
			}
			for _, c := range cm.Commands(reg.Host()) {
				add(c)
			}
		}
	}
	if !all {
		if added[w] {
			return
		}
		if path, ok := plugin.Find(app.Config.Dir, w); ok {
			add(plugin.PassThrough(w, path, w, nil, "runs "+path))
		}
		return
	}
	strays := plugin.Strays(app.Config.Dir)
	names := make([]string, 0, len(strays))
	for n := range strays {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		add(plugin.PassThrough(n, strays[n], n, nil, "runs "+strays[n]))
	}
}

func pluginCmd(app *App) *cobra.Command {
	c := &cobra.Command{
		Use:   "plugin <list|manifest|run>",
		Short: "the machine's plugins: list them, show a manifest, run a job",
		Long: "Plugins enabled in HIVE_PLUGINS take part in brief gates, events, jobs and text slots;\n" +
			"any hive-<x> in $HIVE_DIR/plugins/bin or on PATH is the command 'hive x'.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "enabled plugins, what they offer, and hive-<x> commands found on PATH",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			reg := app.Plugins()
			const row = "%-12s %-8s %-9s %-10s %s\n"
			fmt.Fprintf(out, row, "PLUGIN", "KIND", "STATE", "VERSION", "OFFERS")
			loaded := map[string]bool{}
			for _, p := range reg.Plugins() {
				loaded[p.Name()] = true
				m := p.Manifest()
				kind, where := "builtin", ""
				if x, ok := p.(*plugin.Exec); ok {
					kind, where = "exec", "  ("+x.Path()+")"
				}
				ver := m.Version
				if ver == "" {
					ver = "-"
				}
				fmt.Fprintf(out, row, p.Name(), kind, "enabled", ver, offers(m)+where)
			}
			for _, pr := range reg.Problems() {
				loaded[pr.Name] = true
				fmt.Fprintf(out, row, pr.Name, "?", "BROKEN", "-", pr.Err.Error())
			}
			strays := plugin.Strays(app.Config.Dir)
			var names []string
			for n := range strays {
				if !loaded[n] {
					names = append(names, n)
				}
			}
			sort.Strings(names)
			for _, n := range names {
				fmt.Fprintf(out, row, n, "exec", "command", "-", "hive "+n+" only — not in HIVE_PLUGINS  ("+strays[n]+")")
			}
			return nil
		},
	}
	manifest := &cobra.Command{
		Use:   "manifest <plugin>",
		Short: "print a plugin's manifest as it answers now (refreshes the cache)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, _, err := app.Plugins().FreshManifest(args[0])
			if err != nil {
				return &ExitError{Code: 1, Msg: "plugin: " + err.Error()}
			}
			b, err := json.Marshal(m, jsontext.Multiline(true), jsontext.WithIndentPrefix(""), jsontext.WithIndent("  "))
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\n", b)
			return nil
		},
		ValidArgsFunction: func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
			return plugin.Names(app.Config), cobra.ShellCompDirectiveNoFileComp
		},
	}
	run := &cobra.Command{
		Use:   "run <plugin> <job>",
		Short: "run a plugin's job once: one run at a time, ended after its timeout (systemd runs this)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			err := app.Plugins().RunJob(context.Background(), args[0], args[1])
			if errors.Is(err, plugin.ErrJobBusy) {
				fmt.Fprintf(cmd.ErrOrStderr(), "plugin run: %s %s is still running — this run skipped\n", args[0], args[1])
				return nil
			}
			var je *plugin.JobError
			if errors.As(err, &je) {
				return &ExitError{Code: je.Code, Msg: je.Msg}
			}
			return err
		},
		ValidArgsFunction: func(_ *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return plugin.Names(app.Config), cobra.ShellCompDirectiveNoFileComp
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
	}
	c.AddCommand(list, manifest, run)
	markSkipSetup(c)
	return c
}

// offers is a manifest's capabilities with what each covers.
func offers(m plugin.Manifest) string {
	var parts []string
	for _, cp := range m.Capabilities {
		switch cp {
		case hiveplugin.CapCommand:
			parts = append(parts, "command "+strings.Join(m.CommandNames(), ","))
		case hiveplugin.CapEvent:
			parts = append(parts, "events "+strings.Join(m.Events, ","))
		case hiveplugin.CapJob:
			var js []string
			for _, j := range m.Jobs {
				js = append(js, j.Name)
			}
			parts = append(parts, "jobs "+strings.Join(js, ","))
		case hiveplugin.CapText:
			parts = append(parts, "text "+strings.Join(m.TextSlots, ","))
		default:
			parts = append(parts, cp)
		}
	}
	slices.Sort(parts)
	return strings.Join(parts, "; ")
}

func stateCmd(app *App) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "state --json",
		Short: "the whole swarm as JSON: every front, drone, meta, live status and report status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !asJSON {
				return &ExitError{Code: 1, Msg: "usage: hive state --json (the human view is hive status --all)"}
			}
			s, err := (&plugin.CoreHost{Cfg: app.Config, Herdr: app.Herdr}).State(context.Background())
			if err != nil {
				return err
			}
			b, err := json.Marshal(s, jsontext.EscapeForHTML(false))
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s\n", b)
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "print JSON (the only format)")
	markSkipSetup(c)
	return c
}
