// Package watch is the coordinator's mail watcher (hive watch).
//
// The coordinator's prompt belongs to the human too, so coordinator mail is never typed into it.
// Its asyncRewake hook waits in `hive watch --once` instead: the line the watcher prints wakes
// the session, idle or mid-turn, and the prompt stays free for the human. Every front has a
// watcher of its own, with these files in the front's directory:
//
//	.watch-lock        flock while a watcher arms (5 s)
//	.watch-coord       heartbeat, touched every 10 s by the live watcher
//	.watch-coord.pid   PID of the watcher armed last: the owner
//	.watch-coord.for   PID of the Claude Code process a --once watcher listens for
//	.watch-coord.last  touched by the owner as it stops: the last moment one listened
//	.watch-coord.told  loud letters already announced; its mtime is the last announcement
//
// The formats are the bash version's, so a bash watcher and a Go one in the same front hand
// over to each other: last armed wins, and a retired watcher leaves the heartbeat alone.
package watch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// Options are the flags of hive watch.
type Options struct {
	// Once: print one line (backlog, mail or reminder) and exit. The hooks' listener.
	Once bool
	// Listener is the PID listened for (--for), Hook the PID of the process that started the
	// watcher (--hook). Both default to the parent; the watcher ends when either dies.
	Listener, Hook int
	// Replace: a new session takes over; what the previous one was told is forgotten.
	Replace bool
}

// Watcher runs one watch of front F.
type Watcher struct {
	Cfg   *config.Config
	Front paths.Front
	Out   io.Writer
	// PID is the owner mark written to .watch-coord.pid: this process.
	PID int
}

// Line limits of the notification lines.
const (
	lineMax  = 120 // one letter
	burstMax = 300 // a burst
	itemMax  = 70  // one letter inside a burst
)

// ErrWrite ends a watcher whose output nobody reads any more: it must stop, not keep a fresh
// heartbeat while its lines go nowhere. The process exits 0, as the bash watcher did.
var ErrWrite = errors.New("watch: output closed")

// Already is the answer of a plain `hive watch` when the hooks listen already.
const Already = "HIVE-WATCH: the coordinator's hooks listen already — arm no Monitor for mail"

// Run arms the watcher and listens until it has said its line (Once), its listener or hook
// process dies, another watcher takes over, ctx ends (a signal), or a write fails. It returns
// nil in all those cases but the last, which returns ErrWrite; the caller exits 0 either way.
//
// When the arm lock is not obtained within 5 s it returns nil without arming. When a live
// watcher already listens for the same session (or for any, without Once) it leaves it alone.
func (w *Watcher) Run(ctx context.Context, o Options) error {
	f := w.Front
	box := f.Mailbox("coord")
	os.MkdirAll(box, 0o777)
	// Two hooks of one session can arm at the same instant: one at a time, so exactly one stays.
	unlock, err := lock.Flock(f.WatchLock, 5*time.Second)
	if err != nil {
		return nil
	}
	armed := readTrimmed(f.WatchFor)
	if armed != "" && !o.Replace && mail.CoordWatched(f, time.Now()) && alivePID(readTrimmed(f.WatchOwner)) {
		if !o.Once {
			unlock()
			fmt.Fprintln(w.Out, Already)
			return nil
		}
		if armed == strconv.Itoa(o.Listener) {
			unlock()
			return nil
		}
	}
	if o.Replace {
		os.Remove(f.WatchTold)
	}
	// Last armed wins: a second arm, or a new coordinator session, retires the watcher before.
	me := strconv.Itoa(w.PID)
	os.WriteFile(f.WatchOwner, []byte(me+"\n"), 0o666)
	if o.Once {
		os.WriteFile(f.WatchFor, []byte(strconv.Itoa(o.Listener)+"\n"), 0o666)
	} else {
		os.Remove(f.WatchFor)
	}
	touch(f.WatchBeat)
	unlock()
	// Somebody listens again, so the incident the unwatched-mail alert was rate-limited for is
	// over: the next time nobody listens it fires without waiting out the old limit.
	os.Remove(mail.StrandedMark(f))
	// The heartbeat dies with its owner, and only with its owner: after a takeover it belongs to
	// the new watcher. The stop leaves its time in .watch-coord.last, so the unheard-mail check
	// tells a re-arm gap from a coordinator gone.
	defer func() {
		if readTrimmed(f.WatchOwner) == me {
			touch(f.WatchLast)
			os.Remove(f.WatchBeat)
		}
	}()
	return w.listen(ctx, o, box)
}

func (w *Watcher) listen(ctx context.Context, o Options, box string) error {
	f, cfg := w.Front, w.Cfg
	every := watchAll(cfg)
	told := map[string]bool{}
	if o.Once {
		if b, err := os.ReadFile(f.WatchTold); err == nil {
			for _, l := range strings.Split(string(b), "\n") {
				if l != "" {
					told[l] = true
				}
			}
		}
	}
	remind := int64(cfg.Secs("HIVE_MAIL_REMIND", 600))
	tick := Tick(cfg)
	beat := cfg.Secs("HIVE_WATCH_BEAT", 10)
	// A burst is gathered until the mailbox has been still for HIVE_WATCH_COALESCE seconds, but
	// never held longer than HIVE_WATCH_COALESCE_MAX: one notification per burst.
	coalesce := cfg.Secs("HIVE_WATCH_COALESCE", 3)
	coalesceMax := cfg.Secs("HIVE_WATCH_COALESCE_MAX", 15)

	// seen: every letter classified. loud: the ones that woke (or will wake) the coordinator;
	// quiet letters wait for the next inbox and never count towards the backlog or reminder.
	seen, loud := map[string]bool{}, map[string]bool{}
	n, nq := 0, 0
	for _, e := range mail.Classify(mail.List(box), every) {
		seen[e.Path] = true
		if e.Loud {
			loud[e.Path] = true
			// Waiting from before this watcher, but announced by the previous one: not news.
			if !told[filepath.Base(e.Path)] {
				n++
			}
		} else {
			nq++
		}
	}
	if n > 0 {
		q := ""
		if nq > 0 {
			q = fmt.Sprintf(" (+%d quiet)", nq)
		}
		if err := w.say(fmt.Sprintf("HIVE-MAIL backlog: %d unread%s — run hive inbox", n, q)); err != nil {
			return err
		}
		if o.Once {
			w.told(loud)
			return nil
		}
	}

	// Whole seconds since the start, as bash's $SECONDS counted them.
	start := time.Now()
	secs := func() int { return int(time.Since(start) / time.Second) }
	var pend []string
	pendFirst, pendLast, pending := 0, 0, false
	lastBeat, lastRemind := 0, 0
	me := strconv.Itoa(w.PID)
	timer := time.NewTimer(tick)
	defer timer.Stop()
	for {
		timer.Reset(tick)
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		// Orphaned: the session listened for, or the process that started us, is gone.
		if !alive(o.Listener) || !alive(o.Hook) {
			return nil
		}
		if owner := readTrimmed(f.WatchOwner); owner != me {
			if o.Once {
				return nil // a line from a retired listener would wake the session for nothing
			}
			// No owner at all: the coordinator moved to another machine (hive coord --remote), or
			// RegisterCoord gave this front's pane to another front.
			if remote := mail.CoordRemote(f); owner == "" && remote != "" {
				fmt.Fprintf(w.Out, "HIVE-WATCH: the coordinator of front %s moved to %s — stopping\n", f.Label(), remote)
			} else if owner == "" {
				fmt.Fprintf(w.Out, "HIVE-WATCH: the pane of front %s now coordinates another front — stopping\n", f.Label())
			} else {
				fmt.Fprintln(w.Out, "HIVE-WATCH: taken over by another watcher — stopping")
			}
			return nil
		}
		now := map[string]bool{}
		var fresh []string
		for _, p := range mail.List(box) {
			now[p] = true
			if !seen[p] {
				fresh = append(fresh, p)
			}
		}
		for _, e := range mail.Classify(fresh, every) {
			seen[e.Path] = true
			if !e.Loud {
				continue
			}
			loud[e.Path] = true
			pend = append(pend, e.Item)
			if !pending {
				pendFirst, pending = secs(), true
			}
			pendLast = secs()
		}
		if len(pend) > 0 && (secs()-pendLast >= coalesce || secs()-pendFirst >= coalesceMax) {
			if err := w.say(Flush(pend)); err != nil {
				return err
			}
			if o.Once {
				w.told(loud)
				return nil
			}
			pend, pending = nil, false
		}
		// Forget letters the inbox archived, so the sets never grow with the watcher's life.
		seen = now
		for p := range loud {
			if !now[p] {
				delete(loud, p)
			}
		}
		if secs()-lastBeat < beat {
			continue
		}
		touch(f.WatchBeat)
		lastBeat = secs()
		// Loud mail heard but never taken with hive inbox: remind the coordinator in its own
		// session every HIVE_MAIL_REMIND, long before the sweep takes it to the human.
		nowUnix := time.Now().Unix()
		if o.Once {
			// The period runs from the last announcement, whichever watcher made it.
			since, _ := mtime(f.WatchTold)
			if nowUnix-since < remind {
				continue
			}
		} else if int64(secs()-lastRemind) < remind {
			continue
		}
		oldest, unread := nowUnix, 0
		for p := range loud {
			m, ok := mtime(p)
			if !ok {
				continue
			}
			unread++
			oldest = min(oldest, m)
		}
		if unread == 0 || nowUnix-oldest < remind {
			continue
		}
		if err := w.say(fmt.Sprintf("HIVE-MAIL reminder: %d unread, oldest %d min — run hive inbox", unread, (nowUnix-oldest)/60)); err != nil {
			return err
		}
		if o.Once {
			w.told(loud)
			return nil
		}
		lastRemind = secs()
	}
}

// say writes one line; a failed write ends the watcher.
func (w *Watcher) say(line string) error {
	if _, err := io.WriteString(w.Out, line+"\n"); err != nil {
		return ErrWrite
	}
	return nil
}

// told records the loud letters as announced: their names, one per line, in .watch-coord.told,
// written atomically through .watch-told.XXXXXX.
func (w *Watcher) told(loud map[string]bool) {
	names := make([]string, 0, len(loud))
	for p := range loud {
		names = append(names, filepath.Base(p)+"\n")
	}
	sort.Strings(names)
	tmpfile.Write(w.Front.WatchTold, ".watch-told.", []byte(strings.Join(names, "")), 0o600)
}

// Flush is the notification line for pending loud letters: a burst costs the coordinator one
// turn, not one per letter. One letter keeps the classic "HIVE-MAIL <item>" (at most 120
// characters); more become "HIVE-MAIL <n> letters: a | b | +k more" (about 300).
func Flush(items []string) string {
	if len(items) == 1 {
		return cut("HIVE-MAIL "+items[0], lineMax)
	}
	out, rest, n := "", len(items), 0
	for _, it := range items {
		it = cut(it, itemMax)
		il := len([]rune(it))
		if n+il+40 > burstMax {
			break
		}
		if out != "" {
			out += " | "
			n += 3
		}
		out += it
		n += il
		rest--
	}
	line := fmt.Sprintf("HIVE-MAIL %d letters: %s", len(items), out)
	if rest > 0 {
		line += fmt.Sprintf(" | +%d more", rest)
	}
	return line
}

// cut shortens s to max characters, the last three of them "...".
func cut(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-3]) + "..."
}

var tickRE = regexp.MustCompile(`^[0-9]*\.?[0-9]+$`)
var zeroRE = regexp.MustCompile(`^0*\.?0*$`)

// Tick is how often the mailbox is scanned: HIVE_WATCH_TICK seconds, fractions allowed, 1 for
// anything else. It exists for the test suites, as HIVE_WATCH_BEAT does for the heartbeat.
func Tick(cfg *config.Config) time.Duration {
	v, _ := cfg.Get("HIVE_WATCH_TICK")
	if !tickRE.MatchString(v) || zeroRE.MatchString(v) {
		return time.Second
	}
	s, err := strconv.ParseFloat(v, 64)
	if err != nil || s <= 0 {
		return time.Second
	}
	return time.Duration(s * float64(time.Second))
}

func watchAll(cfg *config.Config) bool {
	v, _ := cfg.Get("HIVE_WATCH_ALL")
	return v == "1"
}

// alive is kill -0: the process exists and may be signalled.
func alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

// alivePID is kill -0 on the text of a PID file, false for anything that is not a PID.
func alivePID(s string) bool {
	pid, err := strconv.Atoi(s)
	return err == nil && alive(pid)
}

func readTrimmed(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(b), "\n")
}

func mtime(p string) (int64, bool) {
	fi, err := os.Stat(p)
	if err != nil {
		return 0, false
	}
	return fi.ModTime().Unix(), true
}

func touch(p string) {
	if f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE, 0o666); err == nil {
		f.Close()
	}
	now := time.Now()
	os.Chtimes(p, now, now)
}
