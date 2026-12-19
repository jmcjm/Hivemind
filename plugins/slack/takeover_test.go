package slack

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
)

// testdata/takeover holds state files the shell watch wrote itself, in two runs over a scratch
// HIVE_DIR (placeholder channels and names): its markers (with a front on a THREAD- line), its
// thread state (a CHECKED that could not move and a SEEN), its per-key failure counts, and, from
// later runs, its outage files. The plugin must carry on from them: nothing at or below a marker is
// mailed again, nothing above is skipped, the counts go on.
//
// The shell watch wrote them at fixture time t0; the conversations are read later.
const t0 = 1797712444

func at(sec int64, micro int) string { return fmt.Sprintf("%d.%06d", t0+sec, micro) }

func shownAt(sec int64) string {
	return time.Unix(t0+sec, 0).Local().Format("2006-01-02 15:04:05 MST")
}

func (e *env) takeover(files ...string) {
	src := "testdata/takeover"
	put := func(from, to string) {
		b, err := os.ReadFile(filepath.Join(src, from))
		must(e.t, err)
		e.write(to, string(b))
	}
	for _, f := range files {
		switch f {
		case "marks":
			put("slack-watch-last.txt", filepath.Join(e.hive, marksName))
			put("slack-watch.conf", filepath.Join(e.hive, confName))
			put("threads.txt", filepath.Join(e.W, "threads.txt"))
			put("read-failures/D3", filepath.Join(e.W, readFailsDir, "D3"))
			put("read-failures/AUTO-D1", filepath.Join(e.W, readFailsDir, "AUTO-D1"))
			e.front("alpha", "first area")
		case "failing":
			put("failures", filepath.Join(e.W, failsName))
		case "down":
			put("down-notified", filepath.Join(e.W, downName))
			put("up-runs", filepath.Join(e.W, upRunsName))
		}
	}
}

func TestTakeoverOfShellState(t *testing.T) {
	e := newEnv(t)
	e.takeover("marks")
	p1, p2 := at(-86400, 301), at(-90000, 302)
	d9 := "THREAD-D9-" + at(-200000, 909)
	e.replay(`{"results":[
 {"key":"D1","ok":true,"messages":[
   {"user":"U2","ts":"` + at(0, 500) + `","text":"below the marker"},
   {"user":"U2","ts":"` + at(0, 814695) + `","text":"at the marker"},
   {"user":"U2","user_name":"Bob","ts":"` + at(10, 100) + `","text":"above the marker"},
   {"user":"U2","ts":"` + p1 + `","text":"","reply_count":4,"latest_reply":"` + shownAt(20) + `"},
   {"user":"U2","ts":"` + p2 + `","text":"","reply_count":1,"latest_reply":"` + shownAt(0) + `"}]},
 {"key":"AUTO-D1-` + p1 + `","ok":true,"messages":[{"user":"U2","ts":"` + p1 + `","text":"parent one"},
   {"user":"U2","ts":"` + at(0, 700) + `","text":"reply read by the shell watch"},
   {"user":"U2","user_name":"Bob","ts":"` + at(20, 100) + `","text":"reply after the switch"}]},
 {"key":"AUTO-D1-` + p2 + `","ok":true,"messages":[{"user":"U2","ts":"` + p2 + `","text":"parent two"},
   {"user":"U2","ts":"` + at(0, 800) + `","text":"reply below the check"}]},
 {"key":"D2","ok":true,"messages":[
   {"user":"U3","ts":"` + at(0, 600) + `","text":"carol below the marker"},
   {"user":"U3","user_name":"Carol","ts":"` + at(30, 100) + `","text":"carol above the marker"}]},
 {"key":"D3","ok":false,"error":"channel_not_found","messages":[]},
 {"key":"` + d9 + `","ok":true,"messages":[
   {"user":"U4","ts":"` + at(-300, 100) + `","text":"reply the shell watch mailed"},
   {"user":"U4","user_name":"Erin","ts":"` + at(40, 100) + `","text":"thread reply after the switch"}]}]}`)
	e.run()
	e.eq(e.rc, 0, "rc")
	for _, old := range []string{"below the marker\n", "at the marker", "reply read by the shell watch", "reply below the check", "carol below", "reply the shell watch mailed"} {
		e.hasnt(e.mail(), old)
	}
	e.has(e.mail(), "=== front=default subject=SLACK: Bob (thread) reply after the switch")
	e.has(e.mail(), "above the marker")
	e.has(e.mail(), "=== front=alpha subject=SLACK: Carol carol above the marker")
	e.has(e.mail(), "=== front=alpha subject=SLACK: D9 (thread) thread reply after the switch")
	// D3 failed twice under the shell watch: the third failure is the letter
	e.has(e.mail(), "=== front=default subject=SLACK WATCH: cannot read Dan: channel_not_found")
	e.eq(e.letters, 4, "letters")
	// The files stay in their formats: the THREAD- line keeps its front, the thread check moved.
	m := e.marksFile()
	e.has(m, d9+" "+at(40, 100)+" alpha")
	e.has(m, "D1 "+at(10, 100))
	e.has(m, "D2 "+at(30, 100))
	e.checkedNow()
	e.hasnt(e.state(), "SEEN")
	e.eq(e.read(filepath.Join(e.W, readFailsDir, "D3")), "3\nchannel_not_found\n", "D3's count")
	if _, err := os.Stat(filepath.Join(e.W, readFailsDir, "AUTO-D1")); err == nil {
		e.t.Errorf("AUTO-D1's count stays after its threads were read")
	}
	// The same answer again: nothing new.
	e.clearMail()
	e.run()
	e.eq(e.letters, 0, "no repeat")
}

func TestTakeoverOfShellOutage(t *testing.T) {
	// Two failed runs under the shell watch: the plugin's first failure is the third, and the DOWN
	// letter names the streak as the shell watch began it.
	e := newEnv(t)
	e.watched()
	e.takeover("failing")
	e.replay("not json")
	e.run()
	e.eq(e.rc, 1, "rc")
	e.eq(e.letters, 1, "the DOWN letter")
	e.has(e.mail(), "subject=SLACK WATCH DOWN: reader gave no usable JSON")
	e.has(e.mail(), "slack-watch failed 3 runs in a row, since 2026-12-19 21:34.")
	e.eq(e.read(filepath.Join(e.W, downName)), "2026-12-19 21:34\n", "down marker")

	// Down, with one run that worked under the shell watch: the plugin's first good run is the second.
	e = newEnv(t)
	e.watched()
	e.takeover("down")
	e.replay(`{"results":[{"key":"D1","ok":true,"messages":[]}]}`)
	e.run()
	e.eq(e.letters, 1, "the OK letter")
	e.has(e.mail(), "subject=SLACK WATCH OK again\nslack-watch reads Slack again: 2 runs in a row worked (down since 2026-12-19 21:34).")
	for _, f := range []string{downName, upRunsName} {
		if _, err := os.Stat(filepath.Join(e.W, f)); err == nil {
			t.Errorf("%s left after the OK letter", f)
		}
	}
}

func TestShellWatchRunningSkips(t *testing.T) {
	// The shell watch holds its lock (a run of it still going while the machine switches): the
	// plugin's run is skipped, not stacked on top.
	e := newEnv(t)
	e.watched()
	must(t, os.MkdirAll(e.W, 0o700))
	unlock, free, err := lock.TryFlock(filepath.Join(e.W, ".lock"))
	must(t, err)
	if !free {
		t.Fatal("lock held")
	}
	defer unlock()
	e.replay(`{"results":[{"key":"D1","ok":true,"messages":[{"user":"U2","ts":"` + e.ts(-5) + `","text":"x"}]}]}`)
	e.run()
	e.eq(e.rc, 0, "rc")
	e.eq(strings.TrimSpace(e.out), "slack-watch: previous run still going — skipped", "stdout")
	e.eq(e.letters, 0, "letters")
}
