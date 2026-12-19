package cli

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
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
			read, err := inbox(cmd.OutOrStdout(), f, who, keep)
			app.receipts(cmd, f, who, read)
			if err != nil {
				return &ExitError{Code: 1, Msg: err.Error()}
			}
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

// inbox lists and, unless keep, consumes the mailbox; it returns where the consumed letters are
// now. Only letters written out whole are consumed: a failed write keeps the rest in the mailbox
// for the next inbox. A mailbox that cannot be read, a failed write or a letter that could not be
// archived (it would be delivered again) is the error.
func inbox(out io.Writer, f paths.Front, who string, keep bool) (read []string, err error) {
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
	letters, err := mail.ListErr(box)
	if err != nil {
		return nil, fmt.Errorf("inbox (%s): cannot read the mailbox: %v", who, err)
	}
	if len(letters) == 0 {
		if _, err := fmt.Fprintf(out, "inbox (%s): empty\n", who); err != nil {
			return nil, fmt.Errorf("inbox (%s): cannot write the listing: %v", who, err)
		}
		os.Remove(f.WakeMarker(who))
		return nil, nil
	}
	arch := ""
	if !keep {
		arch = f.MailArchive
	}
	shown, werr := mail.RenderInbox(out, letters, arch)
	if keep {
		if werr != nil {
			return nil, fmt.Errorf("inbox (%s): cannot write the listing: %v", who, werr)
		}
		return nil, nil
	}
	if len(shown) > 0 {
		if err := os.MkdirAll(arch, 0o777); err != nil {
			return nil, fmt.Errorf("inbox (%s): cannot create %s: %v — the letters stay in the mailbox", who, arch, err)
		}
	}
	var failed []string
	for _, p := range shown {
		to := filepath.Join(arch, filepath.Base(p))
		if err := os.Rename(p, to); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				failed = append(failed, filepath.Base(p))
			}
			continue
		}
		read = append(read, to)
	}
	switch {
	case werr != nil:
		return read, fmt.Errorf("inbox (%s): cannot write the listing: %v — %d unshown letter(s) stay in the mailbox", who, werr, len(letters)-len(shown))
	case len(failed) > 0:
		return read, fmt.Errorf("inbox (%s): could not archive %s — it will be listed again", who, strings.Join(failed, " "))
	}
	return read, nil
}
