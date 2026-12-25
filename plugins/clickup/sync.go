package clickup

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/lock"
)

// TLDRMax: a report comment carries at most this much of the report; the rest is at its path.
const TLDRMax = 600

// SyncLockWait is how long a sync waits for another one to end before it gives up silently.
const SyncLockWait = 300 * time.Second

// syncRun is one run of the sync: the client, the files and the report at hand.
type syncRun struct {
	p   *Plugin
	ctx context.Context
	cfg *Config
	c   *Client

	state, failed, retry, logPath string
	archive                       string // HIVE_REPORT_ARCHIVE, a template with {hc-hive}, {front}, {drone}

	// the report at hand
	report, drone, front, key, marker string
	text, section                     string
	task, rstatus, comment, branch    string
	prs                               []string
	outcome                           string

	cutLogged bool

	// dry, when set, makes this a dry run: every write to ClickUp, every letter and every line the
	// state files would gain or lose is printed on it instead, and nothing is written.
	dry             io.Writer
	writes, letters int
}

// Sync applies the '## ClickUp' section of every drone report to its ClickUp task, so drones never
// write to ClickUp themselves:
//   - one short comment: the drone's STATUS, the proposed status, a TL;DR (the section's comment,
//     or without one the '## Result' section; never both, cut to TLDRMax characters), PRs, branch
//     and the report's path;
//   - the status: 'done'/'complete' mean status_done; with status_unverified set, status_done needs
//     a '## Prod' section (what was checked in production) or lands on status_unverified instead; a
//     task tagged verify_exempt (an analysis) is done once delivered; a closed task is never
//     reopened.
//
// A report is applied once: its path and mtime go to clickup/sync.state, so a rewritten report is
// looked at again. The comment ends with the marker hive-report:<drone>:<mtime>, looked for before
// commenting, so a lost state never doubles it. The coordinator of the report's front gets a letter
// only when something needs a person: no section, no task, a task that does not exist, a status its
// list does not have, a done status lowered for want of a '## Prod' section, or ClickUp failing
// (that one once; the report is retried on every run). A report refused that way waits in
// clickup/sync.failed for 'hc-hive ct ack <drone> --manual <reason>'. Every outcome is a line in
// clickup/sync.log and, for the turn letter, in the drone's .clickup-sync file. First run (no
// state): reports older than HIVE_CLICKUP_SYNC_SINCE seconds (default 24 h) are recorded without a
// word, and so is every report in the format from before this sync (an 'applied:' line). Reports of
// drones without a ClickUp task in their meta.json and of muted drones are skipped. Before the
// reports it refreshes the whole task cache when that is RegistryTTL old and replays the start
// writes hc-hive task could not make (clickup/starts). After them, with decision_status_info set, it
// tells a front's coordinator, once, of each of its decisions the owner set to that status.
//
// It does nothing without the config; an error only when the config is broken. One sync at a
// time: another one holding the lock past SyncLockWait (or ctx) ends this one silently.
func (p *Plugin) Sync(ctx context.Context) error { return p.sync(ctx, nil, nil) }

// SyncDryRun is the sync's dry run: it reads ClickUp and the state files as the sync does and
// prints on out every write the sync would make (ClickUp's requests as method, path and body, its
// letters, the lines of its state files), then a count. It writes nothing to ClickUp and nothing to
// the state files, sends no letter and does not refresh the cache. c is the client to read with
// (nil: a new one). It waits for a sync under way to end (the lock) and fails when one holds it
// past ctx or SyncLockWait.
func (p *Plugin) SyncDryRun(ctx context.Context, c *Client, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	return p.sync(ctx, out, c)
}

func (p *Plugin) sync(ctx context.Context, dry io.Writer, c *Client) error {
	if !Enabled(p.HiveDir) {
		return nil
	}
	cfg, err := LoadConfig(p.HiveDir)
	if err != nil {
		say(p.Stderr, "%v", err)
		return err
	}
	if dry == nil {
		if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
			return err
		}
	} else if !exists(cfg.Dir) {
		fmt.Fprintf(dry, "dry run: nothing to sync (no %s)\n", cfg.Dir)
		return nil
	}
	wait := SyncLockWait
	if dl, ok := ctx.Deadline(); ok {
		wait = min(wait, time.Until(dl))
	}
	lockPath := filepath.Join(cfg.Dir, "sync.lock")
	// A dry run where no sync ever ran (no lock file) has no sync to wait for and leaves no file.
	if dry == nil || exists(lockPath) {
		unlock, err := lock.Flock(lockPath, wait)
		if err != nil {
			if dry != nil {
				return fmt.Errorf("another sync holds %s: try again", lockPath)
			}
			return nil
		}
		defer unlock()
	}
	if c == nil {
		c = p.client(cfg)
	}
	s := &syncRun{p: p, ctx: ctx, cfg: cfg, c: c,
		state: filepath.Join(cfg.Dir, "sync.state"), failed: filepath.Join(cfg.Dir, "sync.failed"),
		retry: filepath.Join(cfg.Dir, "sync.retry"), logPath: filepath.Join(cfg.Dir, "sync.log"), dry: dry}
	if dry != nil {
		s.c.EnableDryRun(func(method, path string, body []byte) {
			s.writes++
			fmt.Fprintf(dry, "clickup: %s %s %s\n", method, path, body)
		})
	}
	if hc, err := config.LoadEnv(func(k string) (string, bool) {
		if k == "HIVE_DIR" {
			return p.HiveDir, true
		}
		v := p.Getenv(k)
		return v, v != ""
	}); err == nil {
		hc.Warn = io.Discard
		s.archive = hc.String("HIVE_REPORT_ARCHIVE", "")
	}
	s.c.Stop = func() bool { return ctx.Err() != nil }
	s.run()
	if dry != nil {
		fmt.Fprintf(dry, "dry run: %d ClickUp writes, %d letters; nothing written\n", s.writes, s.letters)
		if s.cutLogged {
			return fmt.Errorf("the dry run was cut short: %v", context.Cause(ctx))
		}
	}
	return nil
}

func (s *syncRun) log(format string, a ...any) {
	if s.dry != nil {
		fmt.Fprintf(s.dry, "sync.log: %s\n", fmt.Sprintf(format, a...))
		return
	}
	f, err := os.OpenFile(s.logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, a...))
}

// letter mails the coordinator of the report's front.
func (s *syncRun) letter(front, subject, body string) bool {
	if s.dry != nil {
		s.letters++
		fmt.Fprintf(s.dry, "letter to coord of front %s: %s\n", front, subject)
		return true
	}
	if front == "default" {
		front = ""
	}
	return s.p.Send(context.WithoutCancel(s.ctx), "clickup-sync", front, "coord", subject, body) == nil
}

func (s *syncRun) run() {
	first := !exists(s.state)
	since := time.Now().Unix() - 86400
	if v, ok := config.Digits(s.p.Getenv("HIVE_CLICKUP_SYNC_SINCE")); ok {
		since = time.Now().Unix() - int64(v)
	}
	if s.dry == nil {
		for _, f := range []string{s.state, s.failed, s.retry} {
			touch(f)
		}
	}
	r := s.c.Registry()
	// The gate only catches the cache up with the tasks changed since; the full refresh, which also
	// drops the tasks deleted or moved out of the space, is made here (never in a dry run: it
	// rewrites the cache).
	if s.dry != nil && age(r.Full) >= RegistryTTL {
		fmt.Fprintf(s.dry, "registry: the real run refreshes the cache first (no dry run does)\n")
	} else if age(r.Full) >= RegistryTTL {
		if s.c.Ready() != nil || s.c.Refresh() != nil {
			s.log("cache not refreshed — ClickUp unavailable")
		}
	}
	s.replayStarts()
	for _, report := range reportPaths(s.p.HiveDir) {
		if s.cut() {
			return
		}
		s.oneReport(report, first, since)
	}
	if s.cut() {
		return
	}
	s.decisionInfo()
}

// cut reports whether the run's context ended (the turn's time, the job's timeout): every call
// after that fails as Unavailable, which says nothing about ClickUp. The run stops without a letter
// or a retry mark; the next run takes up where it stopped. Logged once.
func (s *syncRun) cut() bool {
	if s.ctx.Err() == nil {
		return false
	}
	if !s.cutLogged {
		s.cutLogged = true
		s.log("sync cut short (%v) — the rest waits for the next run", context.Cause(s.ctx))
	}
	return true
}

// reportPaths are every drone's report.md: the default front's, then the other fronts'.
func reportPaths(hiveDir string) []string {
	var out []string
	for _, pat := range []string{filepath.Join(hiveDir, "drones", "*", "report.md"), filepath.Join(hiveDir, "fronts", "*", "drones", "*", "report.md")} {
		m, _ := filepath.Glob(pat)
		sort.Strings(m)
		for _, x := range m {
			if !hiddenComponent(strings.TrimPrefix(x, hiveDir)) {
				out = append(out, x)
			}
		}
	}
	return out
}

// hiddenComponent: a shell glob's '*' never matches a leading dot.
func hiddenComponent(rel string) bool {
	for _, c := range strings.Split(rel, "/") {
		if strings.HasPrefix(c, ".") {
			return true
		}
	}
	return false
}

// replayStarts takes up the start records whose hc-hive task died while making them, then makes the
// queued start writes, oldest first, before the reports: a start never lands after the report that
// ends the work. The first record ClickUp fails on stops the replay; it and the rest wait for the
// next run.
func (s *syncRun) replayStarts() {
	dir := s.cfg.StartsDir()
	// A dry run renames nothing: a record it would take up is replayed from its dot name, in the
	// place its queued name sorts to.
	takenUp := map[string]string{} // queued name -> dot path
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, ".start.") {
			continue
		}
		path := filepath.Join(dir, name)
		fi, err := os.Stat(path)
		if err != nil || !fi.Mode().IsRegular() || time.Since(fi.ModTime()) <= 6*GateBudget {
			continue
		}
		queued := fmt.Sprintf("%d.%s.json", fi.ModTime().Unix(), strings.TrimPrefix(name, ".start."))
		if s.dry != nil {
			fmt.Fprintf(s.dry, "starts: %s would be taken up as %s\n", name, queued)
			takenUp[queued] = path
			continue
		}
		if os.Rename(path, filepath.Join(dir, queued)) == nil {
			s.log("start record %s taken up: its 'hc-hive task' died", queued)
		}
	}
	paths := map[string]string{} // queued name -> the file to replay
	entries, _ = os.ReadDir(dir)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") || !e.Type().IsRegular() {
			continue
		}
		paths[name] = filepath.Join(dir, name)
	}
	for name, path := range takenUp {
		paths[name] = path
	}
	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		path := paths[name]
		what := ""
		if b, err := os.ReadFile(path); err == nil {
			var r startRecord
			if json.Unmarshal(b, &r) == nil {
				what = r.Front + "/" + r.Drone + " " + r.Task
			}
		}
		rc := Unavailable
		if s.c.Ready() == nil {
			rc = s.c.StartApply(path, nil, nil)
		}
		if rc == Unavailable {
			if !s.cut() {
				s.log("ClickUp unavailable for the start writes of %s — will retry", or(what, path))
			}
			break
		}
		if s.dry == nil {
			os.Remove(path)
		}
		switch rc {
		case OK:
			s.log("start writes %s: applied", what)
		case 4:
			s.log("start writes %s: dropped (record unreadable)", or(what, path))
		default:
			s.log("start writes %s: dropped (task unreadable)", what)
		}
	}
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// oneReport looks at one report: applies it, refuses it with a letter, or leaves it for the next
// run.
func (s *syncRun) oneReport(report string, first bool, since int64) {
	ddir := filepath.Dir(report)
	s.report, s.drone, s.front = report, filepath.Base(ddir), "default"
	if strings.HasPrefix(report, filepath.Join(s.p.HiveDir, "fronts")+"/") {
		s.front = filepath.Base(filepath.Dir(filepath.Dir(ddir)))
	}
	if exists(filepath.Join(ddir, ".mute")) {
		return
	}
	var meta map[string]any
	if b, err := os.ReadFile(filepath.Join(ddir, "meta.json")); err != nil || json.Unmarshal(b, &meta) != nil || metaStr(meta, "clickup_task") == "" {
		return
	}
	fi, err := os.Stat(report)
	if err != nil {
		return
	}
	mtime := fi.ModTime().Unix()
	s.key = report + " " + strconv.FormatInt(mtime, 10)
	if hasLine(s.state, s.key) || hasLine(s.failed, s.key) {
		return
	}
	if s.settledElsewhere(ddir, mtime) {
		return
	}
	if first && mtime < since {
		s.add(s.state, s.key)
		return
	}
	s.marker = "hive-report:" + s.drone + ":" + strconv.FormatInt(mtime, 10)
	rc := s.syncReport()
	switch rc {
	case OK:
		s.add(s.state, s.key)
		s.drop(s.retry, s.key)
	case Refused:
		s.add(s.failed, s.key)
		s.drop(s.retry, s.key)
		s.log("refused %s/%s %s: %s", s.front, s.drone, or(s.task, "?"), strings.TrimPrefix(s.outcome, "✗ "))
	case Unavailable:
		if s.cut() { // not ClickUp: this run ran out of time; the report waits for the next one
			return
		}
		s.outcome = "✗ " + retrying
		s.log("ClickUp unavailable for %s/%s — will retry", s.front, s.drone)
		if !hasLine(s.retry, s.key) {
			if s.letter(s.front, "CLICKUP ✗ "+s.drone+prefixed(s.task)+": ClickUp unavailable", "report: "+report+`
The sync retries on every run (hook and timer). If it keeps failing, apply the section by hand with
hc-hive ct set, then: hc-hive ct ack `+s.drone+` --manual "<what you did>"`) {
				s.add(s.retry, s.key)
			}
		}
	case 6:
		s.add(s.state, s.key)
		return
	default: // the letter failed: nothing recorded, the next run tries again
		return
	}
	if s.dry != nil {
		fmt.Fprintf(s.dry, "%s: %s\n", filepath.Join(ddir, ".clickup-sync"), s.outcome)
		return
	}
	os.WriteFile(filepath.Join(ddir, ".clickup-sync"), []byte(strconv.FormatInt(mtime, 10)+"\t"+s.outcome+"\n"), 0o644)
}

// retrying ends the outcome of a report that ClickUp did not take yet.
const retrying = "ClickUp unavailable, retrying"

// settledElsewhere reports whether the report at hand was settled under another path: the drone was moved or
// renamed, and the event that tells of it has not come yet. The outcome beside the report came along.
func (s *syncRun) settledElsewhere(ddir string, mtime int64) bool {
	b, _ := os.ReadFile(filepath.Join(ddir, ".clickup-sync"))
	stamp, outcome, ok := strings.Cut(strings.TrimRight(string(b), "\n"), "\t")
	if !ok || stamp != strconv.FormatInt(mtime, 10) || strings.HasSuffix(outcome, retrying) {
		return false
	}
	if strings.HasPrefix(outcome, "✗ ") {
		s.add(s.failed, s.key) // still to be settled by hand
	} else {
		s.add(s.state, s.key)
	}
	return true
}

func prefixed(task string) string {
	if task == "" {
		return ""
	}
	return " " + task
}

// refuse hands the report to the coordinator: Refused, or 5 when the letter failed.
func (s *syncRun) refuse(reason, todo string) int {
	s.outcome = "✗ " + reason
	if s.letter(s.front, "CLICKUP ✗ "+s.drone+prefixed(s.task)+": "+reason, "report: "+s.report+"\n"+todo+"\nThen: hc-hive ct ack "+s.drone+` --manual "<what you did>"`) {
		return Refused
	}
	return 5
}

// reportSection is the body of '## <heading>' in a report, up to the next '## ' heading; every
// section of that heading, joined.
func reportSection(text, heading string) string {
	var out []string
	on := false
	h := strings.ToLower("## " + heading)
	for _, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if strings.HasPrefix(l, "## ") {
			on = strings.ToLower(l) == h
			continue
		}
		if on {
			out = append(out, l)
		}
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

// sectionFields are the values of '<key>: value' lines of a section (leading blanks ignored, key
// case ignored): the first, or every one with all.
func sectionFields(section, key string, all bool) []string {
	k := strings.ToLower(key) + ":"
	var out []string
	for _, l := range strings.Split(section, "\n") {
		l = strings.TrimLeft(l, " \t\v\f\r")
		if strings.HasPrefix(strings.ToLower(l), k) {
			out = append(out, strings.TrimSpace(l[len(k):]))
			if !all {
				break
			}
		}
	}
	return out
}

func firstOf(v []string) string {
	if len(v) > 0 {
		return v[0]
	}
	return ""
}

var statusLineRE = regexp.MustCompile(`(?m)^STATUS:[\t\n\v\f\r ]*([A-Z]+)`)

// syncReport applies the report at hand: OK, Refused (a letter went out), Unavailable, 5 (the
// letter failed), 6 (a report in the format from before this sync: recorded, not applied).
func (s *syncRun) syncReport() int {
	b, _ := os.ReadFile(s.report)
	s.text = string(b)
	s.section = reportSection(s.text, "ClickUp")
	s.task, s.outcome = "", ""
	if s.section == "" {
		return s.refuse("no ClickUp section", "Apply it by hand: hc-hive ct set <id> --status <s> --comment @<file>")
	}
	if firstOf(sectionFields(s.section, "applied", false)) != "" {
		return 6
	}
	task := firstOf(sectionFields(s.section, "task", false))
	if i := strings.LastIndex(task, "/"); i >= 0 {
		task = task[i+1:]
	}
	s.task = task
	s.rstatus = ""
	if m := statusLineRE.FindStringSubmatch(s.text); m != nil {
		s.rstatus = m[1]
	}
	s.comment = firstOf(sectionFields(s.section, "comment", false))
	s.prs = sectionFields(s.section, "pr", true)
	s.branch = firstOf(sectionFields(s.section, "branch", false))
	switch strings.ToLower(task) {
	case "", "none", "?":
		s.task = ""
		return s.refuse("the report names no task", "Find or create it (hc-hive ct find / hc-hive ct new) and apply the section: hc-hive ct set <id> --status <s> --comment @<file>")
	}
	c, cfg := s.c, s.cfg
	if c.Ready() != nil {
		return Unavailable
	}
	t, _, err := c.GetTask(task)
	switch Code(err) {
	case OK:
	case NotFound:
		return s.refuse("task "+task+" does not exist", "Find the right one (hc-hive ct find <words>) and apply the section with hc-hive ct set")
	default:
		return Unavailable
	}
	now := t.StatusLow()
	shown, want := now, cfg.NormStatus(firstOf(sectionFields(s.section, "status", false)))
	doneSt, unverified, exempt := cfg.First("status_done"), cfg.First("status_unverified"), cfg.Get("verify_exempt")
	note, setto, lowered := "", "", false
	if want != "" && want != now {
		if cfg.StatusIs(now, "closed") {
			note = fmt.Sprintf("the status stays '%s': the sync never reopens a closed task (proposed: %s)", now, want)
		} else {
			if want == doneSt && unverified != "" && strings.TrimFunc(reportSection(s.text, "Prod"), unicode.IsSpace) == "" &&
				!(exempt != "" && t.HasTag(strings.ToLower(exempt))) {
				want, lowered = unverified, true
				note = fmt.Sprintf("no production check (no '## Prod' section): %s lowered to %s", doneSt, unverified)
			}
			list := string(t.List.ID)
			if list == "" {
				list = cfg.Get("list")
			}
			switch Code(c.StatusValid(list, want)) {
			case OK:
				setto, shown = want, want
			case InvalidStatus:
				note = fmt.Sprintf("status '%s' does not exist in the task's list — it stays '%s'", want, now)
			default:
				return Unavailable
			}
		}
	}
	found, err := c.HasComment(task, s.marker, true)
	if err != nil {
		return Unavailable
	}
	if !found {
		if c.PostComment(task, s.reportComment(shown, note), s.marker) != nil {
			return Unavailable
		}
	}
	if setto != "" {
		if c.SetStatus(t, setto) != nil {
			return Unavailable
		}
	}
	msg := "applied " + s.front + "/" + s.drone + " " + task + ": comment"
	if setto != "" {
		msg += ", status " + now + " -> " + setto
	}
	if note != "" {
		msg += " (" + note + ")"
	}
	s.log("%s", msg)
	if want != "" && setto == "" && want != now && !cfg.StatusIs(now, "closed") {
		return s.refuse(fmt.Sprintf("status '%s' does not exist for %s", want, task), "The comment is on the task. Set the status by hand: hc-hive ct set "+task+" --status <s>")
	}
	s.outcome = task + " → " + shown + " ✓"
	if lowered {
		s.outcome = task + " → " + shown + " ✓ (no ## Prod)"
		s.letter(s.front, "CLICKUP "+s.drone+" "+task+": "+doneSt+" lowered to "+unverified, "report: "+s.report+`
The report proposes '`+doneSt+`' without a '## Prod' section (what was checked in production after the deploy).
Once production is checked: hc-hive ct set `+task+` --status `+doneSt+` --comment "<what was checked>"`)
	}
	return OK
}

// reportComment is the comment a report leaves on its task: a TL;DR, not the report. The drone's
// comment from the ClickUp section is the TL;DR; without one, the Result section.
func (s *syncRun) reportComment(shown, note string) string {
	st := or(s.rstatus, "?")
	text := "🤖 [drone " + s.drone + ", front " + s.front + "] STATUS: " + st + " → " + shown
	tl := ""
	if s.comment != "" {
		tl = tldr(s.comment)
	} else {
		tl = tldr(reportSection(s.text, "Result"))
	}
	if tl != "" {
		text += "\n" + tl
	}
	for _, pr := range s.prs {
		if pr != "" {
			text += "\nPR: " + pr
		}
	}
	if s.branch != "" {
		text += "\nbranch: " + s.branch
	}
	if note != "" {
		text += "\n⚠ " + note
	}
	where := s.report
	if s.archive != "" {
		// The coordinator keeps every report at HIVE_REPORT_ARCHIVE once the drone is killed: the
		// comment names that lasting path, and the live one for the time before.
		arch := strings.NewReplacer("{hive}", s.p.HiveDir, "{front}", s.front, "{drone}", s.drone).Replace(s.archive)
		where = arch + " (until archived: " + s.report + ")"
	}
	return text + "\n\nreport: " + where + "\n" + s.marker
}

// tldr is text without its leading blank lines, at most TLDRMax characters: a longer one is cut at
// the end of a paragraph, else of a sentence (when that keeps enough of it), else of a word, and
// ends with ' …'.
func tldr(text string) string {
	lines := strings.Split(text, "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	t := strings.TrimRight(strings.Join(lines, "\n"), "\n")
	if utf8.RuneCountInString(t) <= TLDRMax {
		return t
	}
	cut := string([]rune(t)[:TLDRMax])
	runes := func(s string) int { return utf8.RuneCountInString(s) }
	p := cut
	if i := strings.LastIndex(cut, "\n\n"); i >= 0 {
		p = cut[:i]
	}
	if p == cut || runes(p) < TLDRMax/2 {
		p = cut
		// the last [.!?] followed by white space
		end := -1
		for i := len(cut) - 1; i > 0; i-- {
			r, _ := utf8.DecodeLastRuneInString(cut[:i])
			if (r == '.' || r == '!' || r == '?') && isSpaceByte(cut[i]) {
				end = i
				break
			}
		}
		if end >= 0 && runes(cut[:end-1]) >= TLDRMax/3 {
			p = cut[:end]
		} else if i := strings.LastIndexFunc(cut, unicode.IsSpace); i >= 0 {
			p = cut[:i]
		}
	}
	return strings.TrimRightFunc(p, unicode.IsSpace) + " …"
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

// decisionInfo tells the coordinator of a decision's front, once, of each decision the owner set to
// decision_status_info (wants it described better) since the last run. One read of the decision
// list's open tasks a run; a letter that fails is tried again on the next run. A decision that
// leaves the status drops out of clickup/decision-info.state, so landing there again is a new
// letter (one that goes there and back between two runs is not seen).
func (s *syncRun) decisionInfo() {
	cfg, c := s.cfg, s.c
	dl, info := cfg.Get("decision_list"), cfg.First("decision_status_info")
	if dl == "" || info == "" {
		return
	}
	var b []byte
	err := c.Ready()
	if err == nil {
		b, err = c.Call("GET", "/list/"+dl+"/task?subtasks=true", nil)
	}
	var page struct {
		Tasks []*Task `json:"tasks"`
	}
	if err != nil || json.Unmarshal(b, &page) != nil {
		s.log("decisions not read — ClickUp unavailable")
		return
	}
	statePath := filepath.Join(cfg.Dir, "decision-info.state")
	var keep []string
	for _, t := range page.Tasks {
		if t.StatusLow() != info {
			continue
		}
		front := "default"
		if f := t.Short(cfg, "front"); len(f) > 0 {
			front = f[0]
		}
		num := ""
		if n, ok := Dnum(t.Name); ok {
			num = "D-" + strconv.Itoa(n)
		}
		q := oneLine(Dquestion(t.Name))
		ref := or(num, t.ID)
		if hasLine(statePath, t.ID) {
			keep = append(keep, t.ID)
			continue
		}
		numSp := ""
		if num != "" {
			numSp = num + " "
		}
		body := numSp + "https://app.clickup.com/t/" + t.ID + "\nQuestion: " + q + "\nThe owner set it to '" + info + "': describe it better (what is asked, the options, what each one costs), then:\nhc-hive ct decision info " + ref +
			" --add @FILE (appended to the description as a section; --desc FILE rewrites it whole)\nThe owner may answer it right away all the same: hc-hive ct decision answer " + ref + ` --comment "the answer"`
		if s.letter(front, "DECISION "+ref+" needs more info: "+q, body) {
			keep = append(keep, t.ID)
			s.log("decision %s %s needs more info: coordinator told", front, ref)
		} else {
			s.log("decision %s %s needs more info: the letter failed — will retry", front, ref)
		}
	}
	text := ""
	for _, id := range keep {
		text += id + "\n"
	}
	if s.dry != nil {
		return
	}
	if os.WriteFile(statePath+".new", []byte(text), 0o644) == nil {
		os.Rename(statePath+".new", statePath)
	}
}

var dnumRE = regexp.MustCompile(`^D-([1-9][0-9]*) `)

// Dnum is a decision's number: the n of 'D-<n> ' in front of its name.
func Dnum(name string) (int, bool) {
	m := dnumRE.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// Dquestion is a decision's name without its number.
func Dquestion(name string) string { return dnumRE.ReplaceAllString(name, "") }

// --- line files: sync.state, sync.failed, sync.retry -------------------------------------------

// add puts a line in one of the run's line files; a dry run prints it.
func (s *syncRun) add(path, line string) {
	if s.dry != nil {
		fmt.Fprintf(s.dry, "%s: + %s\n", filepath.Base(path), line)
		return
	}
	addLine(path, line)
}

// drop takes a line out of one of the run's line files; a dry run prints it.
func (s *syncRun) drop(path, line string) {
	if s.dry != nil {
		if hasLine(path, line) {
			fmt.Fprintf(s.dry, "%s: - %s\n", filepath.Base(path), line)
		}
		return
	}
	dropLine(path, line)
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

func touch(path string) {
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		f.Close()
	}
}

func hasLine(path, line string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		if l == line {
			return true
		}
	}
	return false
}

func addLine(path, line string) {
	if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}

func dropLine(path, line string) {
	b, err := os.ReadFile(path)
	if err != nil || !hasLine(path, line) {
		return
	}
	var keep []string
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if l != line {
			keep = append(keep, l)
		}
	}
	text := strings.Join(keep, "\n")
	if text != "" {
		text += "\n"
	}
	if os.WriteFile(path+".tmp", []byte(text), 0o644) == nil {
		os.Rename(path+".tmp", path)
	}
}
