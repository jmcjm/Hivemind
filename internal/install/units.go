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

// timerUnits renders the sweep and clean units for the hive binary at exe.
func timerUnits(home, exe string) []timerUnit {
	hive := unitPath(home, exe)
	return []timerUnit{
		{
			name: "hive-sweep",
			service: "[Unit]\nDescription=hivemind reconciliation sweep — retry lost wake-ups, surface silent drones\n\n" +
				"[Service]\nType=oneshot\n" +
				"# systemd user sessions get a bare PATH; hive and herdr usually live outside it\n" +
				"# (~/.local/bin, linuxbrew). Extend here if your herdr lives elsewhere.\n" +
				unitPATH + "ExecStart=" + hive + " sweep\n",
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
				unitPATH + "ExecStart=" + hive + " clean --timer\n",
			timer: "[Unit]\nDescription=hivemind retention once a day\n\n" +
				"[Timer]\nOnCalendar=*-*-* 04:20\nRandomizedDelaySec=15min\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n",
			needsHiveConf:  true,
			enabledMessage: "daily; settings in ~/.herdr-hive/hive.conf",
		},
	}
}
