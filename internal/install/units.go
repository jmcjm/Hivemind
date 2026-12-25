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

// The names and first lines of hc-hive's units. A classic hive on the same machine names its
// own hive-* and finds them by another first line, so neither takes the other's.
const (
	unitPrefix = "hc-hive-"
	unitMark   = "# hc-hive unit "       // + its name; the program's own
	jobMark    = "# hc-hive plugin job " // + "<plugin> <job>"
)

// cleanUnits is the daily retention (hc-hive clean). HIVE_CLEAN_TIMER in hive.conf switches it.
func cleanUnits(exe, env string) []plugin.Unit {
	const name = unitPrefix + "clean"
	head := unitMark + name + "\n[Unit]\nDescription=hc-hive retention: what finished drones left behind\n\n"
	return []plugin.Unit{
		{Name: name + ".service", Content: head + "[Service]\nType=oneshot\nNice=19\nIOSchedulingClass=idle\n" + env + "ExecStart=" + exe + " clean --timer\n"},
		{Name: name + ".timer", Content: head + "[Timer]\nOnCalendar=*-*-* 04:20\nRandomizedDelaySec=15min\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"},
	}
}

// units writes and enables the timers hc-hive needs: its own and the jobs of the enabled plugins. It removes
// units it wrote earlier that are no longer wanted. A file of one of these names that install did
// not write, or that is a symlink, is left as it is.
//
// It acts only where the user's systemd manager reads the directory the units go to: not without a
// session, and not for an install into another HOME, whose units would switch the real ones.
func (r *run) units() error {
	exe, env := unitPath(r.Home, filepath.Join(r.BinDir(), "hc-hive")), r.unitEnv()
	units := append(cleanUnits(exe, env), r.Plugins.JobUnits(plugin.UnitStyle{Prefix: unitPrefix, Mark: jobMark, Exe: exe, Env: env})...)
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
		if _, err := os.Lstat(path); err == nil && !ownUnit(path) {
			r.warn("%s is not a unit hc-hive wrote: left as it is (delete it and install again for the shipped one)", path)
			foreign[base] = true
			continue
		}
		c, err := putFile(path, []byte(u.Content))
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
		if want[n] || !strings.HasPrefix(n, unitPrefix) || !ownUnit(path) {
			continue
		}
		// A plugin that did not load keeps its timers: a broken binary must not cost them.
		data, _ := os.ReadFile(path)
		if job, ok := bytes.CutPrefix(data, []byte(jobMark)); ok {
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

// ownUnit reports whether path is a unit file hc-hive install wrote.
func ownUnit(path string) bool {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	return err == nil && (bytes.HasPrefix(data, []byte(unitMark)) || bytes.HasPrefix(data, []byte(jobMark)))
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

// unitEnv pins a unit to the swarm of this install: systemd starts it with neither the installer's
// PATH nor its settings. A setting that has its default is left to the program.
func (r *run) unitEnv() string {
	env := unitPATH + unitHiveDir(r.Home, r.HiveDir)
	if r.SharedDir != "" {
		env += strings.Replace(unitHiveDir(r.Home, r.SharedDir), `"HIVE_DIR=`, `"HIVE_SHARED_DIR=`, 1)
	}
	for _, k := range []string{"HC_SESSION", "HC_SOCKET"} {
		if v := r.getenv(k); v != "" {
			env += `Environment="` + k + "=" + unitQuote(v) + "\"\n"
		}
	}
	return env
}

// unitPath is how a unit names path: %h/<rest> under the home directory (the unit then follows
// HOME, as the shipped units always did), else the path itself.
func unitPath(home, path string) string {
	if rel, err := filepath.Rel(home, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return "%h/" + filepath.ToSlash(rel)
	}
	return path
}

// unitHiveDir is the Environment= line that pins a service to the swarm in hiveDir. Without it a
// service started by systemd reads the default one, whatever HIVE_DIR the installer ran with:
// hc-hive clean would then work on another swarm than the one whose hive.conf was checked.
func unitHiveDir(home, hiveDir string) string {
	if rel, err := filepath.Rel(home, hiveDir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return `Environment="HIVE_DIR=%h/` + unitQuote(filepath.ToSlash(rel)) + "\"\n"
	}
	return `Environment="HIVE_DIR=` + unitQuote(hiveDir) + "\"\n"
}

// unitQuote escapes v for a double-quoted Environment= value.
var unitQuote = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace

// unitPATH: systemd user sessions get a bare PATH; hc-hive and herdr usually live outside it
// (~/.local/bin, linuxbrew).
const unitPATH = "Environment=PATH=%h/.local/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin\n"
