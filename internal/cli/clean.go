package cli

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/clean"
	"github.com/jmcjm/Hivemind/internal/mail"
)

// cleaner is the retention pass and disk check of this machine. Its letters go to the default
// front's coordinator, as the bash version sent them with HIVE_FRONT=default.
func (app *App) cleaner(cmd *cobra.Command) *clean.Cleaner {
	m := app.Front.Machine
	p := &mail.Poster{Cfg: app.Config, Machine: m, Herdr: app.Herdr, Out: io.Discard, Err: io.Discard}
	return &clean.Cleaner{Cfg: app.Config, Machine: m, Herdr: app.Herdr, Out: cmd.OutOrStdout(),
		Mail: func(ctx context.Context, from, subject, body string) bool {
			return p.Deliver(ctx, m.Front(""), "coord", mail.Message{From: from, Kind: "sweep", Subject: subject, Body: body}, io.Discard) == nil
		}}
}

func cleanCmd(app *App) *cobra.Command {
	var dry, timer bool
	c := &cobra.Command{
		Use:   "clean [--dry-run] [--timer]",
		Short: "retention for the swarm's data",
		Long: "Retention: dead drones keep only report, brief and meta (all of it goes after HIVE_CLEAN_REPORT_DAYS,\n" +
			"30), temp files of dead drones go at once and others after HIVE_CLEAN_TMP_DAYS (7), archives shrink to\n" +
			"their reports, clean worktrees of dead drones under HIVE_CLEAN_WORKTREES are removed. --timer obeys\n" +
			"HIVE_CLEAN_TIMER (on, dry-run, off).",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usageErr("usage: hive clean [--dry-run]")
			}
			if err := app.cleaner(cmd).Run(context.Background(), clean.Options{DryRun: dry, Timer: timer}); err != nil {
				return usageErr(err.Error())
			}
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	c.Flags().BoolVar(&dry, "dry-run", false, "only list what would go")
	c.Flags().BoolVar(&timer, "timer", false, "what the daily timer does: obey HIVE_CLEAN_TIMER")
	return c
}
