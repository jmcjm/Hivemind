package cli

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/paths"
)

// Shell completion. Candidates come from the filesystem only, never from herdr: a Tab stays
// instant and works with the server down. Drone names come from the drones/ of the front the
// command line acts on (--front anywhere on the line, else HIVE_FRONT, else the front of the
// calling coordinator pane, else the default front).

// Candidates computes the words that may stand at the current position.
type Candidates func(app *App, cmd *cobra.Command) ([]cobra.Completion, cobra.ShellCompDirective)

const noFiles = cobra.ShellCompDirectiveNoFileComp

// completionFront resolves the front for a Tab: nothing is validated, nothing is created.
func (app *App) completionFront(cmd *cobra.Command) paths.Resolved {
	var a paths.Args
	if f := cmd.Flag("front"); f != nil {
		a.Flag, a.FlagSet = f.Value.String(), f.Changed
	}
	a.Completion = true
	r, _ := paths.Resolve(app.Config, a)
	return r
}

// DroneNames lists the drone directories of a front, sorted.
func DroneNames(f paths.Front) []string {
	entries, err := os.ReadDir(f.Drones)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if fi, err := os.Stat(filepath.Join(f.Drones, e.Name())); err == nil && fi.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

// AccountNames lists the accounts a spawn may take: "default", every `account <name>` line of
// accounts.conf, and every ~/.claude-<name>/ holding a .credentials.json; sorted, unique.
func AccountNames(m paths.Machine) []string {
	seen := map[string]bool{"default": true}
	if f, err := os.Open(m.AccountsConf); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if w := strings.Fields(sc.Text()); len(w) >= 2 && w[0] == "account" {
				seen[w[1]] = true
			}
		}
		f.Close()
	}
	if dirs, err := filepath.Glob(filepath.Join(m.Home, ".claude-*")); err == nil {
		for _, d := range dirs {
			if fi, err := os.Stat(filepath.Join(d, ".credentials.json")); err == nil && !fi.IsDir() {
				seen[strings.TrimPrefix(filepath.Base(d), ".claude-")] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func words(ws ...string) []cobra.Completion {
	out := make([]cobra.Completion, len(ws))
	for i, w := range ws {
		out[i] = cobra.Completion(w)
	}
	return out
}

// Candidate generators, one per kind of argument.

func drones(app *App, cmd *cobra.Command) ([]cobra.Completion, cobra.ShellCompDirective) {
	return words(DroneNames(app.completionFront(cmd).Front)...), noFiles
}

func fronts(app *App, cmd *cobra.Command) ([]cobra.Completion, cobra.ShellCompDirective) {
	return words(app.completionFront(cmd).Machine.FrontNames()...), noFiles
}

func namedFronts(app *App, cmd *cobra.Command) ([]cobra.Completion, cobra.ShellCompDirective) {
	return words(app.completionFront(cmd).Machine.FrontNames()[1:]...), noFiles
}

func accountCandidates(app *App, cmd *cobra.Command) ([]cobra.Completion, cobra.ShellCompDirective) {
	return words(AccountNames(app.completionFront(cmd).Machine)...), noFiles
}

// boxes: the mailboxes of the front, coord first.
func boxes(app *App, cmd *cobra.Command) ([]cobra.Completion, cobra.ShellCompDirective) {
	return words(append([]string{"coord"}, DroneNames(app.completionFront(cmd).Front)...)...), noFiles
}

// targets: what `send` can address — coord, all, the front's drones, and <front>:coord of every
// other front.
func targets(app *App, cmd *cobra.Command) ([]cobra.Completion, cobra.ShellCompDirective) {
	r := app.completionFront(cmd)
	ws := append([]string{"coord", "all"}, DroneNames(r.Front)...)
	for _, f := range r.Machine.FrontNames() {
		if r.Machine.FrontDir(f) != r.Dir {
			ws = append(ws, f+":coord")
		}
	}
	return words(ws...), noFiles
}

func files(*App, *cobra.Command) ([]cobra.Completion, cobra.ShellCompDirective) {
	return nil, cobra.ShellCompDirectiveDefault
}

func static(ws ...string) Candidates {
	return func(*App, *cobra.Command) ([]cobra.Completion, cobra.ShellCompDirective) {
		return words(ws...), noFiles
	}
}

// Positional completes argument i with gens[i]; a nil entry or a position past the end
// completes nothing. With rest set, every position past the end uses rest.
func Positional(app *App, rest Candidates, gens ...Candidates) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		var g Candidates
		switch {
		case len(args) < len(gens):
			g = gens[len(args)]
		default:
			g = rest
		}
		if g == nil {
			return nil, noFiles
		}
		return g(app, cmd)
	}
}

// Tree completes a command whose first words pick a subcommand by hand (front, gate): next maps
// the positional words so far, joined by spaces, to the candidates for the next word. A key
// ending in " *" matches those words followed by any number of further words.
func Tree(app *App, next map[string]Candidates) cobra.CompletionFunc {
	return func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		line := strings.Join(args, " ")
		if g := next[line]; g != nil {
			return g(app, cmd)
		}
		for k, g := range next {
			if p, ok := strings.CutSuffix(k, " *"); ok && (line == p || strings.HasPrefix(line, p+" ")) {
				return g(app, cmd)
			}
		}
		return nil, noFiles
	}
}

func (app *App) completeFronts(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	return fronts(app, cmd)
}
