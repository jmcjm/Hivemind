package hive

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/mail"
)

// me is who runs the command: the drone of HIVE_DRONE, else the coordinator.
func (e *Env) me() string {
	if d := e.Getenv("HIVE_DRONE"); d != "" {
		return d
	}
	return "coord"
}

// Send writes a letter to coord, a drone, or all (every drone but the sender, and coord unless
// the sender is coord). There is no wake-up to deliver: the recipient's ear hears the letter.
func (e *Env) Send(to, subject, body, kind string) error {
	from := e.me()
	if kind == "" {
		kind = "msg"
	}
	var targets []string
	switch {
	case to == "all":
		for _, n := range e.droneNames() {
			if n != from {
				targets = append(targets, n)
			}
		}
		if from != "coord" {
			targets = append(targets, "coord")
		}
	case to == "coord":
		targets = []string{"coord"}
	case drone.ValidName(to) && !drone.Reserved(to):
		if d, err := e.drone(to); err != nil || d == nil {
			return Die("send: no drone %s", to)
		}
		targets = []string{to}
	default:
		return Die("send: invalid recipient %q (coord, a drone name or all)", to)
	}
	failed := false
	for _, t := range targets {
		if _, err := mail.Put(e.Front.Mailbox(t), mail.Letter{From: from, To: t, Kind: kind, Subject: subject, Body: body}); err != nil {
			fmt.Fprintf(e.Err, "send: %s -> %s failed: %v\n", from, t, err)
			failed = true
			continue
		}
		fmt.Fprintf(e.Out, "send: %s -> %s: %s\n", from, t, subject)
	}
	if failed {
		return &ExitError{Code: 1}
	}
	return nil
}

// Inbox lists the caller's letters and moves the ones shown to mail/.archive.
func (e *Env) Inbox() error {
	who := e.me()
	box := e.Front.Mailbox(who)
	os.MkdirAll(box, 0o777)
	letters, err := mail.ListErr(box)
	if err != nil {
		return Die("inbox (%s): cannot read the mailbox: %v", who, err)
	}
	if len(letters) == 0 {
		fmt.Fprintf(e.Out, "inbox (%s): empty\n", who)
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
