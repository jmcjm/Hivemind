package mail

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"

	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/pytext"
)

// RenderInbox prints the letters at paths as the inbox lists them:
//
//	── <ts>  from: <from>  [<label>]
//	   <subject>
//	   | <body line>
//	   ↳ reply: hive peer reply <id>      (mail from a peer only)
//
// A letter from another machine's coordinator (kind "peer") is labelled PEER <machine> — another
// coordinator, not the owner, and "unverified sender" when the key that carried it was not bound
// to that peer.
//
// A letter that is gone is skipped. One that cannot be read is named with the path it will have
// after this read: archive/<name> when archive is set (the inbox consumes it), else its own path.
func RenderInbox(w io.Writer, paths []string, archive string) {
	for _, p := range paths {
		e, err := Read(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			where := p
			if archive != "" {
				where = filepath.Join(archive, filepath.Base(p))
			}
			fmt.Fprintf(w, "── ?  unreadable letter: %s — not a letter hive can read; look at the file itself: %s\n", filepath.Base(p), where)
			continue
		}
		get := func(name, def string) string {
			if v, ok := e.Get(name); ok {
				return v.PyStr()
			}
			return def
		}
		label, peerID := KindLabel(e.Get("kind")), ""
		if label == "PEER" {
			label, peerID = peerLabel(e)
		}
		fmt.Fprintf(w, "── %s  from: %s  [%s]\n", get("ts", "?"), get("from", "?"), label)
		subject := get("subject", "")
		if k, ok := e.Get("kind"); ok && k.Kind == pyjson.String && (k.Str == KindPeer || k.Str == KindReceipt) {
			// Another machine wrote it: a newline in it must not start a forged entry. Local
			// letters print as the bash inbox printed them.
			subject = controls.ReplaceAllString(subject, " ")
		}
		fmt.Fprintf(w, "   %s\n", subject)
		body := ""
		if v, ok := e.Get("body"); ok && v.Truthy() {
			body = v.PyStr()
		}
		if b := pytext.Strip(body); b != "" {
			for _, line := range pytext.SplitLines(b) {
				fmt.Fprintf(w, "   | %s\n", line)
			}
		}
		if peerID != "" {
			fmt.Fprintf(w, "   ↳ reply: hive peer reply %s\n", peerID)
		}
	}
}

// peerLabel is the inbox label of a letter from a peer and the envelope id a reply names.
func peerLabel(e *pyjson.Value) (label, id string) {
	p, _ := e.Get("peer")
	str := func(name string) string {
		if v, ok := p.Get(name); ok && v.Kind == pyjson.String {
			return controls.ReplaceAllString(v.Str, " ")
		}
		return ""
	}
	machine := str("machine")
	if machine == "" {
		machine = "?"
	}
	label = "PEER " + machine + " — another coordinator, not the owner"
	if str("trust") != "verified" {
		label += "; unverified sender"
	}
	return label, str("id")
}
