package plugin

import (
	"encoding/json/v2"
	"os"
	"path/filepath"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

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
