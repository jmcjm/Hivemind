// Package mail is the swarm's mail: letters in mailbox directories, how a letter is classified
// for the coordinator's watcher, the inbox listing, addresses across fronts, and delivery with
// its wake-ups.
//
// A mailbox is a directory, F/mail/<who>/, holding one file per letter:
// <unix-ns>-<from>.json, a JSON object {"ts","from","to","kind","subject","body"} written the way
// Python's json.dump(indent=1, ensure_ascii=False) wrote it, to a .tmp.XXXXXX file in the same
// directory and then renamed. Readers take what the bash hive took: any JSON object, with any
// member missing or of another type; anything else is an unreadable letter, shown, never skipped.
package mail

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// Letter is one letter as it is written.
type Letter struct {
	TS      string // TSLayout; without the offset in a letter from before it
	From    string
	To      string
	Kind    string // msg, done, decision, sweep, …
	Subject string
	Body    string
	// Extra members follow body in the file, in this order: the peers plugin's "peer" object
	// and "receipt". Readers that do not know a member ignore it.
	Extra []pyjson.Member
}

// TSLayout is the layout of a letter's ts: the writer's time and its offset, for a reader on a machine
// in another zone. TimeLayout is a time as people read it, in their own zone.
const (
	TSLayout   = TimeLayout + "-07:00"
	TimeLayout = "2006-01-02 15:04:05"
)

// Encode returns the letter's file content: json.dump(indent=1, ensure_ascii=False), no
// trailing newline.
func (l Letter) Encode() []byte {
	o := pyjson.NewObject()
	for _, m := range [][2]string{{"ts", l.TS}, {"from", l.From}, {"to", l.To}, {"kind", l.Kind}, {"subject", l.Subject}, {"body", l.Body}} {
		o.Set(m[0], pyjson.NewString(m[1]))
	}
	for _, m := range l.Extra {
		if m.Value != nil {
			o.Set(m.Name, m.Value)
		}
	}
	return pyjson.Python(o, 1, false)
}

// ErrNotUTF8 refuses a letter whose text is not UTF-8: Python could not write it either.
var ErrNotUTF8 = errors.New("the letter is not valid UTF-8")

// Put writes l into the mailbox directory box (created when missing) and returns the letter's
// path. TS is filled in from the clock when empty. The file is written to box/.tmp.XXXXXX and
// published as <unix-ns>-<from>.json, so a reader never sees half a letter.
func Put(box string, l Letter) (string, error) {
	for _, s := range []string{l.From, l.To, l.Kind, l.Subject, l.Body} {
		if !utf8.ValidString(s) {
			return "", ErrNotUTF8
		}
	}
	if l.TS == "" {
		l.TS = time.Now().Format(TSLayout)
	}
	if err := os.MkdirAll(box, 0o777); err != nil {
		return "", err
	}
	f, err := tmpfile.Create(box, ".tmp.")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_, werr := f.Write(l.Encode())
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(tmp)
		return "", werr
	}
	// Published with link(2), which never replaces: a letter that took the same name in the same
	// nanosecond stays, and this one takes the next.
	for {
		dst := filepath.Join(box, fmt.Sprintf("%d-%s.json", time.Now().UnixNano(), fileFrom(l.From)))
		err := os.Link(tmp, dst)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			// A file system without hard links: rename, as the bash hive did.
			err = os.Rename(tmp, dst)
		}
		os.Remove(tmp)
		if err != nil {
			return "", err
		}
		return dst, nil
	}
}

// fileFrom is the sender as its letter's file name carries it: one path component. A slash (no
// address holds one, but HIVE_DRONE is whatever the caller set) or a NUL becomes "_", so the
// name stays in the mailbox; the letter itself keeps the sender as written.
func fileFrom(from string) string {
	return strings.NewReplacer("/", "_", "\x00", "_").Replace(from)
}

// ErrUnreadable is a file in a mailbox that is not a letter: not UTF-8, not JSON, or JSON but not
// an object.
var ErrUnreadable = errors.New("unreadable letter")

// Read parses the letter at path. A letter that is gone returns an error satisfying
// errors.Is(err, fs.ErrNotExist); one that cannot be read as a letter, ErrUnreadable.
func Read(path string) (*pyjson.Value, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	v, err := pyjson.Decode(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	if v.Kind != pyjson.Object {
		return nil, fmt.Errorf("%w: not a JSON object", ErrUnreadable)
	}
	return v, nil
}

// List returns the letters of a mailbox directory, oldest first: every entry whose name ends in
// .json, sorted by name. A missing or unreadable mailbox has none.
func List(box string) []string {
	out, _ := ListErr(box)
	return out
}

// ListErr is List that tells an unreadable mailbox from an empty one: a missing mailbox has no
// letters and no error, any other failure to read the directory is returned.
func ListErr(box string) ([]string, error) {
	entries, err := os.ReadDir(box)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			out = append(out, filepath.Join(box, e.Name()))
		}
	}
	sort.Strings(out)
	return out, nil
}
