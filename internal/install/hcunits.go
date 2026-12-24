package install

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jmcjm/Hivemind/internal/plugin"
)

// The names and first lines of hc-hive's units. Today's hive, which may be installed on the same
// machine, names its own hive-* and finds them by another first line, so neither takes the other's.
const (
	hcUnitPrefix = "hc-hive-"
	hcUnitMark   = "# hc-hive unit "       // + its name; the program's own
	hcJobMark    = "# hc-hive plugin job " // + "<plugin> <job>"
)

// hcCleanUnits is the daily retention (hc-hive clean). HIVE_CLEAN_TIMER in hive.conf switches it.
func hcCleanUnits(exe, env string) []plugin.Unit {
	const name = hcUnitPrefix + "clean"
	head := hcUnitMark + name + "\n[Unit]\nDescription=hc-hive retention: what finished drones left behind\n\n"
	return []plugin.Unit{
		{Name: name + ".service", Content: head + "[Service]\nType=oneshot\nNice=19\nIOSchedulingClass=idle\n" + env + "ExecStart=" + exe + " clean --timer\n"},
		{Name: name + ".timer", Content: head + "[Timer]\nOnCalendar=*-*-* 04:20\nRandomizedDelaySec=15min\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"},
	}
}

// hcUnits writes and enables the timers hc-hive needs: its own and the jobs of the enabled plugins. It removes
// units it wrote earlier that are no longer wanted. A file of one of these names that install did
// not write, or that is a symlink, is left as it is.
//
// It acts only where the user's systemd manager reads the directory the units go to: not without a
// session, and not for an install into another HOME, whose units would switch the real ones.
func (r *run) hcUnits() error {
	exe, env := unitPath(r.Home, filepath.Join(r.BinDir(), "hc-hive")), r.hcUnitEnv()
	units := append(hcCleanUnits(exe, env), r.Plugins.JobUnits(plugin.UnitStyle{Prefix: hcUnitPrefix, Mark: hcJobMark, Exe: exe, Env: env})...)
	broken := map[string]bool{}
	for _, p := range r.Plugins.Problems() {
		broken[p.Name] = true
		r.warn("%s: the timers of its jobs are left as they are", p)
	}
	dir := r.unitDir()
	if !r.managerReads(dir) {
		if len(units) > 0 {
			r.warn("no systemd user session that reads %s: no timers installed. What they would run:", dir)
			for _, u := range units {
				if _, cmd, ok := strings.Cut(u.Content, "ExecStart="); ok {
					r.warn("  %s", strings.ReplaceAll(strings.TrimSpace(cmd), "%h", r.Home))
				}
			}
		}
		return nil
	}

	reload := false
	want := map[string]bool{}
	var timers []string
	foreign := map[string]bool{} // a unit pair with a file that is not ours is not enabled either
	for _, u := range units {
		want[u.Name] = true
		path := filepath.Join(dir, u.Name)
		base := strings.TrimSuffix(u.Name, filepath.Ext(u.Name))
		if _, err := os.Lstat(path); err == nil && !hcOwnUnit(path) {
			r.warn("%s is not a unit hc-hive wrote: left as it is (delete it and install again for the shipped one)", path)
			foreign[base] = true
			continue
		}
		c, err := putFile(path, []byte(u.Content), 0o644, "")
		if err != nil {
			return err
		}
		reload = reload || c
		if strings.HasSuffix(u.Name, ".timer") {
			timers = append(timers, u.Name)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		n := e.Name()
		path := filepath.Join(dir, n)
		if want[n] || !strings.HasPrefix(n, hcUnitPrefix) || !hcOwnUnit(path) {
			continue
		}
		// A plugin that did not load keeps its timers: a broken binary must not cost them.
		data, _ := os.ReadFile(path)
		if job, ok := bytes.CutPrefix(data, []byte(hcJobMark)); ok {
			if owner, _, _ := strings.Cut(string(job), " "); broken[owner] {
				continue
			}
		}
		if strings.HasSuffix(n, ".timer") {
			r.systemctl("disable", "--now", n)
		}
		if err := os.Remove(path); err != nil {
			r.warn("could not remove %s: %v", path, err)
			continue
		}
		reload = true
		r.ok("%s removed (no longer wanted)", n)
	}

	if reload {
		if _, err := r.systemctl("daemon-reload"); err != nil {
			r.warn("systemctl --user daemon-reload failed: %v", err)
		}
	}
	for _, t := range timers {
		if foreign[strings.TrimSuffix(t, ".timer")] {
			continue
		}
		if _, err := r.systemctl("enable", "--now", t); err != nil {
			r.warn("could not enable %s: run systemctl --user enable --now %s", t, t)
			continue
		}
		r.ok("%s enabled", t)
	}
	return nil
}

// hcOwnUnit reports whether path is a unit file hc-hive install wrote.
func hcOwnUnit(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && (bytes.HasPrefix(data, []byte(hcUnitMark)) || bytes.HasPrefix(data, []byte(hcJobMark)))
}

// managerReads reports whether the user's systemd manager runs and loads units from dir.
func (r *run) managerReads(dir string) bool {
	switch state, _ := r.systemctl("is-system-running"); state {
	case "", "offline", "unknown":
		return false
	}
	out, err := r.systemctl("show", "--property=UnitPath", "--value")
	if err != nil {
		return false
	}
	// The home directory may go by two names (/home, /var/home).
	dir = resolved(dir)
	for _, p := range strings.Fields(out) {
		if resolved(p) == dir {
			return true
		}
	}
	return false
}

// resolved is path with the links of the part of it that exists resolved.
func resolved(path string) string {
	path = filepath.Clean(path)
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	if up := filepath.Dir(path); up != path {
		return filepath.Join(resolved(up), filepath.Base(path))
	}
	return path
}

// hcUnitEnv pins a unit to the swarm of this install: systemd starts it with neither the installer's
// PATH nor its settings. A setting that has its default is left to the program.
func (r *run) hcUnitEnv() string {
	env := unitPATH + unitHiveDir(r.Home, r.HCDir)
	if r.HiveDir != filepath.Join(r.Home, ".herdr-hive") {
		env += strings.Replace(unitHiveDir(r.Home, r.HiveDir), `"HIVE_DIR=`, `"HIVE_SHARED_DIR=`, 1)
	}
	for _, k := range []string{"HC_SESSION", "HC_SOCKET"} {
		if v := r.getenv(k); v != "" {
			env += `Environment="` + k + "=" + unitQuote(v) + "\"\n"
		}
	}
	return env
}
