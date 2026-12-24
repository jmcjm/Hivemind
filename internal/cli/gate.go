package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/gate"
)

func gateCmd(app *App) *cobra.Command {
	c := &cobra.Command{
		Use:   "gate enter|release|status|queue|force-release [description]",
		Short: "the machine window for full gates",
		Long: "One machine gate for every front: HIVE_GATE_CAPACITY windows (default 2) for anything that eats the\n" +
			"whole machine. enter '<what, ~N min>' (exit 3 at capacity), release, status (0 when enter would let\n" +
			"you in, 3 when not), queue [list|set <names…>|pop|clear], force-release <drone> '<reason>'.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 || args[0] == "" {
				return usageErr(gate.UsageLine)
			}
			drone, _ := app.Config.Env("HIVE_DRONE")
			cp, _ := app.Config.Get("HIVE_GATE_CAPACITY")
			g := &gate.Gate{Machine: app.Front.Machine, Who: gate.Who(drone, app.Front.Name), Capacity: cp,
				Out: cmd.OutOrStdout(), Err: cmd.ErrOrStderr()}
			sub, rest := args[0], args[1:]
			var rc int
			switch sub {
			case "enter":
				rc = g.Enter(strings.Join(rest, " "))
			case "release":
				rc = g.Release(strings.Join(rest, " "))
			case "force-release":
				if len(rest) == 0 || rest[0] == "" {
					return usageErr("usage: hive gate force-release <drone> '<reason>'")
				}
				rc = g.ForceRelease(rest[0], strings.Join(rest[1:], " "))
			case "status":
				rc = g.Status()
			case "queue":
				rc = g.Queue(rest)
			default:
				fmt.Fprintln(cmd.OutOrStdout(), gate.UsageLine)
				rc = gate.Usage
			}
			if rc != 0 {
				return &ExitError{Code: rc}
			}
			return nil
		},
		ValidArgsFunction: Tree(app, map[string]Candidates{
			"":              static("enter", "release", "status", "queue", "force-release"),
			"queue":         static("set", "pop", "clear", "list"),
			"force-release": drones,
			"queue set *":   drones,
		}),
	}
	// A description is free text: `gate enter '--full suite, ~5 min'` must reach the log whole,
	// so nothing after the subcommand is read as a flag.
	c.Flags().SetInterspersed(false)
	return c
}
