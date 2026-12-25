package mail

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// RenderInbox prints the letters at paths as the inbox lists them:
//
//	── <ts, in local time>  from: <from>  [<label>]
//	   <subject>
//	   | <body line>
//
// A letter that is gone is skipped. One that cannot be read is named with the path it will have
// after this read: archive/<name> when archive is set (the inbox consumes it), else its own path.
//
// shown are the letters written out whole, in order; the inbox consumes only those. A failed write
// stops the listing and is returned: a letter nobody saw stays in the mailbox.
func RenderInbox(w io.Writer, paths []string, archive string) (shown []string, err error) {
	for _, p := range paths {
		e, rerr := Read(p)
		if errors.Is(rerr, fs.ErrNotExist) {
			continue
		}
		var b strings.Builder
		if rerr != nil {
			where := p
			if archive != "" {
				where = filepath.Join(archive, filepath.Base(p))
			}
			fmt.Fprintf(&b, "── ?  unreadable letter: %s — not a letter hc-hive can read; look at the file itself: %s\n", filepath.Base(p), where)
		} else {
			get := func(name, def string) string {
				if v, ok := e.Get(name); ok {
					return v.PyStr()
				}
				return def
			}
			ts := get("ts", "?")
			if t, err := time.Parse(TSLayout, ts); err == nil {
				ts = t.Local().Format(TimeLayout)
			}
			fmt.Fprintf(&b, "── %s  from: %s  [%s]\n", ts, get("from", "?"), KindLabel(e.Get("kind")))
			fmt.Fprintf(&b, "   %s\n", get("subject", ""))
			body := ""
			if v, ok := e.Get("body"); ok && v.Truthy() {
				body = v.PyStr()
			}
			if bd := pytext.Strip(body); bd != "" {
				for _, line := range pytext.SplitLines(bd) {
					fmt.Fprintf(&b, "   | %s\n", line)
				}
			}
		}
		if _, err := io.WriteString(w, b.String()); err != nil {
			return shown, err
		}
		shown = append(shown, p)
	}
	return shown, nil
}
