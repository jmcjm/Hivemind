package cli

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Me is the mailbox and sender name of this process: HIVE_DRONE, or coord.
func (app *App) Me() string {
	if d, _ := app.Config.Env("HIVE_DRONE"); d != "" {
		return d
	}
	return "coord"
}

// Poster delivers mail for this process.
func (app *App) Poster(cmd *cobra.Command) *mail.Poster {
	return &mail.Poster{Cfg: app.Config, Machine: app.Front.Machine, Herdr: app.Herdr, Out: cmd.OutOrStdout(), Err: cmd.ErrOrStderr()}
}

func sendCmd(app *App) *cobra.Command {
	c := &cobra.Command{
		Use:   "send <to|all> <subject> [--body TEXT]",
		Short: "swarm mail",
		Long: "Sends a letter. <to> is coord, a drone, all, <front>:coord or <front>:<drone>. Without\n" +
			"--body the body comes from stdin when it is not a terminal. KIND sets the letter's kind\n" +
			"(default msg); the sender is HIVE_DRONE, or coord. Exit 1 when any target failed.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return &ExitError{Code: 1, Msg: "usage: hive send <to|all> <subject> [--body TEXT]"}
			}
			if len(args) < 2 || args[1] == "" {
				return &ExitError{Code: 1, Msg: "missing subject"}
			}
			body := ""
			switch {
			case len(args) > 2 && args[2] == "--body":
				if len(args) > 3 {
					body = args[3]
				}
			default:
				in := cmd.InOrStdin()
				if f, ok := in.(*os.File); !ok || !isTerminal(f) {
					b, _ := io.ReadAll(in)
					// $(cat): trailing newlines and NUL bytes go.
					body = strings.TrimRight(strings.ReplaceAll(string(b), "\x00", ""), "\n")
				}
			}
			kind, _ := app.Config.Env("KIND")
			if !app.Poster(cmd).Send(context.Background(), app.Front.Front, args[0], mail.Message{
				From: app.Me(), Kind: kind, Subject: args[1], Body: body,
			}) {
				return &ExitError{Code: 1}
			}
			return nil
		},
		ValidArgsFunction: Positional(app, nil, targets),
	}
	// The subject and body are free text: "-x" or "--" in them is not a flag (Review Focus 1).
	c.Flags().SetInterspersed(false)
	return c
}

func inboxCmd(app *App) *cobra.Command {
	var keep bool
	c := &cobra.Command{
		Use:   "inbox [who] [--keep]",
		Short: "read and consume a mailbox",
		Long:  "Lists a mailbox (your own by default) and moves its letters to mail/.archive/, unless --keep.",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			who := ""
			for _, a := range args {
				who = a
			}
			if who == "" {
				who = app.Me()
			}
			if !mail.ValidMailbox(who) {
				return &ExitError{Code: 1, Msg: fmt.Sprintf("inbox: '%s' is no mailbox — coord or a drone's name", who)}
			}
			f := app.Front.Front
			read := inbox(cmd.OutOrStdout(), f, who, keep)
			app.receipts(cmd, f, who, read)
			return nil
		},
		ValidArgsFunction: Positional(app, nil, boxes),
	}
	c.Flags().BoolVar(&keep, "keep", false, "list without consuming")
	return c
}

// receipts tells the plugins that want mail.read of every consumed letter that asked for a
// receipt (a "receipt" member other than none, false or empty): the peers plugin acknowledges it
// to the machine it came from.
func (app *App) receipts(cmd *cobra.Command, f paths.Front, who string, read []string) {
	if len(read) == 0 || len(plugin.Names(app.Config)) == 0 || !app.Plugins().Subscribed(hiveplugin.EventMailRead) {
		return
	}
	for _, p := range read {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		l, err := pyjson.Decode(b)
		if err != nil || l.Kind != pyjson.Object {
			continue
		}
		r, ok := l.Get("receipt")
		if !ok || !r.Truthy() || r.PyStr() == "none" {
			continue
		}
		var letter map[string]any
		if json.Unmarshal(pyjson.JQ(l), &letter) != nil {
			continue
		}
		app.Plugins().Emit(context.Background(), plugin.Event{Event: hiveplugin.EventMailRead, Front: f.Label(),
			Data: map[string]any{"mailbox": who, "path": p, "letter": letter}}, cmd.ErrOrStderr())
	}
}

// inbox lists and, unless keep, consumes the mailbox; it returns where the consumed letters are now.
func inbox(out io.Writer, f paths.Front, who string, keep bool) (read []string) {
	box := f.Mailbox(who)
	os.MkdirAll(box, 0o777)
	// The wake-up is released BEFORE the scan: a letter landing while the inbox reads gets a
	// fresh wake-up instead of hiding behind the old marker. A spurious "empty" next turn is the
	// worst case; a lost letter would be worse.
	if !keep {
		os.Remove(f.WakeMarker(who))
	}
	if who == "coord" {
		os.Remove(filepath.Join(f.Dir, ".overdue-notice")) // mail is being read: stop nagging
	}
	letters := mail.List(box)
	if len(letters) == 0 {
		fmt.Fprintf(out, "inbox (%s): empty\n", who)
		os.Remove(f.WakeMarker(who))
		return
	}
	arch := ""
	if !keep {
		arch = f.MailArchive
	}
	mail.RenderInbox(out, letters, arch)
	if keep {
		return nil
	}
	os.MkdirAll(arch, 0o777)
	for _, p := range letters {
		to := filepath.Join(arch, filepath.Base(p))
		if os.Rename(p, to) == nil {
			read = append(read, to)
		}
	}
	return read
}
