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
