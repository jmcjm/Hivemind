package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/herdr"
)

// waitDefault is the limit in seconds; waitPoll is the pause between two looks at the drones;
// waitSettle is how long a drone whose turn is over gets to flush its report before wait says it
// finished without one.
const (
	waitDefault = 300
	waitPoll    = 5 * time.Second
	waitSettle  = 3 * time.Second
)

func waitCmd(app *App) *cobra.Command {
	var timeout string
	c := &cobra.Command{
		Use:   "wait [names...] [--timeout S]",
		Short: "wait for reports, hard limit (default 300s)",
		Long: "Waits until every named drone (default: every drone of the front) has finished its task: " +
			"a report.md not older than its brief.md, or a pane that is blocked, done or dead. Never longer " +
			"than --timeout seconds (default 300). Then prints the status table of those drones.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			limit := waitDefault
			if cmd.Flags().Changed("timeout") {
				n, ok := config.Digits(timeout)
				if !ok {
					fmt.Fprintf(cmd.ErrOrStderr(), "hive: wait: --timeout '%s' is not a whole number of seconds — using %d\n", timeout, waitDefault)
				} else {
					limit = n
				}
			}
			app.wait(context.Background(), cmd, args, time.Duration(limit)*time.Second)
			return nil
		},
		ValidArgsFunction: Positional(app, drones),
	}
	c.Flags().StringVar(&timeout, "timeout", "", "the limit in whole seconds (default 300)")
	_ = c.RegisterFlagCompletionFunc("timeout", cobra.NoFileCompletions)
	return c
}

// wait loops until no drone of names is still on its task or the limit is reached, then prints
// the status table. A drone is off its task when its report is there, or when its pane is
// blocked, dead or done (a done turn without a report is said once on stderr). An unknown name is
// not waited for.
func (app *App) wait(ctx context.Context, cmd *cobra.Command, names []string, limit time.Duration) {
	f := app.Front.Front
	all := names
	if len(all) == 0 {
		all = drone.Names(f)
	}
	start := time.Now()
	gone := map[string]bool{} // finished a turn without a report: said once, not waited for again
	for {
		pending := false
		for _, n := range all {
			if gone[n] || !inFlight(f.DroneDir(n)) {
				continue
			}
			pane, ok := drone.PaneOf(f, n)
			if !ok {
				continue
			}
			switch herdr.Status(ctx, app.Herdr, pane) {
			case "blocked", "dead":
			case "done":
				time.Sleep(waitSettle)
				if inFlight(f.DroneDir(n)) {
					fmt.Fprintf(cmd.ErrOrStderr(), "wait: %s finished a turn WITHOUT a report\n", n)
					gone[n] = true
				}
			default:
				pending = true
			}
		}
		if !pending {
			break
		}
		left := limit - time.Since(start)
		if left <= 0 {
			fmt.Fprintf(cmd.OutOrStdout(), "wait: %ds limit reached\n", int(limit/time.Second))
			break
		}
		time.Sleep(min(waitPoll, left))
	}
	app.status(ctx, cmd.OutOrStdout(), f, names)
}

// inFlight says whether the drone in dir may still be on something without its report: no
// report.md at least as new as its brief.md. A report from an earlier task does not end this one.
// A drone without a brief (told something with say, an adopted agent) is in flight until it has a
// report, as in the bash hive: its pane's status says whether it still works.
func inFlight(dir string) bool {
	r, rerr := os.Stat(filepath.Join(dir, "report.md"))
	b, err := os.Stat(filepath.Join(dir, "brief.md"))
	if err != nil {
		return rerr != nil || !r.Mode().IsRegular()
	}
	return rerr != nil || !r.Mode().IsRegular() || r.ModTime().Before(b.ModTime())
}
