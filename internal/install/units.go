package install

import (
	"path/filepath"
	"strings"
)

// unitPath is how a unit names path: %h/<rest> under the home directory (the unit then follows
// HOME, as the shipped units always did), else the path itself.
func unitPath(home, path string) string {
	if rel, err := filepath.Rel(home, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return "%h/" + filepath.ToSlash(rel)
	}
	return path
}

// unitHiveDir is the Environment= line that pins a service to the swarm in hiveDir. Without it a
// service started by systemd reads $HOME/.herdr-hive, whatever HIVE_DIR the installer ran with:
// hive clean would then work on another swarm than the one whose hive.conf was checked.
func unitHiveDir(home, hiveDir string) string {
	if rel, err := filepath.Rel(home, hiveDir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return `Environment="HIVE_DIR=%h/` + unitQuote(filepath.ToSlash(rel)) + "\"\n"
	}
	return `Environment="HIVE_DIR=` + unitQuote(hiveDir) + "\"\n"
}

// unitQuote escapes v for a double-quoted Environment= value.
var unitQuote = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`).Replace

// unitPATH: systemd user sessions get a bare PATH; hive and herdr usually live outside it
// (~/.local/bin, linuxbrew).
const unitPATH = "Environment=PATH=%h/.local/bin:/home/linuxbrew/.linuxbrew/bin:/usr/local/bin:/usr/bin:/bin\n"

// A timerUnit is one of hive's own timers with its service.
type timerUnit struct {
	name           string // hive-sweep
	service, timer string
	needsHiveConf  bool // enabled only when ~/.herdr-hive/hive.conf exists
	enabledMessage string
}

// timerUnits renders the sweep and clean units for the hive binary at exe and the swarm in hiveDir.
func timerUnits(home, hiveDir, exe string) []timerUnit {
	hive := unitPath(home, exe)
	env := unitPATH + unitHiveDir(home, hiveDir)
	return []timerUnit{
		{
			name: "hive-sweep",
			service: "[Unit]\nDescription=hivemind reconciliation sweep — retry lost wake-ups, surface silent drones\n\n" +
				"[Service]\nType=oneshot\n" +
				"# systemd user sessions get a bare PATH; hive and herdr usually live outside it\n" +
				"# (~/.local/bin, linuxbrew). Extend here if your herdr lives elsewhere.\n" +
				env + "ExecStart=" + hive + " sweep\n",
			timer: "[Unit]\nDescription=hivemind reconciliation sweep every 5 minutes\n\n" +
				"[Timer]\nOnBootSec=3min\nOnUnitActiveSec=5min\n\n[Install]\nWantedBy=timers.target\n",
			enabledMessage: "every 5 min",
		},
		{
			name: "hive-clean",
			service: "[Unit]\nDescription=hivemind retention — dead drones keep only their reports, old temp files and archives go\n\n" +
				"[Service]\nType=oneshot\n" +
				"# systemd user sessions get a bare PATH; hive and herdr usually live outside it\n" +
				"# (~/.local/bin, linuxbrew). Extend here if your herdr lives elsewhere.\n" +
				env + "ExecStart=" + hive + " clean --timer\n",
			timer: "[Unit]\nDescription=hivemind retention once a day\n\n" +
				"[Timer]\nOnCalendar=*-*-* 04:20\nRandomizedDelaySec=15min\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n",
			needsHiveConf:  true,
			enabledMessage: "daily; settings in ~/.herdr-hive/hive.conf",
		},
	}
}
