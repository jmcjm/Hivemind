package clickup

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	// State reads the swarm (hive state --json); Send mails through hive send.
	State func(ctx context.Context) (*hiveplugin.Swarm, error)
	Send  func(ctx context.Context, from, front, to, subject, body string) error
	// NewClient makes the API client (tests shorten its waits).
	NewClient func(cfg *Config) *Client
}

// New is the plugin as hive runs it: the environment hive gives every op, hive state and hive send
// through HIVE_BIN.
func New() *Plugin {
	dir := os.Getenv("HIVE_DIR")
	if dir == "" {
		dir = filepath.Join(os.Getenv("HOME"), ".herdr-hive")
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
		Capabilities: []string{hiveplugin.CapCommand, hiveplugin.CapGate, hiveplugin.CapEvent, hiveplugin.CapJob},
		Commands:     []string{"ct"},
		Jobs:         []hiveplugin.Job{{Name: "sync", Calendar: []string{"*:0/15"}, Timeout: "10m"}},
		Events:       []string{hiveplugin.EventTaskAssigned, hiveplugin.EventTurnEnded, hiveplugin.EventDroneMoved},
		MailLabels:   map[string]string{"CLICKUP": "CLICKUP", "DECISION": "DECISION"},
		// The gate has GateBudget for ClickUp and a moment for the token and hive state; a turn's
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
		if !ok || rec.Task != task || rec.Modules != metaStr(ev.Drone.Meta, "modules") ||
			rec.Impact != metaStr(ev.Drone.Meta, "impact") || time.Since(time.Unix(rec.At, 0)) > gateRecordMaxAge {
			say(&warn, "the start writes of %s are not made: its gate did not check this brief", task)
			return out, nil
		}
		title, _ := ev.Data["title"].(string)
		p.Started(ctx, cfg, rec, title, &warn)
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
		if task == "" {
			return out, nil
		}
		if err := p.moveTask(task, ev.Drone.Name, from, to); err != nil {
			fmt.Fprintf(&warn, "move: warning — ClickUp task %s still belongs to front %s: hive --front %s ct set %s --front %s\n", task, from, to, task, to)
		}
	}
	return out, nil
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
	return c.SetFront(t, tag, fmt.Sprintf("hive move %s (front %s -> %s)", drone, from, to))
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
