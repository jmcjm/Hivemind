// Package peers is the compiled-in plugin for mail between the coordinators of two machines.
//
// A coordinator writes to coord@<peer> or <front>:coord@<peer>. The letter travels as an
// Envelope over the peer's transports in the order peers.conf lists them: ssh, where the
// receiving key is restricted to `hive peer receive --peer <name>`, and GitHub issues (the schiza
// channel), which is never used for a letter unless the sender names it, because GitHub is not a
// place for confidential mail. The receiver checks its ACL (default deny, coordinators only),
// drops duplicates, and delivers a normal letter of kind "peer" that the watcher and the inbox
// mark as coming from another coordinator, not the owner. Letters that no transport took wait in
// an outbox that the sync job retries with backoff; both sides keep an append-only log.
package peers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// Peers is the plugin at work on one machine.
type Peers struct {
	H     plugin.Host
	Conf  *Conf
	Store Store
	Self  string
	Now   func() time.Time
}

// Open reads the machine's peer configuration.
func Open(h plugin.Host) (*Peers, error) {
	dir := h.Paths().Dir
	c, err := LoadConf(dir)
	if err != nil {
		return nil, err
	}
	self := h.Setting("HIVE_MACHINE", c.Self)
	if self == "" {
		self = mail.ShortHost()
	}
	if !ValidMachine(self) {
		return nil, fmt.Errorf("this machine's name %q is not a valid peer name — set self in peers.conf or HIVE_MACHINE", self)
	}
	return &Peers{H: h, Conf: c, Store: NewStore(dir), Self: self, Now: time.Now}, nil
}

// Outcome of a send attempt.
type Outcome struct {
	Via   string
	Reply Reply
}

// attempt hands an envelope to the first of the peer's transports that takes it. A transport
// that is not confidential is used only when via names it. A refusal ends the attempt: the
// peer's hive has spoken, another transport would get the same answer.
func (p *Peers) attempt(ctx context.Context, peer, via string, e Envelope) (Outcome, error) {
	pc, ok := p.Conf.Peers[peer]
	if !ok {
		return Outcome{}, &Refusal{Msg: "peers.conf has no peer " + peer}
	}
	var errs []string
	tried := 0
	for _, t := range pc.Transports {
		if via != "" && t.Kind != via {
			continue
		}
		if via == "" && !t.Confidential {
			continue
		}
		if e.Kind == KindReceipt && t.Kind == "github" {
			continue // a receipt is no post for the readable history
		}
		tried++
		var r Reply
		var err error
		switch t.Kind {
		case "ssh":
			r, err = p.sshSend(ctx, t, e)
		case "github":
			r, err = p.githubSend(ctx, peer, t, e)
		}
		if err == nil {
			return Outcome{Via: t.Kind, Reply: r}, nil
		}
		if IsRefusal(err) {
			return Outcome{Via: t.Kind}, err
		}
		errs = append(errs, err.Error())
	}
	if tried == 0 {
		msg := "peer " + peer + " has no transport for this letter"
		if via != "" {
			msg = "peer " + peer + " has no " + via + " transport"
		} else if e.Kind == KindPeer {
			msg += " — its only transports are not confidential; name one with --via if this letter may travel there"
		}
		return Outcome{}, &Refusal{Msg: msg}
	}
	return Outcome{}, errors.New(strings.Join(errs, "; "))
}

// Send queues a new envelope and tries it at once. It returns the outcome when a transport
// took it; a transient failure leaves it in the outbox (queued true) and a refusal moves it to
// failed/.
func (p *Peers) Send(ctx context.Context, e Envelope, via string) (o Outcome, queued bool, err error) {
	if err := e.Check(); err != nil {
		return o, false, err
	}
	if what := ScanSecrets(e); what != "" {
		return o, false, fmt.Errorf("not sent: it looks like it holds %s — name where the secret lives instead of sending it", what)
	}
	now := p.Now()
	it := Item{Env: e, Peer: e.To.Machine, Via: via, FirstAt: now.Unix(), NextAt: now.Unix()}
	if err := p.Store.Put("outbox", it); err != nil {
		return o, false, fmt.Errorf("could not write the outbox: %v", err)
	}
	o, err = p.try(ctx, &it)
	if err != nil && !IsRefusal(err) {
		return o, true, err
	}
	return o, false, err
}

// try makes one attempt at an outbox item and settles it: delivered (out of the outbox, logged),
// refused (to failed/, logged), or not yet (attempts and the next try written back).
func (p *Peers) try(ctx context.Context, it *Item) (Outcome, error) {
	o, err := p.attempt(ctx, it.Peer, it.Via, it.Env)
	now := p.Now()
	switch {
	case err == nil:
		p.Store.Remove("outbox", it.Env.ID)
		sent := EntryOf(EvSent, "out", it.Peer, it.Env)
		sent.Via = o.Via
		es := []Entry{sent}
		if o.Reply.Delivered != "" || o.Reply.Duplicate {
			a := EntryOf(EvAcked, "out", it.Peer, it.Env)
			a.Via, a.Note = o.Via, "delivered to front "+o.Reply.Delivered
			if o.Reply.Duplicate {
				a.Note = "the peer had it already"
			}
			es = append(es, a)
		}
		p.Store.Append(es...)
		return o, nil
	case IsRefusal(err):
		it.LastError = err.Error()
		p.Store.Put("failed", *it)
		p.Store.Remove("outbox", it.Env.ID)
		r := EntryOf(EvRefused, "out", it.Peer, it.Env)
		r.Via, r.Note = o.Via, err.Error()
		p.Store.Append(r)
		return o, err
	}
	it.Attempts++
	it.LastError = err.Error()
	it.NextAt = now.Add(backoff(it.Attempts)).Unix()
	p.Store.Put("outbox", *it)
	if it.Attempts == 1 {
		q := EntryOf(EvQueued, "out", it.Peer, it.Env)
		q.Note = err.Error()
		p.Store.Append(q)
	}
	return o, err
}

// backoff is the wait before attempt n+1: a minute, doubling, at most an hour.
func backoff(n int) time.Duration {
	d := time.Minute
	for i := 1; i < n && d < time.Hour; i++ {
		d *= 2
	}
	return min(d, time.Hour)
}

// giveUp is HIVE_PEER_GIVEUP: how long a letter may wait in the outbox, default a day.
func (p *Peers) giveUp() time.Duration {
	if d, err := time.ParseDuration(p.H.Setting("HIVE_PEER_GIVEUP", "")); err == nil && d > 0 {
		return d
	}
	if n, ok := atoi(p.H.Setting("HIVE_PEER_GIVEUP", "")); ok && n > 0 {
		return time.Duration(n) * time.Second
	}
	return 24 * time.Hour
}

func atoi(s string) (int, bool) {
	n := 0
	if s == "" {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

// Flush retries the outbox: every item that is due, or all of them with force. An item past
// HIVE_PEER_GIVEUP goes to failed/, and the coordinator of the front it was sent from gets a
// letter about it; so does one the peer refused.
func (p *Peers) Flush(ctx context.Context, force bool) (sent, waiting, failed int) {
	now := p.Now()
	for _, it := range p.Store.Items("outbox") {
		if now.Sub(time.Unix(it.FirstAt, 0)) > p.giveUp() {
			p.Store.Put("failed", it)
			p.Store.Remove("outbox", it.Env.ID)
			f := EntryOf(EvFailed, "out", it.Peer, it.Env)
			f.Note = "gave up after " + p.giveUp().String() + ": " + it.LastError
			p.Store.Append(f)
			p.tellLocal(ctx, it, "not delivered within "+p.giveUp().String()+": "+it.LastError)
			failed++
			continue
		}
		if !force && it.NextAt > now.Unix() {
			waiting++
			continue
		}
		_, err := p.try(ctx, &it)
		switch {
		case err == nil:
			sent++
		case IsRefusal(err):
			p.tellLocal(ctx, it, err.Error())
			failed++
		default:
			waiting++
		}
	}
	return sent, waiting, failed
}

// tellLocal writes to the coordinator of the front a letter was sent from that it did not reach
// the peer. Receipts are not worth a letter, and a front whose coordinator is remote gets none:
// the log has it.
func (p *Peers) tellLocal(ctx context.Context, it Item, why string) {
	if it.Env.Kind != KindPeer {
		return
	}
	front := it.Env.From.Front
	if front == paths.DefaultLabel {
		front = ""
	}
	if mail.CoordRemote(p.H.Paths().Front(front)) != "" {
		return // that coordinator is elsewhere: the letter would travel the same failing way
	}
	p.H.Send(ctx, plugin.Mail{From: "peers", Front: front, To: "coord", Kind: "msg",
		Subject: "PEER MAIL NOT DELIVERED to " + it.Env.To.Address() + ": " + it.Env.Subject,
		Body: why + "\n\nThe letter is kept in " + p.Store.path("failed", it.Env.ID+".json") +
			"\nhive peer log --thread " + it.Env.Thread + " shows the thread."})
}

// Inbound is a letter that arrived from a peer.
type Inbound struct {
	Env Envelope
	// Peer is the peer the transport vouches for, "" when it vouches for none (an unrestricted
	// ssh key): the envelope's from.machine is then taken on its word, as unverified.
	Peer string
	Via  string
	// Trust: verified (a key bound to the peer), unverified (an unrestricted key), github (the
	// shared GitHub account: anyone with access to the repo).
	Trust string
}

// Receive checks and delivers one letter from a peer. code is the exit status of hive peer
// receive: 0 delivered or a duplicate, 3 refused, 4 malformed, 1 not written (try again).
func (p *Peers) Receive(ctx context.Context, in Inbound) (r Reply, code int) {
	e := in.Env
	r.ID = e.ID
	refuse := func(code int, format string, a ...any) (Reply, int) {
		r.Error = fmt.Sprintf(format, a...)
		peer := in.Peer
		if peer == "" {
			peer = e.From.Machine
		}
		x := EntryOf(EvRefused, "in", peer, e)
		x.Via, x.Trust, x.Note = in.Via, in.Trust, r.Error
		p.Store.Append(x)
		return r, code
	}
	if err := e.Check(); err != nil {
		return refuse(ExitMalformed, "%v", err)
	}
	peer := in.Peer
	if peer == "" {
		peer = e.From.Machine
	} else if e.From.Machine != peer {
		return refuse(ExitRefused, "the letter says it is from %s, but it came over the key of %s", e.From.Machine, peer)
	}
	if e.To.Machine != p.Self {
		return refuse(ExitRefused, "the letter is for machine %s, this is %s", e.To.Machine, p.Self)
	}
	if !p.Conf.Known(peer) {
		return refuse(ExitRefused, "%s is not a peer of %s", peer, p.Self)
	}
	frontName := e.To.Front
	if frontName == paths.DefaultLabel {
		frontName = ""
	}
	m := p.H.Paths()
	if fi, err := os.Stat(m.FrontDir(frontName)); err != nil || !fi.IsDir() {
		return refuse(ExitRefused, "no front %s on %s", e.To.Front, p.Self)
	}
	var orig Entry
	if e.Kind == KindReceipt && in.Via == "github" {
		// Receipts are never posted to GitHub, and the ids they would name are public there.
		return refuse(ExitRefused, "a receipt over GitHub is not accepted")
	}
	if e.Kind == KindReceipt {
		// A receipt answers a letter this machine sent to that peer; nothing else lets it in.
		var ok bool
		orig, ok = p.Store.Find(e.InReplyTo, EvSent)
		if !ok || orig.Peer != peer {
			return refuse(ExitRefused, "a receipt for %s, which was not sent to %s", e.InReplyTo, peer)
		}
	} else if !p.Conf.Allows(peer, e.To.Front, e.To.Name) {
		what := "the coordinator of front " + e.To.Front
		if e.To.Name != "coord" {
			what = e.To.Name + " in front " + e.To.Front + " (only coordinators unless the accept line ends in drones)"
		}
		return refuse(ExitRefused, "%s may not write to %s on %s (no accept line in peers.conf)", peer, what, p.Self)
	}
	switch err := p.Store.MarkSeen(e.ID); {
	case errors.Is(err, ErrSeen):
		x := EntryOf(EvDuplicate, "in", peer, e)
		x.Via, x.Trust = in.Via, in.Trust
		p.Store.Append(x)
		r.OK, r.Duplicate, r.Delivered = true, true, e.To.Front
		return r, 0
	case err != nil:
		r.Error = "could not record the letter: " + err.Error()
		return r, 1
	}
	peerObj := pyjson.NewObject()
	for _, kv := range [][2]string{{"machine", peer}, {"id", e.ID}, {"thread", e.Thread}, {"trust", in.Trust}, {"via", in.Via}} {
		peerObj.Set(kv[0], pyjson.NewString(kv[1]))
	}
	extra := []pyjson.Member{{Name: "peer", Value: peerObj}}
	// The recipient is named with its front: hive send would otherwise look a drone that is not
	// in that front up elsewhere and deliver it to a front the ACL never granted.
	letter := plugin.Mail{From: e.From.Address(), Front: frontName, To: e.To.Front + ":" + e.To.Name, Kind: mail.KindPeer,
		Subject: e.Subject, Body: e.Text()}
	ev := EvReceived
	if e.Kind == KindReceipt {
		letter.Kind, letter.To = mail.KindReceipt, e.To.Front+":coord"
		letter.Subject = "read by " + e.From.Address() + ": " + orig.Subject
		letter.Body = ""
		ev = EvRead
	} else if e.Receipt == ReceiptRead {
		extra = append(extra, pyjson.Member{Name: "receipt", Value: pyjson.NewString(ReceiptRead)})
	}
	letter.Extra = extra
	if err := p.H.Send(ctx, letter); err != nil {
		p.Store.Unsee(e.ID)
		r.Error = "could not deliver the letter: " + err.Error()
		return r, 1
	}
	x := EntryOf(ev, "in", peer, e)
	x.Via, x.Trust = in.Via, in.Trust
	if ev == EvRead {
		x.Note = "receipt for " + e.InReplyTo
		x.ID, x.Thread = e.InReplyTo, orig.Thread
	}
	p.Store.Append(x)
	r.OK, r.Delivered = true, e.To.Front
	return r, 0
}

// NewEnvelope is a letter from this machine's coordinator of front (a label) to to.
func (p *Peers) NewEnvelope(front string, to Party, subject, body string) Envelope {
	if front == "" {
		front = paths.DefaultLabel
	}
	id := NewID()
	return Envelope{V: 1, ID: id, Thread: id, From: Party{Machine: p.Self, Front: front, Name: "coord"}, To: to,
		Kind: KindPeer, Subject: subject, Body: body, SentAt: p.Now().Format(time.RFC3339), Receipt: ReceiptDelivered}
}

// Reply is a letter answering the received envelope id, in its thread, to its sender.
func (p *Peers) ReplyTo(id, front, subject, body string) (Envelope, error) {
	orig, ok := p.Store.Find(id, EvReceived)
	if !ok {
		orig, ok = p.Store.Find(id, EvSent)
		if !ok {
			return Envelope{}, fmt.Errorf("no letter %s in the peer log (hive peer log lists them)", id)
		}
		// Answering one's own letter: a follow-up in its thread, to the same recipient.
		orig.From, orig.To = orig.To, orig.From
	}
	if front == "" || front == paths.DefaultLabel {
		front = orig.To.Front
	}
	if subject == "" {
		subject = orig.Subject
		if !strings.HasPrefix(strings.ToLower(subject), "re:") {
			subject = "Re: " + subject
		}
	}
	e := p.NewEnvelope(front, orig.From, subject, body)
	e.Thread, e.InReplyTo = orig.Thread, id
	if e.Thread == "" {
		e.Thread = id
	}
	return e, nil
}

// readReceipt answers a letter the coordinator just read with a receipt, when it asked for one.
func (p *Peers) readReceipt(ctx context.Context, letter map[string]any) error {
	pm, _ := letter["peer"].(map[string]any)
	id, _ := pm["id"].(string)
	if r, _ := letter["receipt"].(string); r != ReceiptRead || !ValidID(id) {
		return nil
	}
	orig, ok := p.Store.Find(id, EvReceived)
	if !ok {
		return fmt.Errorf("letter %s is not in the peer log", id)
	}
	e := Envelope{V: 1, ID: NewID(), Thread: orig.Thread, InReplyTo: id, From: orig.To, To: orig.From,
		Kind: KindReceipt, Subject: "read: " + orig.Subject, SentAt: p.Now().Format(time.RFC3339), Receipt: ReceiptNone}
	if e.Thread == "" {
		e.Thread = id
	}
	_, _, err := p.Send(ctx, e, "")
	if err != nil && !IsRefusal(err) {
		return nil // queued: the sync job carries it
	}
	return err
}
