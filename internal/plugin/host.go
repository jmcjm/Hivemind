package plugin

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// CoreHost is the Host of the hive binary.
type CoreHost struct {
	Cfg   *config.Config
	Herdr herdr.Client
	// Logger: stderr when nil.
	Logger *slog.Logger
}

var _ Host = (*CoreHost)(nil)

// Paths are the machine's paths.
func (h *CoreHost) Paths() paths.Machine { return paths.NewMachine(h.Cfg) }

// Setting is a hive setting from the environment or hive.conf.
func (h *CoreHost) Setting(key, def string) string { return h.Cfg.String(key, def) }

// Log is where a compiled-in plugin logs (the journal, under systemd).
func (h *CoreHost) Log() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	return slog.New(slog.NewTextHandler(os.Stderr, nil))
}

// ErrNotDelivered: a letter did not reach every target.
var ErrNotDelivered = errors.New("not delivered")

// Send is hive send.
func (h *CoreHost) Send(ctx context.Context, m Mail) error {
	machine := h.Paths()
	f := machine.Front(m.Front)
	if !isDir(f.Dir) {
		return errors.New("unknown front " + paths.Label(m.Front))
	}
	p := &mail.Poster{Cfg: h.Cfg, Machine: machine, Herdr: h.Herdr, Out: io.Discard, Err: io.Discard}
	if !p.Send(ctx, f, m.To, mail.Message{From: m.From, Kind: m.Kind, Subject: m.Subject, Body: m.Body, Extra: m.Extra}) {
		return ErrNotDelivered
	}
	return nil
}

// MetaSet writes kv into the drone's meta.json; a key of hive's own (CoreKey) refuses the whole
// write.
func (h *CoreHost) MetaSet(front, name string, kv map[string]string) error {
	f := h.Paths().Front(front)
	if !drone.ValidName(name) || !drone.Exists(f, name) {
		return errors.New("unknown drone " + name)
	}
	var flat []string
	for k, v := range kv {
		if CoreKey(k) {
			return errors.New("meta key " + k + " belongs to hive")
		}
		flat = append(flat, k, v)
	}
	return drone.SetMeta(drone.MetaPath(f, name), flat...)
}

// Config reads $HIVE_DIR/<section>/config.
func (h *CoreHost) Config(section string) (map[string]string, error) {
	if !validName(section) {
		return nil, errors.New("config section " + section + " rejected")
	}
	b, err := os.ReadFile(filepath.Join(h.Cfg.Dir, section, "config"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return config.Parse(b, h.Cfg.Home), nil
}

// State reads the swarm.
func (h *CoreHost) State(ctx context.Context) (Swarm, error) {
	m := h.Paths()
	s := Swarm{Protocol: hiveplugin.Protocol, Dir: m.Dir, HerdrReachable: h.Herdr.Reachable(ctx), Fronts: []hiveplugin.FrontState{}}
	for _, fn := range m.FrontNames() {
		f := m.Front(fn)
		fs := hiveplugin.FrontState{Name: f.Label(), Dir: f.Dir, CoordPane: firstLine(f.CoordPane),
			CoordRemote: firstLine(f.CoordRemote), Description: firstLine(f.Description), Drones: []hiveplugin.DroneState{}}
		for _, n := range drone.Names(f) {
			d := DroneOf(f, n)
			ds := hiveplugin.DroneState{Drone: d, Status: "dead", Report: ReportOf(f, n)}
			if s.HerdrReachable {
				ds.Status = drone.State(ctx, h.Herdr, f, n)
			}
			ds.Muted = exists(filepath.Join(d.Dir, ".mute"))
			ds.Killed = exists(filepath.Join(d.Dir, ".killed"))
			bp := filepath.Join(d.Dir, "brief.md")
			if fi, err := os.Stat(bp); err == nil {
				b, _ := os.ReadFile(bp)
				ds.Brief = &hiveplugin.File{Path: bp, Mtime: fi.ModTime().Unix(), Title: brief.Title(b)}
			}
			fs.Drones = append(fs.Drones, ds)
		}
		s.Fronts = append(s.Fronts, fs)
	}
	return s, nil
}

// DroneOf is drone name of front f as events and the state name it: its meta.json as JSON.
func DroneOf(f paths.Front, name string) hiveplugin.Drone {
	d := hiveplugin.Drone{Name: name, Front: f.Label(), Dir: f.DroneDir(name)}
	if m, err := drone.Load(f, name); err == nil {
		var v map[string]any
		if json.Unmarshal(m.JQ(), &v) == nil {
			d.Meta = v
		}
	}
	return d
}

// NewDroneEvent is event ev about drone name of front f: the drone with its meta, its report, and
// data particular to the event.
func NewDroneEvent(ev string, f paths.Front, name string, data map[string]any) Event {
	d := DroneOf(f, name)
	r := ReportOf(f, name)
	return Event{Protocol: hiveplugin.Protocol, Event: ev, Front: f.Label(), Drone: &d, Report: &r, Data: data}
}

// ReportOf is drone name's report.md. It is written when it is newer than the brief (or there is
// no brief).
func ReportOf(f paths.Front, name string) hiveplugin.Report {
	dir := f.DroneDir(name)
	r := hiveplugin.Report{Path: filepath.Join(dir, "report.md")}
	fi, err := os.Stat(r.Path)
	if err != nil || !fi.Mode().IsRegular() {
		return r
	}
	r.Exists, r.Mtime = true, fi.ModTime().Unix()
	if b, err := os.ReadFile(r.Path); err == nil {
		r.Status = brief.ReportStatus(b)
	}
	bi, err := os.Stat(filepath.Join(dir, "brief.md"))
	r.Written = err != nil || fi.ModTime().After(bi.ModTime())
	return r
}

func firstLine(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	l, _, _ := strings.Cut(string(b), "\n")
	return strings.TrimSpace(l)
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
