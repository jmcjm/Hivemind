package hive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// me is who runs the command: the drone of HIVE_DRONE, else the coordinator.
func (e *Env) me() string {
	if d := e.Getenv("HIVE_DRONE"); d != "" {
		return d
	}
	return "coord"
}

// Send writes a letter to coord, a drone, or all (every drone of the front but the sender, and
// coord unless the sender is coord), or across fronts to <front>:coord or <front>:<drone>; a bare
// drone name that lives in another front reaches it there. A letter to another front carries its
// sender as <front>:<name>, the address a reply goes to. There is no wake-up to deliver: the
// recipient's ear hears the letter.
func (e *Env) Send(to, subject, body, kind string) error {
	return e.send(e.me(), to, subject, body, kind)
}

func (e *Env) send(from, to, subject, body, kind string) error {
	if kind == "" {
		kind = "msg"
	}
	if e.inOutpost() {
		if err := e.post(from, to, kind, subject, body); err != nil {
			return Die("send: %s -> %s failed: %v", from, to, err)
		}
		fmt.Fprintf(e.Out, "send: %s -> %s: %s (by way of the coordinator's machine)\n", from, to, subject)
		return nil
	}
	targets, err := e.targets(from, to)
	if err != nil {
		return err
	}
	failed := false
	for _, t := range targets {
		sender, shown := from, t.name
		if t.f.Name != e.Front.Name {
			sender, shown = e.Front.Label()+":"+from, t.f.Label()+":"+t.name
		}
		l := mail.Letter{From: sender, To: t.name, Kind: kind, Subject: subject, Body: body}
		there := *e
		there.Front = t.f
		d, _ := there.drone(t.name)
		err := error(nil)
		if n := len(l.Encode()); d.remote() && n > linkItemLimit {
			err = fmt.Errorf("the letter is %d bytes; one to another machine takes up to %d", n, linkItemLimit)
		} else {
			_, err = mail.Put(t.f.Mailbox(t.name), l)
		}
		if err != nil {
			fmt.Fprintf(e.Err, "send: %s -> %s failed: %v\n", from, shown, err)
			failed = true
			continue
		}
		fmt.Fprintf(e.Out, "send: %s -> %s: %s\n", from, shown, subject)
		if t.name == "coord" && t.f.Name == e.Front.Name {
			e.unheard(from, subject)
		}
		if d.remote() && to != "all" {
			there.carry(t.name)
		}
	}
	if to == "all" {
		e.carry(e.droneNames()...)
	}
	if failed {
		return &ExitError{Code: 1}
	}
	return nil
}

// target is a mailbox a letter goes to.
type target struct {
	f    paths.Front
	name string
}

// targets are the mailboxes the address to stands for, in a letter from from.
func (e *Env) targets(from, to string) ([]target, error) {
	var targets []target
	a := mail.ParseAddress(to)
	switch {
	case to == "all":
		for _, n := range e.droneNames() {
			if n != from {
				targets = append(targets, target{e.Front, n})
			}
		}
		if from != "coord" {
			targets = append(targets, target{e.Front, "coord"})
		}
	case a.Explicit:
		fn := paths.Normalize(a.Front)
		f := e.Machine.Front(fn)
		switch {
		case a.Name == "all":
			return nil, Die("send: a broadcast stays within its front — not sent to %s", to)
		case fn != "" && (!paths.ValidFront(fn) || !isDir(f.Dir)):
			return nil, Die("send: unknown front '%s' — not sent to %s", a.Front, to)
		case a.Name == "coord":
		case !mail.ValidMailbox(a.Name) || reservedName(a.Name):
			return nil, Die("send: invalid recipient %q (coord, a drone name, all, <front>:coord or <front>:<drone>)", to)
		default:
			if _, err := os.Stat(filepath.Join(f.DroneDir(a.Name), "meta.json")); err != nil {
				return nil, Die("send: front %s has no drone %s — not sent", f.Label(), a.Name)
			}
		}
		targets = []target{{f, a.Name}}
	case to == "coord":
		targets = []target{{e.Front, "coord"}}
	case !reservedName(to):
		f, ok := e.droneFront(to)
		if !ok {
			if f, to, ok = e.formerly(to); ok {
				fmt.Fprintf(e.Out, "send: that drone is called %s now\n", to)
			}
		}
		if !ok {
			return nil, Die("send: no drone %s", a.Name)
		}
		targets = []target{{f, to}}
	default:
		return nil, Die("send: invalid recipient %q (coord, a drone name, all, <front>:coord or <front>:<drone>)", to)
	}
	return targets, nil
}

// Inbox lists the caller's letters and moves the ones shown to mail/.archive. With from, only
// that sender's letters are shown, and the others stay for a later inbox; with wait, it waits
// that long for one to come, and exits 1 when none did.
func (e *Env) Inbox(from string, wait time.Duration) error {
	who := e.me()
	box := e.Front.Mailbox(who)
	os.MkdirAll(box, 0o777)
	until := e.Now().Add(wait)
	var letters []string
	for {
		all, err := mail.ListErr(box)
		if err != nil {
			return Die("inbox (%s): cannot read the mailbox: %v", who, err)
		}
		letters = letters[:0]
		for _, p := range all {
			if from == "" || senderOf(p) == from {
				letters = append(letters, p)
			}
		}
		if len(letters) > 0 || !e.Now().Before(until) {
			break
		}
		time.Sleep(time.Second)
	}
	if len(letters) == 0 {
		what := "empty"
		if from != "" {
			what = "nothing from " + from
		}
		if wait > 0 {
			fmt.Fprintf(e.Out, "inbox (%s): %s after waiting %s\n", who, what, wait)
			return &ExitError{Code: 1}
		}
		fmt.Fprintf(e.Out, "inbox (%s): %s\n", who, what)
		return nil
	}
	arch := e.Front.MailArchive
	shown, werr := mail.RenderInbox(e.Out, letters, arch)
	if len(shown) > 0 {
		if err := os.MkdirAll(arch, 0o777); err != nil {
			return Die("inbox (%s): cannot create %s: %v — the letters stay in the mailbox", who, arch, err)
		}
	}
	var failed []string
	for _, p := range shown {
		if err := os.Rename(p, filepath.Join(arch, filepath.Base(p))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			failed = append(failed, filepath.Base(p))
		}
	}
	switch {
	case werr != nil:
		return Die("inbox (%s): cannot write the listing: %v", who, werr)
	case len(failed) > 0:
		return Die("inbox (%s): could not archive %s — it will be listed again", who, strings.Join(failed, " "))
	}
	return nil
}

// senderOf is a letter's from, "" when it cannot be read.
func senderOf(p string) string {
	l, err := mail.Read(p)
	if err != nil {
		return ""
	}
	return mail.Flat(l.Get("from"))
}
