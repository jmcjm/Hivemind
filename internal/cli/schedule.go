package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/schedule"
)

func (app *App) scheduler(cmd *cobra.Command) *schedule.Scheduler {
	m := app.Front.Machine
	hive, err := os.Executable()
	if err == nil {
		if r, rerr := filepath.EvalSymlinks(hive); rerr == nil {
			hive = r
		}
	}
	p := &mail.Poster{Cfg: app.Config, Machine: m, Herdr: app.Herdr, Out: io.Discard, Err: io.Discard}
	sc, _ := app.Config.Get("HIVE_SYSTEMCTL")
	return &schedule.Scheduler{
		Dir: filepath.Join(m.Dir, "schedule"), UnitDir: schedule.UnitDir(m.Home), Hive: hive, HiveDir: m.Dir,
		Out: cmd.OutOrStdout(), Err: cmd.ErrOrStderr(), Systemctl: sc,
		Mail: func(ctx context.Context, front, from, subject, body string) bool {
			f := m.Front(front)
			if front != "" {
				if fi, err := os.Stat(f.Dir); err != nil || !fi.IsDir() {
					return false
				}
			}
			return p.Deliver(ctx, f, "coord", mail.Message{From: from, Kind: "msg", Subject: subject, Body: body}, io.Discard) == nil
		},
	}
}

func scheduleCmd(app *App) *cobra.Command {
	c := &cobra.Command{
		Use:   "schedule add|list|rm",
		Short: "one-off scheduled watches that mail the coordinator",
		Long: "A command run by a systemd user timer until an end date, in a working directory, mailing the\n" +
			"coordinator of this front only when it prints something (first line = subject) or exits with a\n" +
			"code named by --mail-exit. After --until it sends a final letter and disables its timer.",
		Args:              cobra.NoArgs,
		RunE:              func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
		ValidArgsFunction: cobra.NoFileCompletions,
	}

	var on, cwd, until, mailExit, from string
	add := &cobra.Command{
		Use:   "add <name> --on <calendar> [--cwd DIR] [--until YYYY-MM-DD] [--mail-exit N,…] [--from ID] -- <command> [args…]",
		Short: "schedule a watch",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return usageErr("usage: hive schedule add <name> --on <calendar> [--cwd DIR] [--until YYYY-MM-DD] [--mail-exit N,…] [--from ID] -- <command> [args…]")
			}
			if d := cmd.ArgsLenAtDash(); d != 1 {
				return usageErr("schedule: put the command after --, so its own flags stay its own: hive schedule add " + args[0] + " --on … -- <command> [args…]")
			}
			var codes []int
			for _, s := range strings.Split(mailExit, ",") {
				if s = strings.TrimSpace(s); s == "" {
					continue
				}
				n, err := strconv.Atoi(s)
				if err != nil || n < 0 || n > 255 {
					return usageErr("schedule: --mail-exit takes exit codes 0-255, not '" + s + "'")
				}
				codes = append(codes, n)
			}
			if cwd == "" {
				cwd, _ = os.Getwd()
			}
			if abs, err := filepath.Abs(cwd); err == nil {
				cwd = abs
			}
			j := schedule.Job{Name: args[0], Front: app.Front.Name, Calendar: on, Cwd: cwd, Command: args[1:],
				Until: until, MailExit: codes, From: from, Path: os.Getenv("PATH")}
			if err := app.scheduler(cmd).Add(context.Background(), j); err != nil {
				return usageErr(strings.TrimPrefix(err.Error(), "usage: "))
			}
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	add.Flags().StringVar(&on, "on", "", "systemd calendar expression (OnCalendar=), e.g. 'Mon..Fri 07:00' or daily")
	add.Flags().StringVar(&cwd, "cwd", "", "working directory of the command (default: the current one)")
	_ = add.MarkFlagDirname("cwd")
	add.Flags().StringVar(&until, "until", "", "last day it runs (YYYY-MM-DD); the next run after it sends a final letter")
	add.Flags().StringVar(&mailExit, "mail-exit", "", "exit codes that mail even without output, comma-separated")
	add.Flags().StringVar(&from, "from", "", "sender of its letters (default: the job's name)")
	for _, f := range []string{"on", "until", "mail-exit", "from"} {
		_ = add.RegisterFlagCompletionFunc(f, cobra.NoFileCompletions)
	}

	list := &cobra.Command{
		Use:   "list",
		Short: "every job with its last and next run",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			app.scheduler(cmd).List(context.Background())
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}

	jobNames := func(cmd *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		if len(args) > 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		m := app.completionFront(cmd).Machine
		entries, _ := os.ReadDir(filepath.Join(m.Dir, "schedule"))
		var out []cobra.Completion
		for _, e := range entries {
			if e.IsDir() && schedule.NameRE.MatchString(e.Name()) {
				out = append(out, e.Name())
			}
		}
		return out, cobra.ShellCompDirectiveNoFileComp
	}
	rm := &cobra.Command{
		Use:   "rm <name>",
		Short: "stop and remove a job",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageErr("usage: hive schedule rm <name>")
			}
			if err := app.scheduler(cmd).Remove(context.Background(), args[0]); err != nil {
				return usageErr(err.Error())
			}
			return nil
		},
		ValidArgsFunction: jobNames,
	}
	run := &cobra.Command{
		Use:    "run <name>",
		Short:  "one run of a job (what its timer starts)",
		Hidden: true,
		Args:   cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return usageErr("usage: hive schedule run <name>")
			}
			if err := app.scheduler(cmd).Run(context.Background(), args[0]); err != nil {
				return usageErr(err.Error())
			}
			return nil
		},
		ValidArgsFunction: jobNames,
	}
	c.AddCommand(add, list, rm, run)
	return c
}
