package hive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// The plugins are today's: external hive-<name> executables speaking pkg/hiveplugin, enabled by
// HIVE_PLUGINS in $HIVE_DIR/hive.conf. hc-hive runs them through the shared registry with
// HIVE_DIR=~/.hc-hive and HIVE_BIN=hc-hive, so their callbacks (`$HIVE_BIN state --json`,
// `$HIVE_BIN --front F send …`) reach hc-hive, and they need no change.

// Plugins is the registry of the enabled plugins, loaded on first use.
func (e *Env) Plugins() *plugin.Registry {
	if e.plugins == nil {
		e.plugins = plugin.Load(e.Cfg, &host{e}, e.Exe)
	}
	return e.plugins
}

// emit hands ev to the plugins that want it; a failure is a warning, never the command's.
func (e *Env) emit(ev string, name string, data map[string]any) []string {
	r := e.Plugins()
	if !r.Subscribed(ev) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), followUpLimit)
	defer cancel()
	return r.Emit(ctx, plugin.NewDroneEvent(ev, e.Front, name, data), e.Err)
}

// slot is a text slot: the site's $HIVE_DIR/text/<slot>.md, then the plugins' texts.
func (e *Env) slot(name, drone string) string {
	if t, ok := e.texts[name]; ok {
		return t
	}
	ctx, cancel := e.ctx()
	defer cancel()
	return e.Plugins().Slot(ctx, e.Machine.Dir, plugin.TextCtx{Slot: name, Drone: drone, Front: e.Front.Label()})
}

// pluginText is what the plugins alone contribute to a slot.
func (e *Env) pluginText(name, drone string) []string {
	ctx, cancel := e.ctx()
	defer cancel()
	return e.Plugins().Text(ctx, plugin.TextCtx{Slot: name, Drone: drone, Front: e.Front.Label()})
}

// ownKeys are the meta.json keys hc-hive writes and reads besides today's hive's (plugin.CoreKey):
// a plugin setting "terminal" would send every later task to another terminal.
var ownKeys = map[string]bool{"role": true, "terminal": true, "core_id": true, "argv": true, "started": true, "task": true, "prompt": true,
	"settings": true, "prompt_id": true, "briefed": true, "machine": true, "machine_id": true, "start_id": true, "revived": true, "former": true}

func coreKey(k string) bool { return ownKeys[k] || plugin.CoreKey(k) }

// host is what hc-hive offers a compiled-in plugin; the external ones call hc-hive back instead.
type host struct{ e *Env }

var _ plugin.Host = (*host)(nil)

func (h *host) Paths() paths.Machine           { return h.e.Machine }
func (h *host) Setting(key, def string) string { return h.e.Cfg.String(key, def) }
func (h *host) Log() *slog.Logger              { return slog.New(slog.NewTextHandler(os.Stderr, nil)) }

func (h *host) Send(ctx context.Context, m plugin.Mail) error {
	e := *h.e
	e.Out, e.Err = io.Discard, io.Discard
	if err := e.UseFront(paths.Label(m.Front), true, false); err != nil {
		return err
	}
	return e.send(m.From, m.To, m.Subject, m.Body, m.Kind)
}

func (h *host) State(ctx context.Context) (plugin.Swarm, error) { return h.e.State(ctx), nil }

func (h *host) MetaSet(front, name string, kv map[string]string) error {
	f := h.e.Machine.Front(front)
	if !drone.ValidName(name) || !drone.Exists(f, name) {
		return errors.New("unknown drone " + name)
	}
	var flat []string
	for k, v := range kv {
		if coreKey(k) {
			return errors.New("meta key " + k + " belongs to hc-hive")
		}
		flat = append(flat, k, v)
	}
	return drone.SetMeta(drone.MetaPath(f, name), flat...)
}

func (h *host) Config(section string) (map[string]string, error) {
	if section == "" || strings.ContainsAny(section, "/.") {
		return nil, errors.New("config section " + section + " rejected")
	}
	b, err := os.ReadFile(filepath.Join(h.e.Machine.Dir, section, "config"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return config.Parse(b, h.e.Machine.Home), nil
}

// State is the swarm as `hive state --json` gives it, filled from the core: a drone's status is
// the state its Claude Code reports (idle, working, blocked, done), dead when its terminal does
// not run, unknown when it is on a machine that does not answer. HerdrReachable keeps its name from the protocol and means "the core answered": when it
// did not, every drone reads as dead and a plugin must not act on that.
func (e *Env) State(ctx context.Context) hiveplugin.Swarm {
	s := hiveplugin.Swarm{Protocol: hiveplugin.Protocol, Dir: e.Machine.Dir, Fronts: []hiveplugin.FrontState{}}
	byAddr := map[string]core.Terminal{}
	var machines []core.Machine
	coreID := ""
	if st, err := e.Core.Status(ctx); err == nil {
		coreID = st.Core.ID
		// Finished terminals too: how a drone's ended tells a kill from a crash.
		if ts, err := e.Core.List(ctx, nil, true); err == nil {
			s.HerdrReachable = true
			for _, t := range ts {
				byAddr[t.Address] = t
			}
		}
		machines, _ = e.Core.Machines(ctx)
	}
	// A terminal address names a terminal only on the core that gave it.
	term := func(sess *Session) (core.Terminal, bool) {
		if sess == nil || sess.CoreID != coreID {
			return core.Terminal{}, false
		}
		t, ok := byAddr[sess.Terminal]
		return t, ok
	}
	status := func(sess *Session) string {
		switch t, ok := term(sess); {
		case ok && sess.remote() && bareShell(t):
			return "dead"
		case ok:
			return state(t)
		case s.HerdrReachable && (unreachable(sess, machines) || sess != nil && sess.starting(e.Now())):
			return "unknown"
		}
		return "dead"
	}
	for _, fn := range e.Machine.FrontNames() {
		f := e.Machine.Front(fn)
		fs := hiveplugin.FrontState{Name: f.Label(), Dir: f.Dir, Description: firstLine(f.Description), Drones: []hiveplugin.DroneState{}}
		if c, err := readSession(filepath.Join(f.Dir, "coord.json")); err == nil && status(c) != "dead" {
			fs.CoordPane = c.Terminal
		}
		for _, n := range drone.Names(f) {
			sess, _ := readSession(filepath.Join(f.DroneDir(n), "meta.json"))
			if sess == nil {
				continue
			}
			ds := hiveplugin.DroneState{Drone: plugin.DroneOf(f, n), Status: status(sess), Report: plugin.ReportOf(f, n)}
			if t, ok := term(sess); ok && !t.Live() && t.Reason == "killed" {
				ds.Killed = true
			}
			bp := filepath.Join(f.DroneDir(n), "brief.md")
			if fi, err := os.Stat(bp); err == nil {
				ds.Brief = &hiveplugin.File{Path: bp, Mtime: fi.ModTime().Unix(), Title: brief.Title(mustRead(bp))}
			}
			fs.Drones = append(fs.Drones, ds)
		}
		s.Fronts = append(s.Fronts, fs)
	}
	return s
}

// state is a terminal's status as the protocol names it.
func state(t core.Terminal) string {
	switch {
	case !t.Live():
		return "dead"
	case t.Status == nil || t.Status.State == "":
		return "unknown"
	}
	return t.Status.State
}

// followUpLimit bounds the plugins' handling of one event, as today's hive does.
const followUpLimit = 120 * time.Second

func firstLine(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	l, _, _ := strings.Cut(string(b), "\n")
	return strings.TrimSpace(l)
}

// RunJob is `plugin run <plugin> <job>`, the command a plugin's systemd timer runs.
func (e *Env) RunJob(name, job string) error {
	err := e.Plugins().RunJob(context.Background(), name, job)
	var je *plugin.JobError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, plugin.ErrJobBusy):
		fmt.Fprintf(e.Err, "plugin run: %s %s is still running — this run skipped\n", name, job)
		return nil
	case errors.As(err, &je):
		return &ExitError{Code: je.Code, Msg: je.Msg}
	}
	return Die("plugin run: %v", err)
}
