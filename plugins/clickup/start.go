package clickup

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// startRecord is a brief's start writes, as $HIVE_DIR/clickup/starts/<at>.<x>.json keeps them for
// the sync while ClickUp is down. Every member is a string, as the bash version wrote them; settled
// holds the settled collisions, one 'id\treason\tshared modules' a line.
type startRecord struct {
	Drone   string `json:"drone"`
	Front   string `json:"front"`
	Task    string `json:"task"`
	Title   string `json:"title"`
	Modules string `json:"modules"`
	Impact  string `json:"impact"`
	Settled string `json:"settled"`
	At      string `json:"at"`
}

// StartsDir is the start queue.
func (c *Config) StartsDir() string { return filepath.Join(c.Dir, "starts") }

// Started makes a brief's start writes once hc-hive installed it (event task.assigned): right away
// when ClickUp answered the gate, within what is left of the gate's budget. Those ClickUp fails on,
// or all of them while it is down, go to the start queue for the sync. The record is written under
// a dot name and published in the queue only then: a sync never replays a start this process is
// still making. A process stopped while it makes them (ctx ends: SIGTERM, SIGINT, SIGHUP) lets the
// write under way end, makes no other, and publishes the record; one killed outright leaves the dot
// name, which the sync takes up once it is old. Warns on warn, never fails.
func (p *Plugin) Started(ctx context.Context, cfg *Config, rec gateRecord, title string, warn io.Writer) {
	tmp, queued, err := writeStartRecord(cfg, startRecord{Drone: rec.Drone, Front: rec.Front, Task: rec.Task, Title: title,
		Modules: rec.Modules, Impact: rec.Impact, Settled: rec.Settled})
	queueFail := func() { say(warn, "could not queue the start writes of %s", rec.Task) }
	if err != nil {
		queueFail()
		return
	}
	rc := Unavailable
	c := p.client(cfg)
	c.Deadline = time.UnixMilli(rec.Deadline)
	c.Stop = func() bool { return ctx.Err() != nil }
	if rec.Up {
		task, err := ParseTask([]byte(rec.TaskJSON))
		if err == nil {
			if err = c.Ready(); err == nil {
				rc = c.StartApply(tmp, task, warn)
			}
		}
	}
	why := "ClickUp failed"
	if c.Spent() {
		why = fmt.Sprintf("the %ds budget ran out", int(GateBudget/time.Second))
	}
	if rc != Unavailable {
		os.Remove(tmp)
		return
	}
	if err := os.Rename(tmp, queued); err != nil {
		os.Remove(tmp)
		queueFail()
		return
	}
	if rec.Up {
		say(warn, "%s — clickup-sync retries the start writes of %s", why, rec.Task)
	}
}

// writeStartRecord writes a start record (At set to now) under a dot name in the start queue, where
// the sync does not see it yet, and returns that name and the name that publishes it: oldest first in
// a listing.
func writeStartRecord(cfg *Config, r startRecord) (tmp, queued string, err error) {
	dir := cfg.StartsDir()
	at := time.Now().Unix()
	r.At = strconv.FormatInt(at, 10)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", "", err
	}
	f, err := os.CreateTemp(dir, ".start.")
	if err != nil {
		return "", "", err
	}
	tmp = f.Name()
	suffix := strings.TrimPrefix(filepath.Base(tmp), ".start.")
	queued = filepath.Join(dir, r.At+"."+suffix+".json")
	b, err := json.Marshal(r)
	if err == nil {
		_, err = f.Write(b)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return "", "", err
	}
	return tmp, queued, nil
}

// queueStart puts a brief's start writes straight in the start queue: the sync makes them.
func queueStart(cfg *Config, r startRecord) error {
	tmp, queued, err := writeStartRecord(cfg, r)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, queued); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// StartApply makes the start writes of a start record: the brief's modules the task lacks are
// added to it, an early status moves to status_start, the task gets a start comment (marked
// hive-start:<drone>:<at>: a replay never doubles it) counting the settled collisions on one line,
// and each task collided with gets a comment of its own (marked hive-collision:<drone>:<task>). The
// task is read from ClickUp unless given. OK when done, Unavailable when ClickUp failed on a write
// (worth a retry), 1 when the task cannot be read and 4 when the record is unreadable (nothing to
// retry).
func (c *Client) StartApply(file string, task *Task, warn io.Writer) int {
	var r startRecord
	b, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(b, &r)
	}
	if err != nil || r.Task == "" || r.At == "" {
		say(warn, "unreadable start record %s", file)
		return 4
	}
	rc := OK
	if task == nil {
		task, _, err = c.GetTask(r.Task)
		switch Code(err) {
		case OK:
		case Unavailable:
			return Unavailable
		default:
			say(warn, "task %s cannot be read — its start writes are dropped", r.Task)
			return 1
		}
	}
	fail := func(err error) {
		if Code(err) == Unavailable {
			rc = Unavailable
		}
	}
	var add []string
	for _, m := range strings.FieldsFunc(r.Modules, func(x rune) bool { return x == ',' || isSpace(x) }) {
		if t, err := c.Cfg.Tag("module", m); err == nil {
			add = append(add, t)
		} else {
			say(warn, "%v", err)
		}
	}
	if err := c.TagsChange(task, add, nil); err != nil {
		fail(err)
		say(warn, "could not add the brief's modules to %s", r.Task)
	}
	if c.Cfg.StatusIs(task.StatusLow(), "early") {
		start := c.Cfg.First("status_start")
		if err := c.SetStatus(task, start); err != nil {
			fail(err)
			say(warn, "could not move %s to '%s'", r.Task, start)
		}
	}
	marker := "hive-start:" + r.Drone + ":" + r.At
	// One line however many collisions were settled: the brief keeps each one's reason.
	settled := parseSettled(r.Settled)
	notes := ""
	if len(settled) > 0 {
		var mods []string
		for _, s := range settled {
			for _, m := range strings.Split(s.Shared, ",") {
				if !contains(mods, m) {
					mods = append(mods, m)
				}
			}
		}
		plural := "s"
		if len(settled) == 1 {
			plural = ""
		}
		notes = fmt.Sprintf("\ncollisions checked: %d task%s (modules %s)", len(settled), plural, strings.Join(mods, ", "))
	}
	if c.Spent() || c.stopped() { // the budget is gone: the sync makes the rest, a replay doubles nothing
		return Unavailable
	}
	impact := r.Impact
	if impact == "" {
		impact = "none"
	}
	text := fmt.Sprintf("🤖 drone %s (front %s) start: %s; modules: %s; impact: %s%s\n%s",
		r.Drone, r.Front, r.Title, strings.ReplaceAll(r.Modules, ",", ", "), impact, notes, marker)
	if err := c.CommentOnce(r.Task, text, marker); err != nil {
		fail(err)
		if !c.Spent() && !c.stopped() {
			say(warn, "could not comment on %s", r.Task)
		}
	}
	// The other task gets one note per drone: a brief given again to the same drone adds none.
	for _, s := range settled {
		if c.Spent() || c.stopped() {
			return Unavailable
		}
		m := "hive-collision:" + r.Drone + ":" + r.Task
		text := fmt.Sprintf("🤖 collision checked: drone %s (front %s) on %s works in modules %s of %s as well: %s\n%s",
			r.Drone, r.Front, r.Task, strings.ReplaceAll(s.Shared, ",", ", "), s.ID, s.Reason, m)
		if err := c.CommentOnce(s.ID, text, m); err != nil {
			fail(err)
			if !c.Spent() && !c.stopped() {
				say(warn, "could not comment on %s", s.ID)
			}
		}
	}
	return rc
}
