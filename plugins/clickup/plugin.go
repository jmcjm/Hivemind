package clickup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Version of the plugin, set at build time.
var Version = "dev"

// Plugin is hive-clickup: the brief gate, the events, the sync job and the ct command.
type Plugin struct {
	HiveDir string
	Stdout  io.Writer
	Stderr  io.Writer
	Getenv  func(string) string
	// State reads the swarm (hc-hive state --json); Send mails through hc-hive send.
	State func(ctx context.Context) (*hiveplugin.Swarm, error)
	Send  func(ctx context.Context, from, front, to, subject, body string) error
	// NewClient makes the API client (tests shorten its waits).
	NewClient func(cfg *Config) *Client
}

// New is the plugin as hc-hive runs it: the environment hc-hive gives every op, hc-hive state and hc-hive send
// through HIVE_BIN.
func New() *Plugin {
	dir := os.Getenv("HIVE_DIR")
	if dir == "" {
		dir = filepath.Join(os.Getenv("HOME"), ".hc-hive")
	}
	return &Plugin{
		HiveDir: dir, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv,
		State: func(ctx context.Context) (*hiveplugin.Swarm, error) {
			s, err := hiveplugin.State(ctx)
			if err != nil {
				return nil, err
			}
			return &s, nil
		},
		Send:      hiveplugin.Send,
		NewClient: NewClient,
	}
}

func (p *Plugin) client(cfg *Config) *Client {
	if p.NewClient != nil {
		return p.NewClient(cfg)
	}
	return NewClient(cfg)
}

// Manifest is what hive-clickup offers.
func Manifest() hiveplugin.Manifest {
	return hiveplugin.Manifest{
		Protocol:     hiveplugin.Protocol,
		Name:         "clickup",
		Version:      Version,
		Capabilities: []string{hiveplugin.CapCommand, hiveplugin.CapGate, hiveplugin.CapEvent, hiveplugin.CapJob, hiveplugin.CapText},
		Commands:     []string{"ct"},
		Jobs:         []hiveplugin.Job{{Name: "sync", Calendar: []string{"*:0/15"}, Timeout: "10m"}},
		Events:       []string{hiveplugin.EventTaskAssigned, hiveplugin.EventTurnEnded, hiveplugin.EventDroneMoved, hiveplugin.EventDroneRenamed},
		TextSlots:    []string{hiveplugin.SlotCreed},
		MailLabels:   map[string]string{"CLICKUP": "CLICKUP", "DECISION": "DECISION"},
		// The gate has GateBudget for ClickUp and a moment for the token and hc-hive state; a turn's
		// sync waits for the lock the way drone-ping's timeout 120 let it.
		Timeouts: hiveplugin.Timeouts{Gate: "15s", Event: "120s"},
	}
}

// Serve is the plugin as hiveplugin.Serve runs it.
func (p *Plugin) Serve() hiveplugin.Plugin {
	return hiveplugin.Plugin{
		Manifest:   Manifest(),
		Command:    p.Command,
		CheckBrief: p.CheckBrief,
		Handle:     p.Handle,
		RunJob:     p.RunJob,
		Text:       p.Text,
	}
}

// Handle answers the events: task.assigned makes the start writes, drone.turn_ended applies the
// report (the sync) and names the outcome in the turn letter, drone.moved hands the task to the
// drone's new front.
func (p *Plugin) Handle(ctx context.Context, ev hiveplugin.Event) (out hiveplugin.EventReply, err error) {
	if !Enabled(p.HiveDir) || ev.Drone == nil {
		return out, nil
	}
	task := metaStr(ev.Drone.Meta, "clickup_task")
	var warn strings.Builder
	defer func() { out.Warning = strings.TrimRight(warn.String(), "\n") }()
	switch ev.Event {
	case hiveplugin.EventTaskAssigned:
		front := ev.Drone.Front
		if front == "" {
			front = "default"
		}
		rec, ok := p.takeGateRecord(front, ev.Drone.Name)
		if task == "" {
			return out, nil // an untracked brief
		}
		cfg, err := LoadConfig(p.HiveDir)
		if err != nil {
			say(&warn, "%v — the start writes of %s are not made", err, task)
			return out, nil
		}
		title, _ := ev.Data["title"].(string)
		brief, _ := ev.Data["brief"].(string)
		fresh := ok && time.Since(time.Unix(rec.At, 0)) <= gateRecordMaxAge
		if fresh && rec.Task == task && rec.Modules == metaStr(ev.Drone.Meta, "modules") && rec.Impact == metaStr(ev.Drone.Meta, "impact") {
			p.Started(ctx, cfg, rec, title, &warn)
			return out, nil
		}
		// The gate's record and the meta disagree, or the record is lost. The installed brief says
		// which of the two is this brief's: the meta is stale when its write failed, the record when
		// it could not be written (another brief's is left over).
		briefTask := ""
		if b, err := os.ReadFile(brief); err == nil && brief != "" {
			briefTask = BriefTask(string(b))
		}
		switch {
		case briefTask != "" && fresh && rec.Task == briefTask:
			// The record is what the gate checked for this very brief; the meta is stale (its
			// task, or its modules and impact on a re-brief of the same task, failed to land).
			if task != briefTask {
				say(&warn, "meta.json names %s, not this brief's task %s — the start writes follow the gate's record", task, rec.Task)
			}
			p.Started(ctx, cfg, rec, title, &warn)
		case briefTask != "" && briefTask == task:
			// The start writes go to the queue as the meta and the brief give them.
			r := startRecord{Drone: ev.Drone.Name, Front: front, Task: task, Title: title,
				Modules: metaStr(ev.Drone.Meta, "modules"), Impact: metaStr(ev.Drone.Meta, "impact"),
				Settled: p.settledOffline(ctx, cfg, front, ev.Drone.Name, task, brief)}
			if err := queueStart(cfg, r); err != nil {
				say(&warn, "could not queue the start writes of %s: %v", task, err)
			} else {
				say(&warn, "the gate's record of this brief is missing — clickup-sync makes the start writes of %s", task)
			}
		default:
			say(&warn, "the start writes of %s are not made: its gate did not check this brief", task)
		}
		return out, nil
	case hiveplugin.EventTurnEnded:
		if ev.Report == nil || !ev.Report.Exists || task == "" {
			return out, nil
		}
		if kind, _ := ev.Data["kind"].(string); kind != "" && kind != "done" {
			return out, nil
		}
		out.Note = "ClickUp " + p.turnSync(ctx, ev.Drone.Dir, ev.Report.Mtime)
	case hiveplugin.EventDroneMoved:
		from, _ := ev.Data["from"].(string)
		to, _ := ev.Data["to"].(string)
		p.reportMoved(p.droneDir(from, ev.Drone.Name), p.droneDir(to, ev.Drone.Name), &warn)
		if task == "" {
			return out, nil
		}
		if err := p.moveTask(task, ev.Drone.Name, from, to); err != nil {
			fmt.Fprintf(&warn, "move: warning — ClickUp task %s still belongs to front %s: hc-hive --front %s ct set %s --front %s\n", task, from, to, task, to)
		}
	case hiveplugin.EventDroneRenamed:
		if old, _ := ev.Data["old"].(string); old != "" {
			p.reportMoved(p.droneDir(ev.Drone.Front, old), p.droneDir(ev.Drone.Front, ev.Drone.Name), &warn)
		}
	}
	return out, nil
}

// droneDir is where a drone's files are, spelled as the sync's glob spells it.
func (p *Plugin) droneDir(front, name string) string {
	if front == "" || front == "default" {
		return filepath.Join(p.HiveDir, "drones", name)
	}
	return filepath.Join(p.HiveDir, "fronts", front, "drones", name)
}

// reportMoved tells the sync's records that the drone directory old is now at dir. They go by the report's
// path: a report they do not know is applied again, and takes the task back to the status it proposed.
func (p *Plugin) reportMoved(old, dir string, warn io.Writer) {
	cfg, err := LoadConfig(p.HiveDir)
	if err != nil || !exists(filepath.Join(cfg.Dir, "sync.state")) {
		return // no sync runs, or none has yet
	}
	unlock, err := lock.Flock(filepath.Join(cfg.Dir, "sync.lock"), time.Minute)
	if err != nil {
		say(warn, "clickup-sync is busy, so it may apply the report of %s once more", filepath.Base(dir))
		return
	}
	defer unlock()
	was, is := filepath.Join(old, "report.md")+" ", filepath.Join(dir, "report.md")+" "
	for _, n := range []string{"sync.state", "sync.failed", "sync.retry"} {
		path := filepath.Join(cfg.Dir, n)
		b, _ := os.ReadFile(path)
		for _, l := range strings.Split(string(b), "\n") {
			if stamp, ok := strings.CutPrefix(l, was); ok {
				addLine(path, is+stamp)
				dropLine(path, l)
			}
		}
	}
}

// settledOffline are the collisions a brief's 'Collision checked' lines settle, counted on the task
// cache and the drones at work as the gate counted them, without ClickUp: what the gate's record
// would have held. A line that settles no collision counted now is left out.
func (p *Plugin) settledOffline(ctx context.Context, cfg *Config, front, drone, task, briefPath string) string {
	b, err := os.ReadFile(briefPath)
	if err != nil || briefPath == "" {
		return ""
	}
	h, err := cfg.ReadHeader(string(b))
	if err != nil || len(h.Checked) == 0 {
		return ""
	}
	var claims []Claim
	if p.State != nil {
		if sw, err := p.State(ctx); err == nil {
			claims = Claims(sw, front, drone)
		}
	}
	col := cfg.Collisions(p.client(cfg).Registry().Rows(), claims, task, h.Want(), false)
	var out []Settled
	for _, line := range h.Checked {
		id, reason := splitChecked(line)
		if reason == "" {
			continue
		}
		for _, x := range col {
			if x.ID == id {
				out = append(out, Settled{id, reason, x.Shared})
				break
			}
		}
	}
	return settledText(out)
}

// moveTask hands a moved drone's task to its new front, with a comment saying so.
func (p *Plugin) moveTask(task, drone, from, to string) error {
	cfg, err := LoadConfig(p.HiveDir)
	if err != nil {
		return err
	}
	c := p.client(cfg)
	if err := c.Ready(); err != nil {
		return err
	}
	tag, err := cfg.FrontTag(to)
	if err != nil {
		return err
	}
	t, _, err := c.GetTask(task)
	if err != nil {
		return err
	}
	return c.SetFront(t, tag, fmt.Sprintf("hc-hive move %s (front %s -> %s)", drone, from, to))
}

// turnSync runs the sync once a drone ended a turn and returns the outcome it recorded for the
// report of that mtime ("<task> → <status> ✓", "✗ <why>"), "sync pending" without one: another sync
// held the lock past the turn's time, or ClickUp did not answer in it.
func (p *Plugin) turnSync(ctx context.Context, droneDir string, mtime int64) string {
	ctx, cancel := context.WithTimeout(ctx, 110*time.Second)
	defer cancel()
	p.Sync(ctx)
	if b, err := os.ReadFile(filepath.Join(droneDir, ".clickup-sync")); err == nil {
		m, outcome, ok := strings.Cut(strings.TrimRight(string(b), "\n"), "\t")
		if ok && m == fmt.Sprint(mtime) {
			return outcome
		}
	}
	return "sync pending"
}

// RunJob runs the sync, the plugin's one job.
func (p *Plugin) RunJob(ctx context.Context, job string) error {
	if job != "sync" {
		return fmt.Errorf("no job %s", job)
	}
	return p.Sync(ctx)
}
