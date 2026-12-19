package peers

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
)

// ExitQueued is hive peer send's status for a letter no transport took yet: it waits in the
// outbox and the sync job retries it (EX_TEMPFAIL).
const ExitQueued = 75

// Commands are hive peer and its subcommands.
func (plug) Commands(h plugin.Host) []*cobra.Command {
	root := &cobra.Command{
		Use:   "peer <send|reply|receive|log|status|sync|authorize>",
		Short: "mail between the coordinators of two machines (plugin peers)",
		Long: "Coordinator-to-coordinator mail across machines. Addresses are coord@<peer> and\n" +
			"<front>:coord@<peer>; peers, transports and what each peer may reach are in\n" +
			"$HIVE_DIR/peers.conf (default deny). Mail from a peer arrives as a letter labelled PEER.",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{"hive/plugin": Name},
		RunE:        func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.AddCommand(sendCmd(h), replyCmd(h), receiveCmd(h), logCmd(h), statusCmd(h), syncCmd(h), authorizeCmd(h))
	return []*cobra.Command{root}
}

// fail prints "hive: peer: <msg>" and ends with code.
func fail(cmd *cobra.Command, code int, format string, a ...any) error {
	fmt.Fprintf(cmd.ErrOrStderr(), "hive: peer: %s\n", fmt.Sprintf(format, a...))
	return plugin.ExitCode(code)
}

// options are the flags of send and reply, read by hand after the positional arguments: a
// subject that starts with - or holds -- is text, not a flag.
type options struct {
	body, subject, via string
	bodySet, read      bool
	attach             []string
}

func parseOptions(args []string, withSubject bool) (options, error) {
	var o options
	for i := 0; i < len(args); i++ {
		a := args[i]
		val := func() (string, error) {
			if k, v, ok := strings.Cut(a, "="); ok && strings.HasPrefix(k, "--") {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", a)
			}
			i++
			return args[i], nil
		}
		name, _, _ := strings.Cut(a, "=")
		var err error
		switch name {
		case "--body":
			o.body, err = val()
			o.bodySet = true
		case "--attach":
			var f string
			f, err = val()
			o.attach = append(o.attach, f)
		case "--via":
			o.via, err = val()
			if err == nil && o.via != "ssh" && o.via != "github" {
				err = fmt.Errorf("--via is ssh or github")
			}
		case "--read-receipt":
			o.read = true
		case "--subject":
			if !withSubject {
				return o, fmt.Errorf("unknown option %s", a)
			}
			o.subject, err = val()
		default:
			return o, fmt.Errorf("unknown option %s", a)
		}
		if err != nil {
			return o, err
		}
	}
	return o, nil
}

// fill puts the body (from stdin when --body is not given and stdin is not a terminal), the
// attachments and the receipt request into e.
func (o options) fill(cmd *cobra.Command, e *Envelope) error {
	if o.bodySet {
		e.Body = o.body
	} else if f, ok := cmd.InOrStdin().(*os.File); !ok || !isTerminal(f) {
		b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), MaxText+1))
		if err != nil {
			return err
		}
		e.Body = strings.TrimRight(string(b), "\n")
	}
	if !utf8.ValidString(e.Body) || strings.ContainsRune(e.Body, 0) {
		return errors.New("the body is not UTF-8 text")
	}
	for _, p := range o.attach {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if !utf8.Valid(b) || strings.ContainsRune(string(b), 0) {
			return fmt.Errorf("%s is not UTF-8 text — attachments are text only", p)
		}
		e.Attachments = append(e.Attachments, Attachment{Name: filepath.Base(p), Text: string(b)})
	}
	if o.read {
		e.Receipt = ReceiptRead
	}
	return nil
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// coordOnly refuses a drone: peer mail is between coordinators.
func coordOnly(cmd *cobra.Command) error {
	if d := os.Getenv("HIVE_DRONE"); d != "" && d != "coord" {
		return fail(cmd, 1, "only a coordinator writes to another machine (HIVE_DRONE=%s)", d)
	}
	return nil
}

// front is the front this command acts for, as the setup resolved it.
func front() string { return paths.Label(os.Getenv("HIVE_FRONT")) }

// deliver sends e and reports the outcome.
func deliver(cmd *cobra.Command, p *Peers, e Envelope, via string) error {
	o, queued, err := p.Send(context.Background(), e, via)
	out := cmd.OutOrStdout()
	switch {
	case err == nil:
		what := "sent"
		if o.Reply.Delivered != "" {
			what = "delivered to front " + o.Reply.Delivered
		}
		fmt.Fprintf(out, "peer: %s -> %s via %s (%s): %s\n", e.From.Address(), e.To.Address(), o.Via, what, e.Subject)
		fmt.Fprintf(out, "peer: id %s  thread %s\n", e.ID, e.Thread)
		return nil
	case queued:
		fmt.Fprintf(out, "peer: queued %s for %s — %v; the sync job retries it (hive peer sync)\n", e.ID, e.To.Address(), err)
		return plugin.ExitCode(ExitQueued)
	}
	return fail(cmd, 1, "%v", err)
}

func sendCmd(h plugin.Host) *cobra.Command {
	return &cobra.Command{
		Use:   "send <[front:]coord@peer> <subject> [--body TEXT] [--attach FILE]… [--via ssh|github] [--read-receipt]",
		Short: "write to another machine's coordinator",
		Long: "Sends a letter to a coordinator on another machine. Without --body the body comes from\n" +
			"stdin when it is not a terminal. Body and attachments are capped at 64 KiB, text only,\n" +
			"and a letter that looks like it holds a secret is refused. A transport that is not\n" +
			"confidential (GitHub) is used only with --via. Exit 0 sent, 75 queued for a retry, 1 refused.",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
				return cmd.Help()
			}
			if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
				return fail(cmd, 1, "usage: hive peer send <[front:]coord@peer> <subject> [--body TEXT]")
			}
			if err := coordOnly(cmd); err != nil {
				return err
			}
			to, err := ParseTarget(args[0])
			if err != nil {
				return fail(cmd, 1, "%v", err)
			}
			o, err := parseOptions(args[2:], false)
			if err != nil {
				return fail(cmd, 1, "%v", err)
			}
			p, err := Open(h)
			if err != nil {
				return fail(cmd, 1, "%v", err)
			}
			if to.Machine == p.Self {
				return fail(cmd, 1, "%s is this machine — use hive send", to.Machine)
			}
			e := p.NewEnvelope(front(), to, args[1], "")
			if err := o.fill(cmd, &e); err != nil {
				return fail(cmd, 1, "%v", err)
			}
			return deliver(cmd, p, e, o.via)
		},
	}
}

func replyCmd(h plugin.Host) *cobra.Command {
	return &cobra.Command{
		Use:   "reply <id> [--subject S] [--body TEXT] [--attach FILE]… [--via ssh|github] [--read-receipt]",
		Short: "answer a peer's letter in its thread",
		Long: "Answers the letter <id> (the inbox shows it under a PEER letter) to its sender, in the\n" +
			"same thread; the subject is Re: <its subject> unless --subject is given.",
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && (args[0] == "--help" || args[0] == "-h") {
				return cmd.Help()
			}
			if len(args) < 1 || !ValidID(args[0]) {
				return fail(cmd, 1, "usage: hive peer reply <id> [--body TEXT]")
			}
			if err := coordOnly(cmd); err != nil {
				return err
			}
			o, err := parseOptions(args[1:], true)
			if err != nil {
				return fail(cmd, 1, "%v", err)
			}
			p, err := Open(h)
			if err != nil {
				return fail(cmd, 1, "%v", err)
			}
			e, err := p.ReplyTo(args[0], front(), o.subject, "")
			if err != nil {
				return fail(cmd, 1, "%v", err)
			}
			if err := o.fill(cmd, &e); err != nil {
				return fail(cmd, 1, "%v", err)
			}
			return deliver(cmd, p, e, o.via)
		},
	}
}

func receiveCmd(h plugin.Host) *cobra.Command {
	var peer string
	c := &cobra.Command{
		Use:   "receive [--peer <name>]",
		Short: "take one letter from a peer on stdin (the ssh transport runs this)",
		Long: "Reads an envelope on stdin, checks it against peers.conf and delivers it. --peer binds\n" +
			"the letter to that peer: the forced command of a restricted key passes it, and the\n" +
			"letter is then trusted as verified; without it the sender's own word is taken and the\n" +
			"letter is labelled unverified. Prints {\"ok\":…}; exit 0 delivered or duplicate,\n" +
			"3 refused, 4 malformed.",
		Args:        cobra.NoArgs,
		Annotations: map[string]string{"hive/skip-setup": "1"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			reply := func(r Reply, code int) error {
				b, _ := json.Marshal(r, jsontext.EscapeForHTML(false))
				fmt.Fprintf(out, "%s\n", b)
				if code != 0 {
					return plugin.ExitCode(code)
				}
				return nil
			}
			if peer != "" && !ValidMachine(peer) {
				return reply(Reply{Error: "--peer " + peer + " is not a peer name"}, ExitRefused)
			}
			p, err := Open(h)
			if err != nil {
				return reply(Reply{Error: err.Error()}, ExitRefused)
			}
			b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxWire+1))
			if err != nil || len(b) > maxWire {
				return reply(Reply{Error: "the envelope is too large or unreadable"}, ExitMalformed)
			}
			e, err := ParseEnvelope(b)
			if err != nil {
				return reply(Reply{ID: e.ID, Error: err.Error()}, ExitMalformed)
			}
			in := Inbound{Env: e, Peer: peer, Via: "ssh", Trust: "verified"}
			if peer == "" {
				in.Trust = "unverified"
			}
			return reply(p.Receive(context.Background(), in))
		},
	}
	c.Flags().StringVar(&peer, "peer", "", "the peer the ssh key belongs to (authorized_keys forced command)")
	return c
}

func logCmd(h plugin.Host) *cobra.Command {
	var thread, peer string
	var asJSON bool
	c := &cobra.Command{
		Use:   "log [--thread T] [--peer P] [--json]",
		Short: "the history of peer mail: sent, received, acknowledged, read, refused",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			for _, e := range NewStore(h.Paths().Dir).Log() {
				if (thread != "" && e.Thread != thread) || (peer != "" && e.Peer != peer) {
					continue
				}
				if asJSON {
					b, _ := json.Marshal(e, jsontext.EscapeForHTML(false))
					fmt.Fprintf(out, "%s\n", b)
					continue
				}
				arrow := "->"
				if e.Dir == "in" {
					arrow = "<-"
				}
				party := e.To.Address()
				if e.Dir == "in" {
					party = e.From.Address()
				}
				line := fmt.Sprintf("%s  %-9s %s %s  %s", e.TS, e.Event, arrow, party, e.Subject)
				var tags []string
				if e.Via != "" {
					tags = append(tags, "via "+e.Via)
				}
				if e.Trust != "" && e.Trust != "verified" {
					tags = append(tags, e.Trust)
				}
				tags = append(tags, "id "+e.ID)
				if e.Thread != "" && e.Thread != e.ID {
					tags = append(tags, "thread "+e.Thread)
				}
				fmt.Fprintf(out, "%s  [%s]\n", line, strings.Join(tags, ", "))
				if e.Note != "" {
					fmt.Fprintf(out, "    %s\n", e.Note)
				}
			}
			return nil
		},
	}
	c.Flags().StringVar(&thread, "thread", "", "only this thread")
	c.Flags().StringVar(&peer, "peer", "", "only this peer")
	c.Flags().BoolVar(&asJSON, "json", false, "one JSON object per line")
	return c
}

func statusCmd(h plugin.Host) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "this machine's name, its peers, what they may reach, and the outbox",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := Open(h)
			if err != nil {
				return fail(cmd, 1, "%v", err)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "self: %s\n", p.Self)
			for _, n := range p.Conf.Order {
				for i, t := range p.Conf.Peers[n].Transports {
					where := t.Params["target"]
					if t.Kind == "github" {
						where = t.Params["repo"]
					}
					conf := ""
					if !t.Confidential {
						conf = "  (not confidential: only with --via " + t.Kind + ")"
					}
					fmt.Fprintf(out, "peer %s  %d. %s %s%s\n", n, i+1, t.Kind, where, conf)
				}
			}
			for _, a := range p.Conf.Accepts {
				who := "coordinators"
				if a.Drones {
					who = "coordinators and drones"
				}
				fmt.Fprintf(out, "accept %s -> %s of front %s\n", a.Peer, who, strings.Join(a.Fronts, ","))
			}
			if len(p.Conf.Accepts) == 0 {
				fmt.Fprintln(out, "accept: none — no peer may write here")
			}
			items := p.Store.Items("outbox")
			fmt.Fprintf(out, "outbox: %d letter(s)\n", len(items))
			for _, it := range items {
				fmt.Fprintf(out, "  %s -> %s  attempts %d  %s\n    %s\n", it.Env.ID, it.Env.To.Address(), it.Attempts, it.Env.Subject, it.LastError)
			}
			if n := len(p.Store.Items("failed")); n > 0 {
				fmt.Fprintf(out, "failed: %d letter(s) in %s\n", n, p.Store.path("failed"))
			}
			return nil
		},
	}
}

func syncCmd(h plugin.Host) *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "sync [--force]",
		Short: "retry the outbox and poll the GitHub transports now (the sync job does it every 2 min)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := Open(h)
			if err != nil {
				return fail(cmd, 1, "%v", err)
			}
			sent, waiting, failed := p.Flush(context.Background(), force)
			fmt.Fprintf(cmd.OutOrStdout(), "peer: outbox — %d sent, %d waiting, %d failed\n", sent, waiting, failed)
			if err := p.pollAll(context.Background()); err != nil {
				return fail(cmd, 1, "%v", err)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&force, "force", false, "retry every letter now, not only the due ones")
	return c
}

func authorizeCmd(h plugin.Host) *cobra.Command {
	return &cobra.Command{
		Use:   "authorize <peer> <pubkey-file>",
		Short: "print the authorized_keys line that lets a peer's key deliver mail and nothing else",
		Long: "Prints the line for ~/.ssh/authorized_keys on this machine: the key may only run\n" +
			"hive peer receive, bound to that peer. It writes nothing; installing it is yours.",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !ValidMachine(args[0]) {
				return fail(cmd, 1, "%q is not a peer name", args[0])
			}
			b, err := os.ReadFile(args[1])
			if err != nil {
				return fail(cmd, 1, "%v", err)
			}
			key := strings.TrimSpace(string(b))
			f := strings.Fields(key)
			if strings.Contains(key, "\n") || len(f) < 2 ||
				!(strings.HasPrefix(f[0], "ssh-") || strings.HasPrefix(f[0], "ecdsa-") || strings.HasPrefix(f[0], "sk-")) {
				return fail(cmd, 1, "%s is not one public key line (ssh-ed25519 AAAA… comment) — options are added here, not taken", args[1])
			}
			fmt.Fprintf(cmd.OutOrStdout(), "command=\"$HOME/.local/bin/hive peer receive --peer %s\",restrict %s\n", args[0], key)
			return nil
		},
	}
}
