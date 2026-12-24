// Command host stands in for hc-hive in tests/clickup: it runs the plugins of HIVE_DIR as hc-hive does, with
// the same code (internal/plugin), but its drones are files. A drone lives while $FAKE_PANES/<pane_id>.status
// exists, which holds its status. hc-hive itself with the plugin is tested in tests/hc-hive.
//
//	host [--front F] task <drone> <brief file>    the gate, the brief, its boundaries, task.assigned
//	host move <drone> <front>                     a dead drone's files, and drone.moved
//	host turn                                     the end of $HIVE_DRONE's turn: drone.turn_ended, then the letter
//	host send <to> <subject> [--body T], state --json, plugin run <plugin> <job>, ct …
package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

type host struct {
	plugin.Host // an external plugin never asks it for anything
	cfg         *config.Config
	m           paths.Machine
	front       paths.Front
	reg         *plugin.Registry
}

func main() {
	args := os.Args[1:]
	if len(args) > 1 && args[0] == "--front" {
		os.Setenv("HIVE_FRONT", args[1])
		args = args[2:]
	}
	cfg, err := config.Load()
	if err != nil || len(args) == 0 {
		fail(2, "usage: host <command> … (%v)", err)
	}
	h := &host{cfg: cfg, m: paths.NewMachine(cfg)}
	h.front = h.m.Front(os.Getenv("HIVE_FRONT"))
	exe, _ := os.Executable()
	h.reg = plugin.Load(cfg, h, exe)
	ctx := context.Background()
	switch {
	case args[0] == "task" && len(args) == 3:
		h.task(ctx, args[1], args[2])
	case args[0] == "move" && len(args) == 3:
		h.move(ctx, args[1], args[2])
	case args[0] == "turn":
		h.turn(ctx, os.Getenv("HIVE_DRONE"))
	case args[0] == "send" && len(args) >= 3:
		body := ""
		if len(args) == 5 && args[3] == "--body" {
			body = args[4]
		}
		h.send(os.Getenv("HIVE_DRONE"), args[1], "msg", args[2], body)
	case args[0] == "state":
		b, err := json.Marshal(h.state())
		if err != nil {
			fail(1, "%v", err)
		}
		fmt.Printf("%s\n", b)
	case args[0] == "plugin" && len(args) == 4 && args[1] == "run":
		var je *plugin.JobError
		switch err := h.reg.RunJob(ctx, args[2], args[3]); {
		case errors.Is(err, plugin.ErrJobBusy):
			fmt.Fprintf(os.Stderr, "plugin run: %s %s is still running — this run skipped\n", args[2], args[3])
		case errors.As(err, &je):
			fail(je.Code, "%s", je.Msg)
		case err != nil:
			fail(1, "%v", err)
		}
	default:
		h.command(args)
	}
}

func fail(code int, format string, a ...any) {
	fmt.Fprintf(os.Stderr, "hive: "+format+"\n", a...)
	os.Exit(code)
}

// command runs a plugin's own command (ct …).
func (h *host) command(args []string) {
	root := &cobra.Command{Use: "host", SilenceErrors: true, SilenceUsage: true}
	for _, p := range h.reg.Plugins() {
		if c, ok := p.(plugin.Commander); ok {
			root.AddCommand(c.Commands(h)...)
		}
	}
	root.SetArgs(args)
	var code plugin.ExitCode
	switch err := root.Execute(); {
	case errors.As(err, &code):
		os.Exit(int(code))
	case err != nil:
		fail(2, "%v", err)
	}
}

func (h *host) task(ctx context.Context, name, file string) {
	text, err := os.ReadFile(file)
	if err != nil {
		fail(1, "%v", err)
	}
	v := brief.VocabularyFrom(h.cfg)
	in := plugin.BriefIn{Drone: name, Front: h.front.Label(), Brief: string(text), Rules: v.Names(text), Meta: plugin.DroneOf(h.front, name).Meta}
	if in.Rules == nil {
		in.Rules = []string{}
	}
	verdict := h.reg.Gate(ctx, in)
	if verdict.Refusal != "" {
		fail(1, "brief refused: %s", verdict.Refusal)
	}
	for _, w := range verdict.Warnings {
		fmt.Fprintf(os.Stderr, "task: warning — %s\n", w)
	}
	text, _, err = v.Expand(text, h.m.Rules)
	if err != nil {
		fail(1, "brief refused: %v", err)
	}
	dir := h.front.DroneDir(name)
	text = append(text, brief.ReportProtocol(dir, "")+brief.Extra(dir, verdict.ReportProtocol)...)
	os.Remove(filepath.Join(dir, "report.md"))
	path := filepath.Join(dir, "brief.md")
	if err := os.WriteFile(path, text, 0o666); err != nil {
		fail(1, "%v", err)
	}
	meta, tracked := map[string]string{}, false
	for _, kv := range verdict.Meta {
		meta[kv[0]] = kv[1]
		tracked = tracked || kv[0] == "clickup_task"
	}
	if _, err := os.Stat(filepath.Join(h.m.Dir, "clickup", "config")); err == nil && !tracked {
		meta = map[string]string{"clickup_task": "", "modules": "", "impact": ""}
	}
	var flat []string
	for k, v := range meta {
		flat = append(flat, k, v)
	}
	if err := drone.SetMeta(drone.MetaPath(h.front, name), flat...); err != nil {
		fail(1, "%v", err)
	}
	h.reg.Emit(ctx, plugin.NewDroneEvent(hiveplugin.EventTaskAssigned, h.front, name,
		map[string]any{"brief": path, "title": brief.Title(text)}), os.Stderr)
}

func (h *host) move(ctx context.Context, name, to string) {
	dst := h.m.Front(to)
	os.MkdirAll(dst.Drones, 0o777)
	if err := os.Rename(h.front.DroneDir(name), dst.DroneDir(name)); err != nil {
		fail(1, "%v", err)
	}
	h.reg.Emit(ctx, plugin.NewDroneEvent(hiveplugin.EventDroneMoved, dst, name,
		map[string]any{"from": h.front.Label(), "to": dst.Label(), "live": false}), os.Stderr)
}

func (h *host) turn(ctx context.Context, name string) {
	r := plugin.ReportOf(h.front, name)
	subject := "turn ended (report: " + r.Status
	notes := h.reg.Emit(ctx, plugin.NewDroneEvent(hiveplugin.EventTurnEnded, h.front, name,
		map[string]any{"kind": "done", "subject": subject + ")"}), os.Stderr)
	h.send(name, "coord", "done", strings.Join(append([]string{subject}, notes...), ", ")+")", "report: "+r.Path)
}

func (h *host) send(from, to, kind, subject, body string) {
	if _, err := mail.Put(h.front.Mailbox(to), mail.Letter{From: from, To: to, Kind: kind, Subject: subject, Body: body}); err != nil {
		fail(1, "send: %v", err)
	}
}

func (h *host) state() hiveplugin.Swarm {
	s := hiveplugin.Swarm{Protocol: hiveplugin.Protocol, Dir: h.m.Dir, HerdrReachable: true}
	for _, fn := range h.m.FrontNames() {
		f := h.m.Front(fn)
		fs := hiveplugin.FrontState{Name: f.Label(), Dir: f.Dir, Drones: []hiveplugin.DroneState{}}
		for _, n := range drone.Names(f) {
			ds := hiveplugin.DroneState{Drone: plugin.DroneOf(f, n), Status: "dead", Report: plugin.ReportOf(f, n)}
			if pane, _ := ds.Meta["pane_id"].(string); pane != "" {
				if b, err := os.ReadFile(filepath.Join(os.Getenv("FAKE_PANES"), pane+".status")); err == nil {
					ds.Status = strings.TrimSpace(string(b))
				}
			}
			p := filepath.Join(ds.Dir, "brief.md")
			if fi, err := os.Stat(p); err == nil {
				b, _ := os.ReadFile(p)
				ds.Brief = &hiveplugin.File{Path: p, Mtime: fi.ModTime().Truncate(time.Second).Unix(), Title: brief.Title(b)}
			}
			fs.Drones = append(fs.Drones, ds)
		}
		s.Fronts = append(s.Fronts, fs)
	}
	return s
}
