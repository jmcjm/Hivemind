package slack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// A broken watch must be heard: an expired Slack login reads as silence otherwise. The state files
// of the accounting, in the state directory, as the shell watch kept them:
//
//	.failures          the failed runs in a row, the first error of the streak, when it began
//	.down-notified     the DOWN letter went out (holds when the outage began); the OK letter clears it
//	.up-runs           during an outage, the runs in a row that worked
//	read-failures/<key>           one key's failed reads in a row and its last error
//	read-failures/<key>.notified  its 'cannot read' letter went out
//	read-failures/<key>.up        since then, its reads in a row that worked
//	.denials-notified  when the last 'denied tools' letter went out (its mtime)
const (
	failsName    = ".failures"
	downName     = ".down-notified"
	upRunsName   = ".up-runs"
	readFailsDir = "read-failures"
	denialsName  = ".denials-notified"
)

// runError is a failed run: counted, mailed once the streak reaches the limit.
type runError struct{ msg string }

func (e *runError) Error() string { return e.msg }

func (w *watch) path(name string) string { return filepath.Join(w.work, name) }

// lineN is line n (from 1) of a file, "" without one.
func lineN(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(b), "\n")
	if n-1 < len(lines) {
		return lines[n-1]
	}
	return ""
}

// count is a counter file's first line, 0 when it holds no whole number.
func count(path string) int {
	v := lineN(path, 1)
	if v == "" || strings.Trim(v, "0123456789") != "" {
		return 0
	}
	n, _ := strconv.Atoi(v)
	return n
}

func writeLines(path string, lines ...string) {
	_ = os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

func touch(path string) { _ = os.WriteFile(path, nil, 0o600) }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// fail is a failed run: counted, and the DOWN letter once the streak reaches the limit. The letter
// carries the errors and where to look, never a Slack message. The marker goes only with a letter
// that reached the mailbox: an undelivered DOWN is retried with the next failure.
func (w *watch) fail(ctx context.Context, msg string) error {
	err := clipLine(200, msg)
	if err == "" {
		err = msg
	}
	w.logf("%s", err)
	if w.dry {
		return &runError{err}
	}
	n := count(w.path(failsName))
	first, since := lineN(w.path(failsName), 2), lineN(w.path(failsName), 3)
	if n == 0 || first == "" {
		first, since = err, w.now().Format("2006-01-02 15:04")
	}
	n++
	writeLines(w.path(failsName), strconv.Itoa(n), first, since)
	os.Remove(w.path(upRunsName)) // a recovery in progress starts over
	if n >= w.failLimit && !exists(w.path(downName)) {
		body := fmt.Sprintf("slack-watch failed %d runs in a row, since %s. DMs and watched threads are NOT being read until it recovers; 'SLACK WATCH OK again' comes once %d runs in a row work.\n"+
			"first error: %s\n"+
			"last error:  %s\n"+
			"Look at: %s, %s, journalctl --user -u hive-slack-watch\n"+
			"An expired Slack login: log the slack plugin in again (/mcp) on %s.",
			n, since, w.okLimit, first, err, w.path("last-stderr.txt"), w.path("last-output.json"), w.accountLabel)
		if w.mail(ctx, "SLACK WATCH DOWN: "+clipLine(90, first), body, "default") {
			writeLines(w.path(downName), since)
		}
	}
	return &runError{err}
}

// succeeded is a run that worked: the streak ends. After a DOWN letter the coordinator hears it is
// back only once okLimit runs in a row worked; a failure in between keeps the outage open.
func (w *watch) succeeded(ctx context.Context) {
	if w.dry {
		return
	}
	os.Remove(w.path(failsName))
	if !exists(w.path(downName)) {
		os.Remove(w.path(upRunsName))
		return
	}
	up := count(w.path(upRunsName)) + 1
	writeLines(w.path(upRunsName), strconv.Itoa(up))
	if up < w.okLimit {
		return
	}
	since := lineN(w.path(downName), 1)
	if since == "" {
		since = "?"
	}
	if w.mail(ctx, "SLACK WATCH OK again", fmt.Sprintf("slack-watch reads Slack again: %d runs in a row worked (down since %s). Letters for what came in meanwhile follow as usual.", up, since), "default") {
		os.Remove(w.path(downName))
		os.Remove(w.path(upRunsName))
	}
}

// mailDenials: the reader asked for a tool it may not use — a watched message steering it is the
// likely cause. Mailed whether or not the run worked, at most once an hour.
func (w *watch) mailDenials(ctx context.Context, denied []string) {
	if w.dry || len(denied) == 0 {
		return
	}
	mark := w.path(denialsName)
	if fi, err := os.Stat(mark); err == nil && w.now().Sub(fi.ModTime()) < time.Hour {
		return
	}
	all := strings.Join(denied, "\n")
	body := "permission_denials was not empty: " + strings.Join(denied, " ") + " \n" +
		"Nothing was written to Slack (the calls were refused). A message in a watched conversation may be trying to steer the reader — look at " +
		w.path("last-output.json") + " and " + w.path("last-output-threads.json") + "."
	if w.mail(ctx, "SLACK WATCH: the reader asked for denied tools: "+clipLine(80, all), body, "default") {
		touch(mark)
	}
}

var fileKey = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// readHealth counts, per key, the reads that failed in a run that worked: a wrong channel id in the
// conf, a thread whose channel is gone, lost access. At failLimit failed reads in a row the
// coordinator of its front gets one letter, and one more once okLimit reads of it in a row work.
// The threads found in a conversation are counted apart, as '<who> threads' (key AUTO-<channel>), in
// the runs where one of them was due. The counts of keys no longer watched are dropped.
func (w *watch) readHealth(ctx context.Context, p, p2 *plan, ans, ans2 []*result, why2 string) {
	dir := w.path(readFailsDir)
	_ = os.MkdirAll(dir, 0o700)
	res := map[string]*result{}
	for _, r := range ans {
		res[r.Key] = r
	}
	res2 := map[string]*result{}
	for _, r := range ans2 {
		res2[r.Key] = r
	}
	type row struct{ key, front, label, err string }
	var rows []row
	keys := map[string]bool{}
	for _, t := range p.Tasks {
		k := t.Key
		if !fileKey.MatchString(k) {
			continue
		}
		keys[k] = true
		var front, label string
		if strings.HasPrefix(k, threadPrefix) {
			front = orDefault(p.TFront, k, "default")
			label = "thread " + strings.Join(strings.SplitN(k, "-", 3)[1:], " ")
		} else {
			front = orDefault(p.DFront, k, "default")
			label = t.Who
		}
		e := ""
		if r := res[k]; r == nil || !r.OK {
			if r != nil {
				e = strings.Join(pytext.Fields(r.Error), " ")
			}
			if e == "" {
				e = "no result for it"
			}
		}
		rows = append(rows, row{k, front, strings.Join(pytext.Fields(label), " "), e})
		if t.Tool == toolChannel {
			keys[autoPrefix+k] = true
		}
	}
	for _, ch := range p2.ConvOrder {
		c := p2.Conv[ch]
		if len(c.Due) == 0 || !fileKey.MatchString(ch) {
			continue
		}
		var errs []string
		for _, k := range c.Due {
			if r := res2[k]; r == nil || !r.OK {
				e := ""
				if r != nil {
					e = r.Error
				}
				if e == "" {
					e = why2
				}
				if e == "" {
					e = "no result for it"
				}
				errs = append(errs, strings.Join(pytext.Fields(e), " "))
			}
		}
		who := c.Who
		if who == "" {
			who = ch
		}
		e := ""
		if len(errs) > 0 {
			e = fmt.Sprintf("%d of %d thread reads failed: %s", len(errs), len(c.Due), errs[0])
		}
		rows = append(rows, row{autoPrefix + ch, orDefault(p.DFront, ch, "default"), strings.Join(pytext.Fields(who+" threads"), " "), e})
	}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			base := e.Name()
			if b, ok := strings.CutSuffix(base, ".notified"); ok {
				base = b
			} else if b, ok := strings.CutSuffix(base, ".up"); ok {
				base = b
			}
			if !keys[base] {
				os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	for _, r := range rows {
		rf := filepath.Join(dir, r.key)
		if r.err == "" {
			if !exists(rf + ".notified") {
				os.Remove(rf)
				os.Remove(rf + ".up")
				continue
			}
			up := count(rf+".up") + 1
			writeLines(rf+".up", strconv.Itoa(up))
			if up < w.okLimit {
				continue
			}
			if w.mail(ctx, "SLACK WATCH: "+r.label+" read again", fmt.Sprintf("slack-watch reads %s (%s) again: %d reads in a row worked.", r.label, r.key, up), r.front) {
				os.Remove(rf)
				os.Remove(rf + ".notified")
				os.Remove(rf + ".up")
			}
			continue
		}
		os.Remove(rf + ".up") // a recovery in progress starts over
		n := count(rf) + 1
		writeLines(rf, strconv.Itoa(n), r.err)
		if n >= w.failLimit && !exists(rf+".notified") {
			body := fmt.Sprintf("slack-watch could not read %s (%s) in %d runs in a row; the other conversations are read as usual.\n"+
				"last error: %s\n"+
				"A wrong channel id in %s, a thread whose channel is gone, or lost access. 'SLACK WATCH: %s read again' comes once %d reads in a row work; to stop watching it, take its line out of %s or %s.\n"+
				"Look at: %s",
				r.label, r.key, n, r.err, w.settings.Path, r.label, w.okLimit, w.settings.Path, w.marks, w.path("last-output.json"))
			if w.mail(ctx, "SLACK WATCH: cannot read "+r.label+": "+clipLine(80, r.err), body, r.front) {
				touch(rf + ".notified")
			}
		}
	}
}
