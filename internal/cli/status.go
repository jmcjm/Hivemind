package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// WatchArm is what a coordinator without a listener is told: nothing to arm by hand.
const WatchArm = "it arms itself through the coordinator's hooks at the next tool call or turn end; still off after that: rerun hive install, or the hooks are missing from settings.json"

func statusCmd(app *App) *cobra.Command {
	var all bool
	c := &cobra.Command{
		Use:   "status [--all | name...]",
		Short: "swarm state table",
		Long:  "The front's mail and watcher state and a table of its drones; --all shows every front.",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			ctx := context.Background()
			if all {
				m := app.Front.Machine
				for i, f := range m.FrontNames() {
					if i > 0 {
						fmt.Fprintln(out)
					}
					app.status(ctx, out, m.Front(f), nil)
				}
				return nil
			}
			app.status(ctx, out, app.Front.Front, args)
			return nil
		},
		ValidArgsFunction: Positional(app, drones),
	}
	c.Flags().BoolVar(&all, "all", false, "every front, each under its own heading")
	return c
}

func (app *App) status(ctx context.Context, out io.Writer, f paths.Front, names []string) {
	m := app.Front.Machine
	// Which front this is, once there is more than one: two coordinators reading look-alike
	// tables must not mistake each other's swarm for their own.
	if entries, err := os.ReadDir(m.Fronts); err == nil && len(entries) > 0 {
		fmt.Fprintf(out, "front: %s\n", f.Label())
	}
	me := app.Me()
	if n := len(mail.List(f.Mailbox(me))); n > 0 {
		fmt.Fprintf(out, "mail (%s): %d unread letter(s) — run: hive inbox\n", me, n)
	}
	if me == "coord" && mail.CoordRemote(f) == "" {
		if mail.CoordWatched(f, time.Now()) {
			fmt.Fprintln(out, "watch: listening")
		} else {
			fmt.Fprintf(out, "watch: NOT LISTENING — %s\n", WatchArm)
		}
	}
	if len(names) == 0 {
		names = drone.Names(f)
	}
	if len(names) == 0 {
		fmt.Fprintln(out, "no drones")
		return
	}
	const row = "%-16s %-8s %-10s %-9s %-9s %s\n"
	fmt.Fprintf(out, row, "DRONE", "PANE", "ACCOUNT", "STATUS", "REPORT", "TASK")
	for _, n := range names {
		pane, acc := "-", ""
		if meta, err := drone.Load(f, n); err == nil {
			pane, acc = meta.Get("pane_id"), meta.Get("account")
			// A drone of an engine without hive accounts runs on no account: the column names
			// the engine instead.
			if eng, err := engine.ForMeta(meta); err == nil && !eng.Caps().Accounts {
				acc = eng.Name()
			}
		}
		st := herdr.Status(ctx, app.Herdr, pane)
		if acc == "" {
			acc = "default"
		}
		task := firstLine(filepath.Join(f.DroneDir(n), "brief.md"), 40)
		if task == "" {
			task = "-"
		}
		fmt.Fprintf(out, row, n, pane, acc, st, drone.ReportShown(f, n), task)
	}
}

// firstLine is `head -1 file | cut -c1-max`: the first line, at most max characters (cut on the
// hosts the swarm runs on counts characters, not bytes); "" when the file cannot be read.
func firstLine(p string, max int) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[:i]
	}
	s := string(b)
	n := 0
	for i := range s {
		if n == max {
			return s[:i]
		}
		n++
	}
	return s
}

func reportCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "report <name>",
		Short: "show a drone's report",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return &ExitError{Code: 1, Msg: "usage: hive report <name>"}
			}
			name, f := args[0], app.Front.Front
			p := filepath.Join(f.DroneDir(name), "report.md")
			if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
				pane, _ := drone.PaneOf(f, name)
				fmt.Fprintf(cmd.OutOrStdout(), "no report from %s (status: %s)\n", name, herdr.Status(context.Background(), app.Herdr, pane))
				return &ExitError{Code: 1}
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return &ExitError{Code: 1, Msg: err.Error()}
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
		ValidArgsFunction: Positional(app, nil, drones),
	}
}

func peekCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "peek <name> [lines]",
		Short: "view a drone's terminal",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return &ExitError{Code: 1, Msg: "usage: hive peek <name> [lines]"}
			}
			lines := 40
			if len(args) > 1 && args[1] != "" {
				n, err := strconv.Atoi(args[1])
				if err != nil || n < 1 {
					return &ExitError{Code: 1, Msg: "failed to read the pane"}
				}
				lines = n
			}
			pane, ok := drone.PaneOf(app.Front.Front, args[0])
			if !ok {
				return app.unknownDrone(args[0])
			}
			text, err := app.Herdr.PaneRead(context.Background(), pane, herdr.ReadOpts{Lines: lines})
			if err != nil {
				return &ExitError{Code: 1, Msg: "failed to read the pane"}
			}
			_, err = io.WriteString(cmd.OutOrStdout(), text)
			return err
		},
		ValidArgsFunction: Positional(app, nil, drones),
	}
}

func muteCmd(app *App) *cobra.Command {
	var off bool
	c := &cobra.Command{
		Use:   "mute <name> [--off]",
		Short: "silence a drone's wake-ups",
		Long:  "Silences the drone's Stop/Notification hooks; --off turns them on again.",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return &ExitError{Code: 1, Msg: "usage: hive mute <name> [--off]"}
			}
			name := args[0]
			dir := app.Front.DroneDir(name)
			if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
				return app.unknownDrone(name)
			}
			out := cmd.OutOrStdout()
			if off {
				os.Remove(filepath.Join(dir, ".mute"))
				fmt.Fprintf(out, "mute: %s — wake-ups enabled again\n", name)
				return nil
			}
			f, err := os.OpenFile(filepath.Join(dir, ".mute"), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
			if err != nil {
				return &ExitError{Code: 1, Msg: err.Error()}
			}
			f.Close()
			fmt.Fprintf(out, "mute: %s — Stop/Notification hooks silenced (use for a conversational drone\n", name)
			fmt.Fprintln(out, "      the human talks to directly; 'hive send coord' from the drone still works)")
			return nil
		},
		ValidArgsFunction: Positional(app, nil, drones),
	}
	c.Flags().BoolVar(&off, "off", false, "enable the wake-ups again")
	return c
}

// unknownDrone is the refusal for a drone this front does not have. With several fronts the
// likely reason is that it lives in another one, and the message says which and how to reach it.
func (app *App) unknownDrone(name string) error {
	f, ok := app.Front.Machine.DroneFront(name)
	if !ok || paths.Label(f) == app.Front.Label() {
		return &ExitError{Code: 1, Msg: "unknown drone: " + name}
	}
	l := paths.Label(f)
	return &ExitError{Code: 1, Msg: fmt.Sprintf("unknown drone in front %s: %s — it belongs to front %s (hive --front %s <command> %s)", app.Front.Label(), name, l, l, name)}
}
