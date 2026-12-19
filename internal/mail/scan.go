package mail

import (
	"errors"
	"io/fs"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/pytext"
)

// KindLabel is how a letter's kind is shown in the watcher line and the inbox: DECISION,
// finished, PEER (mail from another machine's coordinator), receipt, or message for any other
// kind (a kind that is not a string included).
func KindLabel(kind *pyjson.Value, ok bool) string {
	if ok && kind.Kind == pyjson.String {
		switch kind.Str {
		case "decision":
			return "DECISION"
		case "done":
			return "finished"
		case KindPeer:
			return "PEER"
		case KindReceipt:
			return "receipt"
		}
	}
	return "message"
}

// Kinds of the letters the peers plugin delivers: mail from another machine's coordinator, and
// the quiet acknowledgement that a peer read a letter.
const (
	KindPeer    = "peer"
	KindReceipt = "receipt"
)

// Entry is one letter as the watcher sees it.
type Entry struct {
	Path string
	// Loud letters wake the coordinator. Quiet ones wait in the mailbox for the next inbox.
	Loud bool
	// Item is "<from> [<label>] <subject>" with control characters flattened, never the body.
	Item string
}

var controls = regexp.MustCompile(`[\x00-\x1f\x7f]+`)

// Flat is the text of a member for a one-line notice: Python's str() of the value, empty for a
// missing or falsy one, every run of control characters made one space, stripped.
func Flat(v *pyjson.Value, ok bool) string {
	s := ""
	if ok && v.Truthy() {
		s = v.PyStr()
	}
	return pytext.Strip(controls.ReplaceAllString(s, " "))
}

// Classify reads the letters at paths in order. A letter that is gone is skipped. One that cannot
// be read is loud, so the watcher, the backstop, the sweep and the reminder never all miss it.
// Quiet is a turn a drone ended without a report: kind "done" and a subject holding
// "(report: no report" as a whole word, and a receipt (kind "receipt"). With every set (HIVE_WATCH_ALL=1) all letters are loud.
func Classify(paths []string, every bool) []Entry {
	var out []Entry
	for _, p := range paths {
		e, err := Read(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			out = append(out, Entry{Path: p, Loud: true, Item: "? [message] (unreadable letter: " + filepath.Base(p) + ")"})
			continue
		}
		subject := Flat(e.Get("subject"))
		kind, kok := e.Get("kind")
		quiet := !every && kok && kind.Kind == pyjson.String &&
			(kind.Str == "done" && noReport(subject) || kind.Str == KindReceipt)
		from := Flat(e.Get("from"))
		if from == "" {
			from = "?"
		}
		out = append(out, Entry{Path: p, Loud: !quiet, Item: from + " [" + KindLabel(kind, kok) + "] " + subject})
	}
	return out
}

// noReport is re.search(r'\(report: no report\b', subject).
func noReport(subject string) bool {
	const needle = "(report: no report"
	for i := 0; ; {
		j := strings.Index(subject[i:], needle)
		if j < 0 {
			return false
		}
		end := i + j + len(needle)
		r, _ := utf8.DecodeRuneInString(subject[end:])
		if end == len(subject) || !pytext.IsWord(r) {
			return true
		}
		i = i + j + 1
	}
}

// Loud returns the loud letters of a mailbox directory, oldest first.
func Loud(box string, every bool) []string {
	var out []string
	for _, e := range Classify(List(box), every) {
		if e.Loud {
			out = append(out, e.Path)
		}
	}
	return out
}
