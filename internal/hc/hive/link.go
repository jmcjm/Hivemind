package hive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// The mail between a front and its drones on another machine. The coordinator's ear exchanges it
// with that machine's outpost for as long as it listens (watchMachines); send, task and the look at
// a drone that ended make one exchange of their own. Exchanges may overlap, and either half of one
// may be lost: letters keep their names, so what comes twice is passed over, and the side that wrote
// a letter keeps it until the other has it on disk (here: until the drone has read it).

const (
	linkWait  = 20 * time.Second // how long an outpost waits for news
	linkLimit = 30 * time.Second
	// linkOnceLimit is for an exchange somebody waits for.
	linkOnceLimit = 10 * time.Second
	// linkDownAfter is how long exchanges fail before the coordinator hears of it.
	linkDownAfter = 2 * time.Minute
	linkRetry     = 2 * time.Second
)

// KindLink is the letter about a machine that does not answer, or answers again: always loud.
const KindLink = "link"

// errNews ends an exchange that waits when there is a letter to send.
var errNews = errors.New("a letter to send")

// link is a front's line to one machine.
type link struct {
	e  *Env
	id string
	// sent are the letters the outpost has; acked its letters that are safe here.
	sent  map[string]bool
	acked []string
	// held are its letters from drones not on record here.
	held map[string]bool
}

func (e *Env) newLink(id string) *link {
	return &link{e: e, id: id, sent: map[string]bool{}, held: map[string]bool{}}
}

// pending are the letters drones, the machine's, have not read, as far as is known here.
func (l *link) pending(drones []string) []linkLetter {
	var out []linkLetter
	for _, name := range drones {
		for _, p := range mail.List(l.e.Front.Mailbox(name)) {
			b := filepath.Base(p)
			if _, ok := letterFrom(b); ok {
				out = append(out, linkLetter{To: name, Name: b})
			}
		}
	}
	slices.SortFunc(out, func(a, b linkLetter) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func holds(ls []linkLetter, l linkLetter) bool {
	return slices.ContainsFunc(ls, func(m linkLetter) bool { return m.Name == l.Name && m.To == l.To })
}

func (l *link) request(wait time.Duration) *linkRequest {
	r := &linkRequest{Front: l.e.Front.Label(), Acked: l.acked, Reports: map[string]string{}, WaitMS: wait.Milliseconds()}
	for name := range l.e.dronesOn(l.id) {
		r.Reports[name] = l.e.stamp(name)
	}
	for name := range l.held {
		from, _ := letterFrom(name)
		if d, _ := l.e.drone(from); d == nil {
			r.Held = append(r.Held, name)
		}
	}
	size := 0
	for _, p := range l.pending(slices.Collect(maps.Keys(r.Reports))) {
		if !l.sent[p.Name] {
			b, err := os.ReadFile(filepath.Join(l.e.Front.Mailbox(p.To), p.Name))
			if size > linkBatch { // the next request's, which follows at once
				r.WaitMS = 0
			}
			if err != nil || len(b) > linkItemLimit || size > linkBatch {
				r.left = append(r.left, p)
				continue
			}
			size += len(b)
			r.Letters = append(r.Letters, linkLetter{To: p.To, Name: p.Name, Data: b})
		}
		r.Pending = append(r.Pending, p)
	}
	return r
}

// call sends r and waits for its answer, or until a letter comes up that was not there when r was made.
func (l *link) call(ctx context.Context, r *linkRequest, limit time.Duration, deliver bool) (*linkAnswer, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if r.WaitMS > 0 {
		drones := slices.Collect(maps.Keys(r.Reports))
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(300 * time.Millisecond):
				}
				for _, p := range l.pending(drones) {
					if !holds(r.Pending, p) && !holds(r.left, p) {
						cancel(errNews)
						return
					}
				}
			}
		}()
	}
	m, err := l.e.machineByID(ctx, l.id)
	if err != nil {
		return nil, err
	}
	var a linkAnswer
	if err := l.e.callOutpost(ctx, limit, m, "link", r, &a, deliver); err != nil {
		if context.Cause(ctx) == errNews {
			return nil, errNews
		}
		return nil, err
	}
	return &a, nil
}

// apply takes in the answer to r. Only what the machine's own drones send is taken, and no path of
// the other machine is used.
func (l *link) apply(r *linkRequest, a *linkAnswer) error {
	e := l.e
	unlock, err := lock.Flock(filepath.Join(e.Front.Dir, ".link-"+filepath.Base(l.id)+".lock"), 10*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	drones := e.dronesOn(l.id)
	for name, rep := range a.Reports {
		// Another exchange took a report since r was sent, or a task put it away: the next one tells.
		if drones[name] == nil || len(rep.Data) > linkItemLimit || e.stamp(name) != r.Reports[name] {
			continue
		}
		dir := e.Front.DroneDir(name)
		if err := tmpfile.Write(filepath.Join(dir, "report.md"), ".report.", rep.Data, 0o644); err != nil {
			return err
		}
		if err := tmpfile.Write(e.stampPath(name), ".report-stamp.", []byte(rep.Stamp+"\n"), 0o644); err != nil {
			return err
		}
	}
	l.acked = nil
	for _, in := range a.Letters {
		// Whose a letter is may only not be known yet, or no more: it stays there, told about once.
		if from, ok := letterFrom(in.Name); ok && drones[from] == nil {
			d, _ := e.drone(from)
			if d != nil && d.MachineID == l.id {
				continue // on record since a moment ago: the next exchange has it
			}
			if d == nil {
				l.held[in.Name] = true
				if _, err := e.takeIn("coord", strings.TrimSuffix(in.Name, from+".json")+"hc-hive.json", mail.Letter{TS: e.Now().Format(mail.TSLayout), From: "hc-hive", To: "coord", Kind: KindLink,
					Subject: "a letter from " + strconv.Quote(cut(from, 60)) + " waits on " + l.name(drones) + ": no such drone is on record here",
					Body:    "It is not delivered, and stays there in the outbox as " + strconv.Quote(cut(in.Name, 100)) + "."}.Encode()); err != nil {
					return err
				}
				continue
			}
		}
		from, letter, why := l.vet(in, drones)
		if why != "" {
			e.tellCoord("hc-hive", KindLink, "refused a letter from "+l.name(drones)+": "+why,
				"Only this front's drones on that machine may write from there. The letter is dropped; its file name was "+strconv.Quote(cut(in.Name, 100))+".")
			l.acked = append(l.acked, in.Name)
			continue
		}
		if _, asked := r.Reports[from]; !asked {
			continue // started after r was sent: its letter comes again, with its report
		}
		if err := e.receive(from, in.Name, letter); err != nil {
			return err
		}
		l.acked = append(l.acked, in.Name)
	}
	for _, p := range r.Pending {
		l.sent[p.Name] = !holds(a.Missing, p)
		if !holds(a.Read, p) {
			continue
		}
		if err := os.MkdirAll(e.Front.MailArchive, 0o777); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(e.Front.Mailbox(p.To), p.Name), filepath.Join(e.Front.MailArchive, p.Name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		delete(l.sent, p.Name)
	}
	return nil
}

// name is what the machine is called, for a letter.
func (l *link) name(drones map[string]*Session) string {
	for _, d := range drones {
		return d.Machine
	}
	return l.id
}

// vet reads a letter from the machine; why says what is wrong with one that is not its drones'.
func (l *link) vet(in linkLetter, drones map[string]*Session) (from string, out mail.Letter, why string) {
	from, ok := letterFrom(in.Name)
	if !ok {
		return "", out, "its name is no letter's"
	}
	if drones[from] == nil {
		return "", out, strconv.Quote(from) + " is no drone of this front there"
	}
	if len(in.Data) > linkItemLimit {
		return "", out, from + " sent more than " + strconv.Itoa(linkItemLimit) + " bytes"
	}
	v, err := pyjson.Decode(in.Data)
	if err != nil || v.Kind != pyjson.Object {
		return "", out, "one from " + from + " is unreadable"
	}
	if w := text(v, "from"); w != from {
		return "", out, from + " wrote as " + strconv.Quote(cut(w, 60))
	}
	return from, mail.Letter{TS: text(v, "ts"), From: from, To: text(v, "to"), Kind: text(v, "kind"), Subject: text(v, "subject"), Body: text(v, "body")}, ""
}

// receive delivers a letter drone from sent on another machine, by the rules of send. The file keeps
// its name, so the same letter again changes nothing.
func (e *Env) receive(from, name string, l mail.Letter) error {
	if l.Kind == "done" && l.To == "coord" {
		return e.receiveTurn(from, name, l)
	}
	to, err := e.targets(from, l.To)
	if err != nil {
		// As send would have told the drone, had it been here.
		_, err := e.takeIn(from, strings.TrimSuffix(name, from+".json")+"hc-hive.json", mail.Letter{TS: l.TS, From: "hc-hive", To: from, Kind: "msg",
			Subject: "not delivered: " + cut(l.Subject, 100), Body: err.Error()}.Encode())
		return err
	}
	for _, t := range to {
		out, file := l, name
		out.To = t.name
		f := *e
		f.Front = t.f
		if t.f.Name != e.Front.Name {
			out.From = e.Front.Label() + ":" + from
		}
		if l.To == "all" { // the mailboxes share one archive: a name each
			file = strings.TrimSuffix(name, ".json") + ":" + t.name + ".json"
		}
		fresh, err := f.takeIn(t.name, file, out.Encode())
		if err != nil {
			return err
		}
		if fresh && t.name == "coord" && t.f.Name == e.Front.Name {
			e.unheard(from, l.Subject)
		}
	}
	return nil
}

// turnRoom is where the letter of a turn's end waits for the plugins, which run only here.
func (e *Env) turnRoom() string { return filepath.Join(e.Front.Dir, "mail", ".turns") }

func (e *Env) receiveTurn(from, name string, l mail.Letter) error {
	// The report came ahead of the letter: name the copy here.
	lines := strings.Split(l.Body, "\n")
	for i, s := range lines {
		if strings.HasPrefix(s, "report: ") {
			lines[i] = "report: " + filepath.Join(e.Front.DroneDir(from), "report.md") + e.keepReport(from)
		}
	}
	l.Body = strings.Join(lines, "\n")
	if e.Plugins().Subscribed(hiveplugin.EventTurnEnded) {
		for _, p := range []string{e.turnRoom(), e.Front.Mailbox("coord"), e.Front.MailArchive} {
			if regularFile(filepath.Join(p, name)) {
				return nil
			}
		}
		if err := os.MkdirAll(e.turnRoom(), 0o777); err != nil {
			return err
		}
		if err := tmpfile.Write(filepath.Join(e.turnRoom(), name), ".tmp.", l.Encode(), 0o644); err != nil {
			return err
		}
		if e.followTurn(from, name) {
			return nil
		}
	}
	return e.deliverTurn(from, name, l)
}

// followTurn starts the plugins' handling of a turn's end, a process of its own.
func (e *Env) followTurn(from, name string) bool {
	return e.aside("remote-turn", from, name)
}

// aside runs a hook of the coordinator's as a process of its own, which outlives the ear.
func (e *Env) aside(args ...string) bool {
	cmd := exec.Command(e.Exe, append([]string{"hook"}, args...)...)
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "HIVE_DRONE=") }),
		RoleEnv+"="+RoleCoord, "HIVE_FRONT="+e.Front.Label())
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() != nil {
		return false
	}
	go cmd.Wait()
	return true
}

// remoteTurn is that process: the plugins get drone.turn_ended, then the letter goes to the
// coordinator with their notes.
func (e *Env) remoteTurn(from, name string) {
	l, ok := e.waitingTurn(name)
	if !ok || l.From != from {
		return
	}
	l.Subject = e.withPluginNotes(from, l.Subject)
	e.deliverTurn(from, name, l)
}

func (e *Env) waitingTurn(name string) (mail.Letter, bool) {
	v, err := mail.Read(filepath.Join(e.turnRoom(), filepath.Base(name)))
	if err != nil {
		return mail.Letter{}, false
	}
	return mail.Letter{TS: text(v, "ts"), From: text(v, "from"), To: "coord", Kind: "done", Subject: text(v, "subject"), Body: text(v, "body")}, true
}

func text(v *pyjson.Value, key string) string {
	if x, ok := v.Get(key); ok && x.Kind == pyjson.String {
		return x.Str
	}
	return ""
}

func (e *Env) deliverTurn(from, name string, l mail.Letter) error {
	fresh, err := e.takeIn("coord", name, l.Encode())
	if err != nil {
		return err
	}
	os.Remove(filepath.Join(e.turnRoom(), name))
	if fresh && !quietTurn(l.Subject) {
		e.unheard(from, l.Subject)
	}
	return nil
}

// overdueTurns delivers, without notes, the turn letters whose plugins never finished.
func (e *Env) overdueTurns() {
	for _, p := range mail.List(e.turnRoom()) {
		if fi, err := os.Stat(p); err == nil && e.Now().Sub(fi.ModTime()) > followUpLimit+30*time.Second {
			if l, ok := e.waitingTurn(filepath.Base(p)); ok {
				e.deliverTurn(l.From, filepath.Base(p), l)
			}
		}
	}
}

// exchangeOnce makes one exchange with a machine now, for a letter that should not wait for the ear.
func (e *Env) exchangeOnce(id string) error {
	l := e.newLink(id)
	r := l.request(0)
	a, err := l.call(context.Background(), r, linkOnceLimit, false)
	if err != nil {
		return err
	}
	return l.apply(r, a)
}

// carry takes the letters just put into the mailboxes of drones on another machine there. One that
// cannot go now goes with the ear's next exchange.
func (e *Env) carry(drones ...string) {
	done := map[string]bool{}
	for _, name := range drones {
		d, _ := e.drone(name)
		if !d.remote() || done[d.MachineID] {
			continue
		}
		done[d.MachineID] = true
		if err := e.exchangeOnce(d.MachineID); err != nil {
			fmt.Fprintf(e.Err, "hc-hive: machine %s: %v; the letter waits here and goes when it answers\n", d.Machine, err)
		}
	}
}

// watchMachines exchanges mail with every machine that has drones of the front, for as long as the
// coordinator's ear listens. busy is held while an answer is taken in.
func (e *Env) watchMachines(ctx context.Context, busy *sync.Mutex) {
	q := *e
	q.Out, q.Err = io.Discard, io.Discard
	q.overdueTurns()
	var mu sync.Mutex
	watched := map[string]bool{}
	for {
		mu.Lock()
		for _, name := range q.droneNames() {
			d, _ := q.drone(name)
			if !d.remote() || watched[d.MachineID] || len(q.activeOn(d.MachineID)) == 0 {
				continue
			}
			id := d.MachineID
			watched[id] = true
			go func() {
				q.watchMachine(ctx, id, busy)
				mu.Lock()
				delete(watched, id)
				mu.Unlock()
			}()
		}
		mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (e *Env) watchMachine(ctx context.Context, id string, busy *sync.Mutex) {
	l := e.newLink(id)
	for ctx.Err() == nil {
		active := e.activeOn(id)
		if len(active) == 0 {
			return
		}
		e.overdueTurns()
		r := l.request(linkWait)
		a, err := l.call(ctx, r, linkLimit, true)
		if err == errNews || ctx.Err() != nil {
			continue
		}
		busy.Lock()
		if ctx.Err() != nil {
			busy.Unlock()
			return
		}
		if err == nil {
			err = l.apply(r, a)
		}
		e.lineState(l, active, err)
		busy.Unlock()
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(linkRetry):
			}
		}
	}
}

// lineState tells the coordinator, once, about a machine whose exchanges fail for linkDownAfter,
// and once when it is back. The file holds since when, and whether that was told; its age is the last
// failure's: after a pause in which nobody listened, the time starts anew.
func (e *Env) lineState(l *link, active []string, failure error) {
	path := filepath.Join(e.Front.Dir, ".link-"+filepath.Base(l.id)+".down")
	since, told := e.Now(), false
	fi, err := os.Stat(path)
	if err == nil {
		s, t, _ := strings.Cut(strings.TrimSpace(string(mustRead(path))), " ")
		told = t == "told"
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && (told || e.Now().Sub(fi.ModTime()) < linkDownAfter) {
			since = time.Unix(n, 0)
		}
	}
	drones := e.dronesOn(l.id)
	name, who := l.name(drones), strings.Join(active, ", ")
	if failure == nil {
		if told {
			e.tellCoord("hc-hive", KindLink, name+" answers again: "+who, fmt.Sprintf("It did not since %s. Letters go both ways again; none was lost.", since.Format(mail.TimeLayout)))
		}
		if err == nil {
			os.Remove(path)
		}
		return
	}
	if gone := errors.Is(failure, errMachineGone); !told && (gone || e.Now().Sub(since) >= linkDownAfter) {
		what := "does not answer"
		if gone {
			what = "is gone from hc"
		}
		told = e.tellCoord("hc-hive", KindLink, fmt.Sprintf("machine %s %s: %s; %d letter(s) to them not known to be read", name, what, who, len(l.pending(active))),
			fmt.Sprintf("Exchanges of mail fail since %s: %v. The drones there may well go on working; their letters wait there, those it has not got wait here, and all go when it answers. Its line: hc machine ls", since.Format(mail.TimeLayout), failure))
	}
	state := strconv.FormatInt(since.Unix(), 10)
	if told {
		state += " told"
	}
	tmpfile.Write(path, ".link.", []byte(state+"\n"), 0o644)
}

// lastMail takes everything a drone that ended on another machine still left there; false when that
// did not work out, so that nothing can be said about the drone yet: once its end is on record nobody
// asks the machine for its mail.
func (e *Env) lastMail(d *Session) bool {
	if !d.remote() {
		return true
	}
	l := e.newLink(d.MachineID)
	for range 20 { // an answer carries a batch; the next request confirms it
		r := l.request(0)
		a, err := l.call(context.Background(), r, linkOnceLimit, false)
		if err != nil || l.apply(r, a) != nil {
			return false
		}
		if len(a.Letters)+len(a.Reports) == 0 {
			return true
		}
	}
	return false
}

// tellCoord writes a letter to the front's coordinator and reports whether it is there, in an outpost
// whether it is on its way.
func (e *Env) tellCoord(from, kind, subject, body string) bool {
	if e.inOutpost() {
		return e.post(from, "coord", kind, subject, body) == nil
	}
	_, err := mail.Put(e.Front.Mailbox("coord"), mail.Letter{From: from, To: "coord", Kind: kind, Subject: subject, Body: body})
	return err == nil
}

// stamp is the stamp of the last report taken from a drone on another machine.
func (e *Env) stamp(name string) string {
	return strings.TrimSpace(string(mustRead(e.stampPath(name))))
}

// unreachable reports whether nobody can tell how drone s is: its machine does not answer.
func unreachable(s *Session, ms []core.Machine) bool {
	return s.remote() && !slices.ContainsFunc(ms, func(m core.Machine) bool { return m.ID == s.MachineID && m.Connected() })
}
