package peers

import (
	"bufio"
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// Store is the plugin's state under $HIVE_DIR/peers (mode 700: it holds letter text):
//
//	outbox/<id>.json   letters not delivered yet, retried by the sync job
//	failed/<id>.json   letters given up on or refused
//	seen/<id>          envelope ids received, pruned after 30 days
//	log.jsonl          the history: sent, received, acked, read, refused, …
//	github/<peer>.json the github poll's watermark and thread → issue map
type Store struct{ Dir string }

// NewStore is the store of HIVE_DIR hiveDir.
func NewStore(hiveDir string) Store { return Store{Dir: filepath.Join(hiveDir, "peers")} }

func (s Store) path(p ...string) string { return filepath.Join(append([]string{s.Dir}, p...)...) }

func (s Store) mkdir(sub string) error { return os.MkdirAll(s.path(sub), 0o700) }

// Log events.
const (
	EvSent      = "sent"      // a transport took the letter
	EvQueued    = "queued"    // no transport took it yet; it waits in the outbox
	EvAcked     = "acked"     // the peer's hive delivered it to a mailbox
	EvRead      = "read"      // the peer's coordinator read it
	EvReceived  = "received"  // a letter from a peer was delivered here
	EvDuplicate = "duplicate" // a letter received a second time, dropped
	EvRefused   = "refused"   // the ACL or a check refused a letter
	EvFailed    = "failed"    // a letter given up on
)

// Entry is one line of log.jsonl.
type Entry struct {
	TS        string `json:"ts"`
	Event     string `json:"event"`
	Dir       string `json:"dir"` // out or in
	Peer      string `json:"peer"`
	ID        string `json:"id"`
	Thread    string `json:"thread,omitempty"`
	InReplyTo string `json:"in_reply_to,omitempty"`
	Kind      string `json:"kind,omitempty"`
	From      Party  `json:"from,omitzero"`
	To        Party  `json:"to,omitzero"`
	Subject   string `json:"subject,omitempty"`
	Via       string `json:"via,omitempty"`
	Trust     string `json:"trust,omitempty"`
	Note      string `json:"note,omitempty"`
}

// EntryOf is the log entry of event ev about envelope e.
func EntryOf(ev, dir, peer string, e Envelope) Entry {
	return Entry{Event: ev, Dir: dir, Peer: peer, ID: e.ID, Thread: e.Thread, InReplyTo: e.InReplyTo, Kind: e.Kind,
		From: e.From, To: e.To, Subject: e.Subject}
}

// Append adds entries to the log, under its lock.
func (s Store) Append(es ...Entry) error {
	if err := s.mkdir(""); err != nil {
		return err
	}
	unlock, err := lock.Flock(s.path(".log-lock"), 10*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	f, err := os.OpenFile(s.path("log.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, e := range es {
		if e.TS == "" {
			e.TS = time.Now().Format(time.RFC3339)
		}
		b, err := json.Marshal(e, jsontext.EscapeForHTML(false))
		if err != nil {
			continue
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	_, werr := f.Write(buf.Bytes())
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// Log reads every entry of the log; a broken line is skipped.
func (s Store) Log() []Entry {
	f, err := os.Open(s.path("log.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []Entry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var e Entry
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// Find is the latest log entry about envelope id with one of the events.
func (s Store) Find(id string, events ...string) (Entry, bool) {
	log := s.Log()
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].ID != id {
			continue
		}
		for _, ev := range events {
			if log[i].Event == ev {
				return log[i], true
			}
		}
	}
	return Entry{}, false
}

// Item is a letter in the outbox.
type Item struct {
	Env       Envelope `json:"envelope"`
	Peer      string   `json:"peer"`
	Via       string   `json:"via,omitempty"` // the transport the sender insisted on
	Attempts  int      `json:"attempts"`
	FirstAt   int64    `json:"first_at"`
	NextAt    int64    `json:"next_at"`
	LastError string   `json:"last_error,omitempty"`
}

// Put writes an outbox (or failed/) item.
func (s Store) Put(sub string, it Item) error {
	if err := s.mkdir(sub); err != nil {
		return err
	}
	b, err := json.Marshal(it, jsontext.Multiline(true), jsontext.WithIndent(" "), jsontext.EscapeForHTML(false))
	if err != nil {
		return err
	}
	return tmpfile.Write(s.path(sub, it.Env.ID+".json"), ".tmp.", b, 0o600)
}

// Remove takes an item out of the outbox.
func (s Store) Remove(sub, id string) { os.Remove(s.path(sub, id+".json")) }

// Items are the items of sub (outbox or failed), oldest first.
func (s Store) Items(sub string) []Item {
	entries, err := os.ReadDir(s.path(sub))
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var out []Item
	for _, n := range names {
		b, err := os.ReadFile(s.path(sub, n))
		if err != nil {
			continue
		}
		var it Item
		if json.Unmarshal(b, &it) == nil && ValidID(it.Env.ID) {
			out = append(out, it)
		}
	}
	return out
}

// ErrSeen: the envelope id was received before.
var ErrSeen = errors.New("seen before")

// MarkSeen records a received envelope id; ErrSeen when it was already there. Creating the file
// is the claim, so two deliveries of one letter at once cannot both get through.
func (s Store) MarkSeen(id string) error {
	if err := s.mkdir("seen"); err != nil {
		return err
	}
	f, err := os.OpenFile(s.path("seen", id), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return ErrSeen
	}
	if err != nil {
		return err
	}
	return f.Close()
}

// Unsee forgets a received id again: its letter could not be delivered after all.
func (s Store) Unsee(id string) { os.Remove(s.path("seen", id)) }

// PruneSeen removes seen ids older than age and returns how many went.
func (s Store) PruneSeen(age time.Duration, now time.Time) int {
	entries, err := os.ReadDir(s.path("seen"))
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		fi, err := e.Info()
		if err == nil && now.Sub(fi.ModTime()) > age && os.Remove(s.path("seen", e.Name())) == nil {
			n++
		}
	}
	return n
}

// GithubState is what the poll of one peer's github transport keeps.
type GithubState struct {
	// Watermark is the created_at of the newest post handled; Keys are the posts handled that
	// were created in that same second.
	Watermark string   `json:"watermark"`
	Keys      []string `json:"keys"`
	// Threads map a thread to its issue number; Titles an issue number to its title.
	Threads map[string]int    `json:"threads"`
	Titles  map[string]string `json:"titles"`
	// FailingSince is when the poll started failing (unix), FailNotice when it last said so.
	FailingSince int64 `json:"failing_since,omitempty"`
	FailNotice   int64 `json:"fail_notice,omitempty"`
}

// Github reads the github state of peer; ok is false before the first poll.
func (s Store) Github(peer string) (GithubState, bool) {
	st := GithubState{Threads: map[string]int{}, Titles: map[string]string{}}
	b, err := os.ReadFile(s.path("github", peer+".json"))
	if err != nil {
		return st, false
	}
	if json.Unmarshal(b, &st) != nil {
		return GithubState{Threads: map[string]int{}, Titles: map[string]string{}}, false
	}
	if st.Threads == nil {
		st.Threads = map[string]int{}
	}
	if st.Titles == nil {
		st.Titles = map[string]string{}
	}
	return st, true
}

// SaveGithub writes the github state of peer.
func (s Store) SaveGithub(peer string, st GithubState) error {
	if err := s.mkdir("github"); err != nil {
		return err
	}
	b, err := json.Marshal(st, jsontext.Multiline(true), jsontext.WithIndent(" "), jsontext.EscapeForHTML(false))
	if err != nil {
		return err
	}
	return tmpfile.Write(s.path("github", peer+".json"), ".tmp.", b, 0o600)
}

// UpdateGithub reads, changes and writes peer's github state under its lock: a send that opens
// an issue and a poll that maps one never lose each other's threads.
func (s Store) UpdateGithub(peer string, fn func(st *GithubState, fresh bool) error) error {
	if err := s.mkdir("github"); err != nil {
		return err
	}
	unlock, err := lock.Flock(s.path("github", "."+peer+".lock"), 30*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	st, ok := s.Github(peer)
	if err := fn(&st, !ok); err != nil {
		return err
	}
	return s.SaveGithub(peer, st)
}
