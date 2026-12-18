package cli

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/sweep"
)

func sweepCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "sweep",
		Short: "reconciliation pass",
		Long: "One reconciliation pass over every front (--front or HIVE_FRONT: that one): the disk check, coordinator\n" +
			"mail nobody hears, overdue mail, lost drone wake-ups, and drones silent with a task in flight. Quiet\n" +
			"when all is well; a systemd user timer runs it every 5 minutes.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			le := app.lifecycle(cmd)
			le.Out, le.Err = io.Discard, io.Discard
			s := &sweep.Sweeper{Cfg: app.Config, Herdr: app.Herdr, Front: app.Front,
				Poster:    &mail.Poster{Cfg: app.Config, Machine: app.Front.Machine, Herdr: app.Herdr, Out: io.Discard, Err: io.Discard},
				Lifecycle: le, Disk: app.cleaner(cmd), Out: cmd.OutOrStdout()}
			s.Run(context.Background())
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
}
