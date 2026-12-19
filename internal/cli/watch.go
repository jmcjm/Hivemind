package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/watch"
)

var pidRE = regexp.MustCompile(`^[1-9][0-9]*$`)

func watchCmd(app *App) *cobra.Command {
	var o watch.Options
	var forPID, hookPID string
	c := &cobra.Command{
		Use:   "watch [--once] [--replace]",
		Short: "the coordinator's mail watcher",
		Long: "Prints one HIVE-MAIL line per letter (or burst) that reaches the coordinator's mailbox.\n" +
			"The coordinator's hooks run it as 'hive watch --once'; nothing has to be armed by hand.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// A drone running this would take the watch over and leave the coordinator deaf.
			if d, _ := app.Config.Env("HIVE_DRONE"); d != "" {
				return &ExitError{Code: 1, Msg: "watch is the coordinator's mail watcher — drones read their mail with hive inbox"}
			}
			if len(args) > 0 {
				return &ExitError{Code: 1, Msg: "watch: unknown argument " + args[0]}
			}
			o.Listener, o.Hook = os.Getppid(), os.Getppid()
			for _, p := range []struct {
				flag string
				val  string
				dst  *int
			}{{"for", forPID, &o.Listener}, {"hook", hookPID, &o.Hook}} {
				if !cmd.Flags().Changed(p.flag) {
					continue
				}
				if !pidRE.MatchString(p.val) {
					return &ExitError{Code: 1, Msg: fmt.Sprintf("watch: --%s needs a PID, not '%s'", p.flag, p.val)}
				}
				fmt.Sscan(p.val, p.dst)
			}
			// TERM, INT and HUP stop the watcher cleanly: its heartbeat goes with it. A write to
			// a reader that is gone returns EPIPE instead of killing the process, so the watcher
			// cleans up after that too.
			signal.Ignore(syscall.SIGPIPE)
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
			defer stop()
			w := &watch.Watcher{Cfg: app.Config, Front: app.Front.Front, Out: cmd.OutOrStdout(), PID: os.Getpid()}
			w.Run(ctx, o)
			return nil
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	c.Flags().BoolVar(&o.Once, "once", false, "print one line and exit (the hooks' listener)")
	c.Flags().BoolVar(&o.Replace, "replace", false, "take over from the listener of a previous session")
	c.Flags().StringVar(&forPID, "for", "", "PID of the session listened for")
	c.Flags().StringVar(&hookPID, "hook", "", "PID of the hook that started the watcher")
	_ = c.Flags().MarkHidden("for")
	_ = c.Flags().MarkHidden("hook")
	return c
}

// The internal commands the hook scripts call. Hidden: nothing but the hooks uses them.
func internalCmds(app *App) []*cobra.Command {
	hidden := func(c *cobra.Command) *cobra.Command {
		c.Hidden = true
		c.Args = cobra.ArbitraryArgs
		c.ValidArgsFunction = cobra.NoFileCompletions
		return c
	}
	return []*cobra.Command{
		// The number of loud letters in the coordinator's mailbox (coord-mail-check.sh).
		hidden(&cobra.Command{Use: "_loud", RunE: func(cmd *cobra.Command, _ []string) error {
			v, _ := app.Config.Get("HIVE_WATCH_ALL")
			fmt.Fprintln(cmd.OutOrStdout(), len(mail.Loud(app.Front.Mailbox("coord"), v == "1")))
			return nil
		}}),
		// The text a human left in a pane's prompt, empty when clean (drone-ping.sh). The pane's
		// drone, when the front has one there, says whose input field to read.
		hidden(&cobra.Command{Use: "_pending <pane>", RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 || args[0] == "" {
				return &ExitError{Code: 1, Msg: "_pending: missing pane"}
			}
			var meta *drone.Meta
			for _, n := range drone.Names(app.Front.Front) {
				if m, err := drone.Load(app.Front.Front, n); err == nil && m.Get("pane_id") == args[0] {
					meta = m
					break
				}
			}
			t, err := engine.PromptPending(context.Background(), app.Herdr, args[0], meta)
			if err != nil {
				return &ExitError{Code: 1, Msg: "_pending: cannot read pane " + args[0]}
			}
			fmt.Fprintln(cmd.OutOrStdout(), t)
			return nil
		}}),
		// Exit 0 when a watcher listens on the front, 1 when none does (coord-creed-inject.sh).
		hidden(&cobra.Command{Use: "_watched", RunE: func(*cobra.Command, []string) error {
			if mail.CoordWatched(app.Front.Front, time.Now()) {
				return nil
			}
			return &ExitError{Code: 1}
		}}),
		// How a coordinator gets its listener (coord-creed-inject.sh).
		hidden(&cobra.Command{Use: "_arm", RunE: func(cmd *cobra.Command, _ []string) error {
			fmt.Fprintln(cmd.OutOrStdout(), WatchArm)
			return nil
		}}),
	}
}
