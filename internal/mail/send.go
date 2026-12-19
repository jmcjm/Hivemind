package mail

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/alert"
	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/shquote"
)

// Message is what a sender hands to Send: everything of a letter but its recipient and time.
type Message struct {
	From    string // HIVE_DRONE of the sender, or coord
	Kind    string // msg unless set
	Subject string
	Body    string
	// Extra members of the letter after body (Letter.Extra). A letter forwarded to a remote
	// coordinator over the legacy route leaves them behind.
	Extra []pyjson.Member
}

// Poster delivers mail. Out gets the "send: …" lines, Err the failures.
type Poster struct {
	Cfg     *config.Config
	Machine paths.Machine
	Herdr   herdr.Client
	Out     io.Writer
	Err     io.Writer
	// SSH is the ssh program for a remote coordinator's mail; "ssh" from PATH when empty.
	SSH string
}

// WakeText is what a drone finds typed into its prompt when mail arrives.
const WakeText = "HIVE-MAIL: new mail. Run: hive inbox"

// Send is `hive send <to> <subject>` from front f. to is coord, a drone, all (every drone of the
// front but the sender, and coord unless the sender is coord), <front>:coord or <front>:<drone>;
// a bare drone name that lives in another front reaches it there. It prints one "send: …" line
// per delivered letter and returns false when any target failed: callers that move their own
// marker only after a delivered letter depend on it.
func (p *Poster) Send(ctx context.Context, f paths.Front, to string, m Message) bool {
	if m.Kind == "" {
		m.Kind = "msg"
	}
	var targets []string
	if to == "all" {
		for _, n := range drone.Names(f) {
			if n != m.From {
				targets = append(targets, n)
			}
		}
		if m.From != "coord" {
			targets = append(targets, "coord")
		}
	} else {
		targets = []string{to}
	}
	if len(targets) == 0 {
		fmt.Fprintln(p.Out, "send: no recipients")
		return true
	}
	ok := true
	for _, t := range targets {
		if !p.sendOne(ctx, f, t, m) {
			ok = false
		}
	}
	return ok
}

func (p *Poster) sendOne(ctx context.Context, f paths.Front, t string, m Message) bool {
	a := ParseAddress(t)
	if a.Name != "all" && !ValidMailbox(a.Name) {
		fmt.Fprintf(p.Err, "send: '%s' is no address — coord, a drone, all, <front>:coord or <front>:<drone>; not sent\n", t)
		return false
	}
	tfront := ""
	if a.Explicit {
		tfront = a.Front
		if a.Name == "all" {
			fmt.Fprintf(p.Err, "send: a broadcast stays within its front — not sent to %s:all\n", tfront)
			return false
		}
		if tfront != paths.DefaultLabel && !(paths.ValidFront(tfront) && isDir(p.Machine.FrontDir(tfront))) {
			fmt.Fprintf(p.Err, "send: unknown front '%s' — not sent to %s:%s\n", tfront, tfront, a.Name)
			return false
		}
		// An address names a front and a drone in it; a drone that lives elsewhere is a wrong
		// address, not one to reroute quietly.
		if a.Name != "coord" && !drone.Exists(p.Machine.Front(tfront), a.Name) {
			where := ""
			if w, ok := p.Machine.DroneFront(a.Name); ok {
				where = " (it belongs to front " + paths.Label(w) + ")"
			}
			fmt.Fprintf(p.Err, "send: front %s has no drone %s%s — not sent\n", tfront, a.Name, where)
			return false
		}
	} else if t != "coord" && !drone.Exists(f, t) {
		if w, ok := p.Machine.DroneFront(t); ok {
			tfront = paths.Label(w)
		}
	}
	name := a.Name
	if tfront != "" && paths.Label(tfront) != f.Label() {
		// Another front's mailbox: the letter is posted under that front's rules (wake-up, alert,
		// remote forward), and the sender arrives as <front>:<name>, the address a reply goes to.
		in := m
		in.From = f.Label() + ":" + m.From
		if err := p.Deliver(ctx, p.Machine.Front(tfront), name, in, io.Discard); err != nil {
			fmt.Fprintf(p.Err, "send: could not deliver to %s:%s\n", tfront, name)
			return false
		}
		fmt.Fprintf(p.Out, "send: %s -> %s:%s: %s\n", m.From, tfront, name, m.Subject)
		return true
	}
	return p.Deliver(ctx, f, name, m, p.Out) == nil
}

// Deliver puts one letter into mailbox `to` of front f and wakes the recipient, printing its
// "send: …" line on out. Coord mail of a front whose coordinator is on another machine (hive coord
// --remote) travels over ssh first; when that fails the letter stays in the local mailbox,
// undelivered but not lost. The error is set when the letter could not be written.
func (p *Poster) Deliver(ctx context.Context, f paths.Front, to string, m Message, out io.Writer) error {
	if m.Kind == "" {
		m.Kind = "msg"
	}
	if to == "coord" {
		if remote := CoordRemote(f); remote != "" && p.Forward(ctx, f, remote, m) {
			fmt.Fprintf(out, "send: %s -> coord@%s: %s\n", m.From, remote, m.Subject)
			return nil
		}
	}
	if _, err := Put(f.Mailbox(to), Letter{From: m.From, To: to, Kind: m.Kind, Subject: m.Subject, Body: m.Body, Extra: m.Extra}); err != nil {
		fmt.Fprintf(p.Err, "send: could not write the letter to %s's mailbox\n", to)
		return err
	}
	p.Wake(ctx, f, to)
	fmt.Fprintf(out, "send: %s -> %s: %s\n", m.From, to, m.Subject)
	return nil
}

// RemoteCommand is the command line a remote coordinator's machine runs for a forwarded letter:
// the shipped hive there, sending to coord as <from>@<this host>, in the same front.
func RemoteCommand(front string, m Message, host string) string {
	var b strings.Builder
	if front != "" {
		b.WriteString("HIVE_FRONT=" + shquote.Quote(front) + " ")
	}
	b.WriteString("HIVE_DRONE=" + shquote.Quote(m.From+"@"+host) + " KIND=" + shquote.Quote(m.Kind) +
		"             \"$HOME/.claude/skills/hivemind/hive\" send coord " + shquote.Quote(m.Subject))
	return b.String()
}

// PeerRoute carries a letter for a coordinator registered as peer:<name> (hive coord --remote
// peer:<name>) through the peers plugin, which sets it when it is compiled in. An error leaves
// the letter in the local mailbox; a letter the plugin queued for a retry is not an error.
var PeerRoute func(ctx context.Context, cfg *config.Config, h herdr.Client, f paths.Front, peer string, m Message) error

// Forward hands the letter to the remote coordinator's hive over ssh, the body on stdin, and
// reports whether the remote send succeeded. The sweep retries stranded letters through it. A
// coordinator registered as peer:<name> is reached through the peers plugin instead.
func (p *Poster) Forward(ctx context.Context, f paths.Front, remote string, m Message) bool {
	if peer, ok := strings.CutPrefix(remote, "peer:"); ok {
		if PeerRoute == nil {
			fmt.Fprintf(p.Err, "send: coord of front %s is peer:%s, and this hive has no peers plugin\n", f.Label(), peer)
			return false
		}
		if err := PeerRoute(ctx, p.Cfg, p.Herdr, f, peer, m); err != nil {
			fmt.Fprintf(p.Err, "send: coord@%s: %v\n", peer, err)
			return false
		}
		return true
	}
	ssh := p.SSH
	if ssh == "" {
		ssh = "ssh"
	}
	cmd := exec.CommandContext(ctx, ssh, "-o", "BatchMode=yes", "-o", "ConnectTimeout=5", remote,
		RemoteCommand(f.Name, m, ShortHost()))
	cmd.Stdin = strings.NewReader(m.Body)
	return cmd.Run() == nil
}

// ShortHost is hostname -s: the host name up to its first dot.
func ShortHost() string {
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	return h
}

// Wake tells the recipient of a new letter in front f. A drone gets WakeText typed into its
// prompt, with these safeguards: never an adopted agent (its inbox would read the coordinator's
// mailbox), never a dead or blocked pane, never over text a human left in the prompt; one
// wake-up per batch, marked by F/.wake-<drone> until its inbox runs, and the marker expires after
// HIVE_WAKE_TTL seconds (900) so a lost wake-up is retried; F/.wake-lock keeps two senders from
// typing into one prompt at once. The coordinator is never typed to: its watcher prints the
// letter. Only when nobody has listened for the grace period, and a loud letter waits, the human
// gets a desktop alert (StrandedNotice). A remote coordinator has no watcher here.
func (p *Poster) Wake(ctx context.Context, f paths.Front, who string) {
	if who == "coord" {
		if CoordRemote(f) != "" {
			return
		}
		if CoordUnheard(ctx, p.Cfg, p.Herdr, f, time.Now()) && len(Loud(f.Mailbox("coord"), p.watchAll())) > 0 {
			p.StrandedNotice(ctx, f)
		}
		return
	}
	m, err := drone.Load(f, who)
	if err != nil {
		return
	}
	pane := m.Get("pane_id")
	if pane == "" || m.Get("adopted") == "True" {
		return
	}
	unlock, err := lock.Flock(f.WakeLock, 15*time.Second)
	if err != nil {
		return
	}
	defer unlock()
	mark := f.WakeMarker(who)
	if age, ok := mtime(mark); ok {
		if time.Now().Unix()-age < int64(p.Cfg.Secs("HIVE_WAKE_TTL", 900)) {
			return // already woken, do not spam
		}
		os.Remove(mark) // stale: retry the wake-up
	}
	switch herdr.Status(ctx, p.Herdr, pane) {
	case "dead", "blocked":
		return
	}
	if t, err := engine.PromptPending(ctx, p.Herdr, pane, m); err != nil || t != "" {
		return // a human is typing, or the prompt cannot be read; the mail can wait
	}
	if p.Herdr.AgentPrompt(ctx, pane, WakeText) != nil {
		return
	}
	touch(mark)
}

func (p *Poster) watchAll() bool {
	v, _ := p.Cfg.Get("HIVE_WATCH_ALL")
	return v == "1"
}

// Stranded notice outcomes.
const (
	NoticeSent    = 0
	NoticeHeld    = 1 // the rate limit held it back
	NoticeUnseen  = 2 // no channel took it
	strandedLimit = 900
)

// StrandedNotice pings the human about coord mail nobody hears, at most once per 15 minutes per
// front (F/.stranded-notice). The marker goes down before the alert, so the rest of a burst
// finds it at once, and comes off again when no channel took the alert. via names the channel.
func (p *Poster) StrandedNotice(ctx context.Context, f paths.Front) (outcome int, via string) {
	mark := StrandedMark(f)
	if m, ok := mtime(mark); ok && time.Now().Unix()-m < strandedLimit {
		return NoticeHeld, ""
	}
	touch(mark)
	n := len(Loud(f.Mailbox("coord"), p.watchAll()))
	tag, fopt := "", ""
	if f.Name != "" {
		tag, fopt = " ("+f.Name+")", "--front "+f.Name+" "
	}
	via, ok := alert.Human(ctx, p.Herdr, "Swarm mail"+tag+": no coordinator is listening",
		fmt.Sprintf("%d letter(s) waiting. In the coordinator session run: hive %scoord", n, fopt))
	if ok {
		return NoticeSent, via
	}
	os.Remove(mark)
	return NoticeUnseen, ""
}

// ValidMailbox reports whether who names a mailbox: coord or a name a drone may have. Anything
// else joined under mail/ could name another directory (../drones/<name>).
func ValidMailbox(who string) bool { return who == "coord" || drone.ValidName(who) }

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
