package clickup

// Tests of the follow-ups to the review of the Go plugin (PR #57).

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/clickupfake"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// letter is one letter the plugin sent.
type letter struct{ front, subject string }

// followWorld is a parity world with a plugin around it: its letters are kept, hc-hive state answers
// with state (an empty swarm by default) and its clients speak to base.
type followWorld struct {
	*parityWorld
	p       *Plugin
	letters []letter
	state   func() (*hiveplugin.Swarm, error)
	base    string
}

func newFollowWorld(t *testing.T) *followWorld {
	t.Helper()
	w := &followWorld{parityWorld: newParityWorld(t)}
	srv := httptest.NewServer(clickupfake.New(w.fake))
	t.Cleanup(srv.Close)
	w.base = srv.URL + clickupfake.Prefix
	w.state = func() (*hiveplugin.Swarm, error) { return &hiveplugin.Swarm{HerdrReachable: true}, nil }
	var stderr bytes.Buffer
	w.p = &Plugin{
		HiveDir: w.hive, Stdout: &bytes.Buffer{}, Stderr: &stderr,
		Getenv: func(string) string { return "" },
		State:  func(context.Context) (*hiveplugin.Swarm, error) { return w.state() },
		Send: func(_ context.Context, _, front, _, subject, _ string) error {
			w.letters = append(w.letters, letter{front, subject})
			return nil
		},
		NewClient: func(cfg *Config) *Client {
			c := NewClient(cfg)
			c.Base = w.base
			c.sleep = func(time.Duration) {}
			return c
		},
	}
	return w
}

// task puts a task in the fake: in the default front, area other, module cache.
func (w *followWorld) task(t *testing.T, id, status string) {
	t.Helper()
	typ := "custom"
	switch status {
	case "backlog":
		typ = "open"
	case "done":
		typ = "closed"
	}
	writeFile(t, filepath.Join(w.fake, "tasks", id+".json"),
		`{"id":"`+id+`","name":"task `+id+`","status":{"status":"`+status+`","type":"`+typ+`"},`+
			`"tags":[{"name":"front-default"},{"name":"area-other"},{"name":"mod-cache"}],`+
			`"list":{"id":"9012345678"},"date_updated":"1000"}`+"\n")
}

// reportReady is a drone of the default front with a report for task id that proposes 'in
// progress', past the sync's first run (sync.state exists).
func (w *followWorld) reportReady(t *testing.T, drone, id string) string {
	t.Helper()
	dir := filepath.Join(w.hive, "drones", drone)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "meta.json"), `{"clickup_task":"`+id+`"}`+"\n")
	writeFile(t, filepath.Join(dir, "report.md"), "STATUS: DONE\n## Result\nwork done\n## ClickUp\ntask: "+id+"\nstatus: in progress\ncomment: the cache is faster\n")
	writeFile(t, filepath.Join(w.hive, "clickup", "sync.state"), "")
	return dir
}

// A sync whose context ended (the turn's time, the job's timeout) fails every later call as
// Unavailable: that is no ClickUp outage, so no letter goes out and no report is marked for retry.
func TestSyncCutShortSendsNoLetter(t *testing.T) {
	w := newFollowWorld(t)
	w.task(t, "tq1", "backlog")
	dir := w.reportReady(t, "d1", "tq1")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := w.p.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if len(w.letters) != 0 {
		t.Errorf("letters: %v, want none", w.letters)
	}
	if b, _ := os.ReadFile(filepath.Join(w.hive, "clickup", "sync.retry")); len(b) != 0 {
		t.Errorf("sync.retry: %q, want empty", b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".clickup-sync")); err == nil {
		t.Errorf(".clickup-sync written by a sync that was cut short")
	}
	if b, _ := os.ReadFile(filepath.Join(w.hive, "clickup", "sync.log")); !strings.Contains(string(b), "sync cut short") {
		t.Errorf("sync.log does not say the sync was cut short: %q", b)
	}
}

// A failed 'hc-hive state' is never passed over in silence: with ClickUp up the gate warns that the
// drones at work were not counted; with ClickUp down as well nothing current is left to count
// collisions on, and the brief is refused.
func TestGateFailedStateIsNotSilent(t *testing.T) {
	brief := "# work\nClickUp: tq1001\nModules: cache\nImpact: none\n"
	for _, tc := range []struct {
		name, verdict string
		down          bool
	}{
		{"ClickUp up: a warning", hiveplugin.VerdictWarn, false},
		{"ClickUp down too: refused", hiveplugin.VerdictRefuse, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newFollowWorld(t)
			w.task(t, "tq1001", "backlog")
			if tc.down {
				w.base = "http://127.0.0.1:1" + clickupfake.Prefix
			}
			w.state = func() (*hiveplugin.Swarm, error) { return nil, errors.New("hc-hive state: exit status 1") }
			v, err := w.p.CheckBrief(context.Background(), hiveplugin.BriefCheck{Drone: "d1", Front: "default", Brief: brief})
			if err != nil {
				t.Fatal(err)
			}
			if v.Verdict != tc.verdict || !strings.Contains(v.Message, "the drones at work cannot be read") {
				t.Errorf("verdict %s %q, want %s naming the failed hc-hive state", v.Verdict, v.Message, tc.verdict)
			}
		})
	}
}

// Without the gate's record (it could not be written, or it is another brief's) the start writes
// are queued for the sync as the meta and the brief give them, not dropped.
func TestStartWritesQueuedWithoutGateRecord(t *testing.T) {
	w := newFollowWorld(t)
	writeFile(t, filepath.Join(w.hive, "clickup", "registry.tsv"),
		rowHeader+"\ntq2002\tin progress\tdefault\tcache\tother\t\ttask tq2002\t2026-12-01 10:00\n")
	dir := filepath.Join(w.hive, "drones", "d1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(dir, "brief.md")
	writeFile(t, brief, "# work\nClickUp: tq1001\nModules: cache\nImpact: none\nCollision checked: tq2002 — reads the cache only\n")
	ev := hiveplugin.Event{Event: hiveplugin.EventTaskAssigned, Front: "default",
		Drone: &hiveplugin.Drone{Name: "d1", Front: "default", Dir: dir,
			Meta: map[string]any{"clickup_task": "tq1001", "modules": "cache", "impact": ""}},
		Data: map[string]any{"brief": brief, "title": "work"}}

	out, err := w.p.Handle(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	queued, _ := filepath.Glob(filepath.Join(w.hive, "clickup", "starts", "*.json"))
	if len(queued) != 1 {
		t.Fatalf("queued start records: %v, want one (warning: %q)", queued, out.Warning)
	}
	var r startRecord
	b, _ := os.ReadFile(queued[0])
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	want := startRecord{Drone: "d1", Front: "default", Task: "tq1001", Title: "work", Modules: "cache",
		Settled: "tq2002\treads the cache only\tcache\n", At: r.At}
	if r != want || r.At == "" {
		t.Errorf("start record %+v, want %+v", r, want)
	}
}

// The dry run prints the writes the sync would make and makes none: no request but a GET reaches
// ClickUp, no state file changes, no letter goes out.
func TestSyncDryRunWritesNothing(t *testing.T) {
	w := newFollowWorld(t)
	w.task(t, "tq1", "backlog")
	dir := w.reportReady(t, "d1", "tq1")
	before := snapshot(t, w.hive)
	var out bytes.Buffer
	w.p.Stdout = &out

	if rc := w.p.Command(context.Background(), []string{"ct", "sync", "--dry-run"}); rc != 0 {
		t.Fatalf("rc %d, stderr %q", rc, w.p.Stderr.(*bytes.Buffer).String())
	}
	text := out.String()
	for _, s := range []string{"clickup: POST /task/tq1/comment ", "hive-report:d1:", `clickup: PUT /task/tq1 {"status":"in progress"}`,
		"sync.state: + " + filepath.Join(dir, "report.md"), "dry run: 2 ClickUp writes, 0 letters; nothing written"} {
		if !strings.Contains(text, s) {
			t.Errorf("dry run output lacks %q:\n%s", s, text)
		}
	}
	for _, l := range w.requests(t) {
		if l != "" && !strings.HasPrefix(l, "GET ") {
			t.Errorf("a write reached ClickUp: %s", l)
		}
	}
	if after := snapshot(t, w.hive); after != before {
		t.Errorf("files changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if len(w.letters) != 0 {
		t.Errorf("letters: %v, want none", w.letters)
	}
}

// snapshot lists the files under dir with their sizes and mtimes.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var lines []string
	filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		lines = append(lines, fmt.Sprintf("%s %d %s", path, fi.Size(), fi.ModTime()))
		return nil
	})
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// The meta still names the previous brief's task (its write failed) while the gate's fresh record
// names the task this brief does: the start writes follow the record, never the stale meta.
func TestStartWritesFollowTheBriefNotAStaleMeta(t *testing.T) {
	w := newFollowWorld(t)
	dir := filepath.Join(w.hive, "drones", "d1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(dir, "brief.md")
	writeFile(t, brief, "# new\nClickUp: tqnew01\nModules: cache\nImpact: none\n")
	if err := w.p.writeGateRecord(gateRecord{Drone: "d1", Front: "default", Task: "tqnew01", Modules: "cache",
		At: time.Now().Unix(), Deadline: time.Now().Add(GateBudget).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	ev := hiveplugin.Event{Event: hiveplugin.EventTaskAssigned, Front: "default",
		Drone: &hiveplugin.Drone{Name: "d1", Front: "default", Dir: dir,
			Meta: map[string]any{"clickup_task": "tqold01", "modules": "cache", "impact": ""}},
		Data: map[string]any{"brief": brief, "title": "new"}}

	out, err := w.p.Handle(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	queued, _ := filepath.Glob(filepath.Join(w.hive, "clickup", "starts", "*.json"))
	var tasks []string
	for _, f := range queued {
		var r startRecord
		b, _ := os.ReadFile(f)
		json.Unmarshal(b, &r)
		tasks = append(tasks, r.Task)
	}
	if strings.Join(tasks, " ") != "tqnew01" {
		t.Errorf("start writes queued for %v, want [tqnew01] (warning: %q)", tasks, out.Warning)
	}
}

// A dry run prints the very writes the real run then makes, when the run's own writes change what
// it reads later: a start record a dead 'hc-hive task' left under its dot name, and a start and a
// report on one task (the start's status change decides the report's).
func TestSyncDryRunMatchesRealRun(t *testing.T) {
	startRecord := func(t *testing.T, w *followWorld, name, drone, task string, mtime time.Time) {
		dir := filepath.Join(w.hive, "clickup", "starts")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		writeFile(t, path, `{"drone":"`+drone+`","front":"default","task":"`+task+`","title":"work","modules":"cache","impact":"","settled":"","at":"1700000000"}`)
		os.Chtimes(path, mtime, mtime)
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, w *followWorld)
	}{
		{"a dead hc-hive task's dot record", func(t *testing.T, w *followWorld) {
			w.task(t, "tq3", "backlog")
			writeFile(t, filepath.Join(w.hive, "clickup", "sync.state"), "")
			startRecord(t, w, ".start.bbbb", "d3", "tq3", time.Now().Add(-time.Hour))
		}},
		{"a start, then a report proposing the start's status", func(t *testing.T, w *followWorld) {
			w.task(t, "tq1", "backlog")
			w.reportReady(t, "d1", "tq1")
			startRecord(t, w, "1700000000.cccc.json", "d1", "tq1", time.Now())
		}},
		{"a start, then a report proposing the status before it", func(t *testing.T, w *followWorld) {
			w.task(t, "tq1", "backlog")
			dir := w.reportReady(t, "d1", "tq1")
			writeFile(t, filepath.Join(dir, "report.md"), "STATUS: BLOCKED\n## Result\nblocked\n## ClickUp\ntask: tq1\nstatus: backlog\ncomment: blocked on X\n")
			startRecord(t, w, "1700000000.dddd.json", "d1", "tq1", time.Now())
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newFollowWorld(t)
			tc.setup(t, w)
			var out bytes.Buffer
			w.p.Stdout = &out
			if rc := w.p.Command(context.Background(), []string{"ct", "sync", "--dry-run"}); rc != 0 {
				t.Fatalf("rc %d, stderr %q", rc, w.p.Stderr.(*bytes.Buffer).String())
			}
			var dry []string
			for _, l := range strings.Split(out.String(), "\n") {
				if x, ok := strings.CutPrefix(l, "clickup: "); ok {
					dry = append(dry, x)
				}
			}
			if err := w.p.Sync(context.Background()); err != nil {
				t.Fatal(err)
			}
			var real []string
			for _, l := range w.requests(t) {
				if l != "" && !strings.HasPrefix(l, "GET ") {
					real = append(real, strings.TrimRight(l, " "))
				}
			}
			if strings.Join(dry, "\n") != strings.Join(real, "\n") || len(real) == 0 {
				t.Errorf("dry run writes:\n%s\nreal writes:\n%s", strings.Join(dry, "\n"), strings.Join(real, "\n"))
			}
		})
	}
}

// A re-brief of the same task with other modules whose meta write failed: the gate's fresh record
// matches the brief, and the start writes carry its modules, not the stale meta's.
func TestStartWritesFollowTheRecordNotStaleMetaModules(t *testing.T) {
	w := newFollowWorld(t)
	dir := filepath.Join(w.hive, "drones", "d1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	brief := filepath.Join(dir, "brief.md")
	writeFile(t, brief, "# again\nClickUp: tq1001\nModules: api\nImpact: none\n")
	if err := w.p.writeGateRecord(gateRecord{Drone: "d1", Front: "default", Task: "tq1001", Modules: "api",
		At: time.Now().Unix(), Deadline: time.Now().Add(GateBudget).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	ev := hiveplugin.Event{Event: hiveplugin.EventTaskAssigned, Front: "default",
		Drone: &hiveplugin.Drone{Name: "d1", Front: "default", Dir: dir,
			Meta: map[string]any{"clickup_task": "tq1001", "modules": "cache", "impact": ""}},
		Data: map[string]any{"brief": brief, "title": "again"}}

	out, err := w.p.Handle(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	queued, _ := filepath.Glob(filepath.Join(w.hive, "clickup", "starts", "*.json"))
	var mods []string
	for _, f := range queued {
		var r startRecord
		b, _ := os.ReadFile(f)
		json.Unmarshal(b, &r)
		mods = append(mods, r.Modules)
	}
	if strings.Join(mods, " ") != "api" {
		t.Errorf("start writes queued with modules %v, want [api] (warning: %q)", mods, out.Warning)
	}
}
