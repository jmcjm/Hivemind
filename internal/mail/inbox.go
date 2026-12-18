package mail

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// RenderInbox prints the letters at paths as the inbox lists them:
//
//	── <ts>  from: <from>  [<label>]
//	   <subject>
//	   | <body line>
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
		fmt.Fprintf(w, "── %s  from: %s  [%s]\n", get("ts", "?"), get("from", "?"), KindLabel(e.Get("kind")))
		fmt.Fprintf(w, "   %s\n", get("subject", ""))
		body := ""
		if v, ok := e.Get("body"); ok && v.Truthy() {
			body = v.PyStr()
		}
		if b := pytext.Strip(body); b != "" {
			for _, line := range pytext.SplitLines(b) {
				fmt.Fprintf(w, "   | %s\n", line)
			}
		}
	}
}
