package slack

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// The two read tools of the Slack MCP server.
const (
	toolChannel = "slack_read_channel"
	toolThread  = "slack_read_thread"
)

// Keys of the reads. A conversation's key is its channel id; a thread the coordinator watches is
// THREAD-<channel>-<thread ts> (a line of slack-watch-last.txt); a thread found in a watched
// conversation is AUTO-<channel>-<thread ts> (state in slack-watch/threads.txt).
const (
	threadPrefix = "THREAD-"
	autoPrefix   = "AUTO-"
)

// task is one read.
type task struct {
	Key       string
	Who       string // the conversation's name; "thread" for a THREAD- line
	Tool      string
	Channel   string
	Limit     int    // read_channel: at most this many top-level messages
	Oldest    string // read_channel: read from here ("" without)
	MessageTS string // read_thread: the thread
}

// conv is what the thread check found in one conversation.
type conv struct {
	Who      string   `json:"who"`
	Due      []string `json:"due"`      // the AUTO- keys read in this run
	Deferred int      `json:"deferred"` // due threads left for the next run (threadsMax)
}

// plan is what one reader reads and what its answer is judged by.
type plan struct {
	Model  string
	Self   string
	Tasks  []task
	Last   map[string]string // key → marker; a read lists only what is newer
	Reset  map[string]bool   // keys whose marker was in the future: read from the start
	Now    float64           // when the run began
	Fronts map[string]string // named front → description
	TFront map[string]string // THREAD- key → front
	DFront map[string]string // channel → front of its dm line
	// The thread state, threads.txt.
	Checked map[string]string // channel → when its threads were last checked
	Seen    map[string]string // <channel>-<thread ts> → how far that thread was read
	Manual  []string          // <channel>-<thread ts> of every THREAD- line
	// The thread plan only.
	Conv      map[string]*conv
	ConvOrder []string
	ReadFrom  string
}

func (p *plan) task(key string) (task, bool) {
	var out task
	ok := false
	for _, t := range p.Tasks {
		if t.Key == key {
			out, ok = t, true // the last of a key, as a dict built from the list keeps it
		}
	}
	return out, ok
}

func (p *plan) hasTask(key string) bool { _, ok := p.task(key); return ok }

// errPlan is a marks or thread-state file the watch cannot make sense of.
var errPlan = errors.New("unreadable")

// buildPlan makes the conversations' plan from the conf, the markers and the thread state. A
// marker more than tsAhead in the future is not a marker (a reader once miscopied a ts by a digit):
// it is dropped, logged, and that key is read from the start once. A THREAD- line may carry a third
// field, the front waiting on it; without one it inherits its conversation's dm-line front, else
// the default front.
func buildPlan(s *Settings, fronts map[string]string, marksPath, threadsPath string, now float64, logf func(string, ...any)) (*plan, error) {
	p := &plan{Model: s.Model, Self: s.Self, Now: now, Fronts: fronts, DFront: s.DFront,
		Last: map[string]string{}, Reset: map[string]bool{}, TFront: map[string]string{},
		Checked: map[string]string{}, Seen: map[string]string{}}
	var threads []string
	if b, err := os.ReadFile(marksPath); err == nil {
		for _, line := range pytext.SplitLines(string(b)) {
			w := pytext.Fields(line)
			if len(w) != 2 && len(w) != 3 {
				continue
			}
			if strings.HasPrefix(w[0], threadPrefix) {
				parts := strings.SplitN(w[0], "-", 3)
				if len(parts) < 3 {
					return nil, fmt.Errorf("%w: %s in %s", errPlan, w[0], marksPath)
				}
				threads = append(threads, w[0])
				_, named := fronts[safeIndex(w, 2)]
				if len(w) == 3 && (named || w[2] == "default") {
					p.TFront[w[0]] = w[2]
				} else if f, ok := s.DFront[parts[1]]; ok {
					p.TFront[w[0]] = f
				} else {
					p.TFront[w[0]] = "default"
				}
			}
			if fts(w[1]) > now+tsAhead {
				logf("marker of %s is in the future (%s) — ignored, read from the start", w[0], w[1])
				p.Reset[w[0]] = true
			} else {
				p.Last[w[0]] = w[1]
			}
		}
	}
	if b, err := os.ReadFile(threadsPath); err == nil {
		for _, line := range pytext.SplitLines(string(b)) {
			w := pytext.Fields(line)
			if len(w) != 3 {
				continue
			}
			if v := fts(w[2]); !(v >= 0 && v <= now+tsAhead) {
				continue
			}
			if _, ok := nts(w[2]); !ok {
				continue
			}
			switch w[0] {
			case "CHECKED":
				p.Checked[w[1]] = w[2]
			case "SEEN":
				p.Seen[w[1]] = w[2]
			}
		}
	}
	for _, d := range s.DMs {
		t := task{Key: d.Channel, Who: d.Name, Tool: toolChannel, Channel: d.Channel, Limit: 50}
		// From the marker, or threadLookback back when the marker is newer: Slack lists a thread
		// under its parent only, at the parent's ts, so a reply written today to an older thread is
		// seen only when the read reaches back to its parent.
		if m, ok := p.Last[d.Channel]; ok {
			if fts(m) <= now-threadLookback {
				t.Oldest = m
			} else {
				t.Oldest = fixed6(now - threadLookback)
			}
		}
		p.Tasks = append(p.Tasks, t)
	}
	for _, k := range threads {
		parts := strings.SplitN(k, "-", 3)
		p.Tasks = append(p.Tasks, task{Key: k, Who: "thread", Tool: toolThread, Channel: parts[1], MessageTS: parts[2]})
		p.Manual = append(p.Manual, strings.TrimPrefix(k, threadPrefix))
	}
	return p, nil
}

func safeIndex(w []string, i int) string {
	if i < len(w) {
		return w[i]
	}
	return ""
}
