package drone

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/pytext"
)

// MetaPath is F/drones/<name>/meta.json.
func MetaPath(f paths.Front, name string) string {
	return filepath.Join(f.DroneDir(name), "meta.json")
}

// Load reads the meta.json of drone name in front f.
func Load(f paths.Front, name string) (*Meta, error) { return LoadMeta(MetaPath(f, name)) }

// PaneOf returns the drone's pane_id. ok is false when its meta.json is missing or unreadable;
// a meta without pane_id gives "" with ok true, as the bash pane_of did.
func PaneOf(f paths.Front, name string) (pane string, ok bool) {
	m, err := Load(f, name)
	if err != nil {
		return "", false
	}
	return m.Get("pane_id"), true
}

// State is the drone's status by name: herdr's agent status of its pane (idle, working, blocked,
// done, unknown), or dead when herdr reports the pane gone. A directory without a readable
// meta.json or without a pane is a ghost: dead, and herdr is not asked. A drone a living spawn is
// still starting (see MarkSpawning) is "starting", whatever its directory holds yet.
func State(ctx context.Context, h herdr.Client, f paths.Front, name string) string {
	if Spawning(f, name) {
		return "starting"
	}
	pane, ok := PaneOf(f, name)
	if !ok || pane == "" {
		return "dead"
	}
	return herdr.Status(ctx, h, pane)
}

// SpawningFile is the marker spawn keeps in a drone's directory while it starts the agent: from
// the directory's creation until meta.json names the pane. It holds the spawning process's pid.
const SpawningFile = ".spawning"

// MarkSpawning writes the marker for the calling process; the returned function removes it.
// Until then State reads "starting": clean and prune leave the half-made drone, its temp
// directory and its engine files alone instead of removing them as a dead drone's.
func MarkSpawning(f paths.Front, name string) func() {
	p := filepath.Join(f.DroneDir(name), SpawningFile)
	if os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o666) != nil {
		return func() {}
	}
	return func() { os.Remove(p) }
}

// Spawning reports whether a living process is spawning the drone. A marker left by a spawn
// that died is ignored, and so is one whose pid now names a process started after the marker was
// written (a reboot or a wrapped pid gave it to another program).
func Spawning(f paths.Front, name string) bool {
	p := filepath.Join(f.DroneDir(name), SpawningFile)
	b, err := os.ReadFile(p)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return false
	}
	err = syscall.Kill(pid, 0)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	fi, err := os.Stat(p)
	if err != nil {
		return false
	}
	if started, ok := procStart(pid); ok && started.After(fi.ModTime().Add(2*time.Second)) {
		return false
	}
	return true
}

// procStart is when process pid started, read off /proc (its start in clock ticks after boot,
// and the boot time); false where /proc cannot tell. The kernel's USER_HZ is 100 on every Linux
// architecture hive runs on.
func procStart(pid int) (time.Time, bool) {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return time.Time{}, false
	}
	// The command name may hold blanks and parentheses: the fields start after its last ')'.
	i := bytes.LastIndexByte(stat, ')')
	if i < 0 {
		return time.Time{}, false
	}
	fields := strings.Fields(string(stat[i+1:]))
	// Field 22 of the line is the start time; fields[0] here is field 3, the state.
	if len(fields) < 20 {
		return time.Time{}, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	sys, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, false
	}
	for _, l := range strings.Split(string(sys), "\n") {
		if v, ok := strings.CutPrefix(l, "btime "); ok {
			boot, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return time.Time{}, false
			}
			return time.Unix(boot, 0).Add(time.Duration(ticks) * time.Second / 100), true
		}
	}
	return time.Time{}, false
}

// Exists reports whether front f has a directory for drone name.
func Exists(f paths.Front, name string) bool {
	fi, err := os.Stat(f.DroneDir(name))
	return err == nil && fi.IsDir()
}

// Names lists the drone directories of front f in name order. Hidden entries are not drones.
func Names(f paths.Front) []string {
	entries, err := os.ReadDir(f.Drones)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if fi, err := os.Stat(filepath.Join(f.Drones, e.Name())); err == nil && fi.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

var reportWord = regexp.MustCompile(`DONE|BLOCKED|FAILED`)

// ReportShown is the REPORT column of the status table: "-" without report.md, else the first
// DONE, BLOCKED or FAILED anywhere in it, else "present". Display only: what a report claims is
// its ^STATUS: line.
func ReportShown(f paths.Front, name string) string {
	p := filepath.Join(f.DroneDir(name), "report.md")
	if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
		return "-"
	}
	data, _ := os.ReadFile(p)
	if w := reportWord.Find(data); w != nil {
		return string(w)
	}
	return "present"
}

var sgr = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

// PendingText is the input-field text of a Claude Code screen read with --format ansi: the bright
// characters after the last ❯, "" when there are none.
func PendingText(screen string) string { return PendingAfter(screen, "❯") }

// PendingAfter is the bright text after the last line that starts with glyph, the input field of
// an agent whose prompt is drawn with it.
func PendingAfter(screen, glyph string) string {
	last := ""
	for _, raw := range pytext.SplitLines(screen) {
		if strings.HasPrefix(pytext.Strip(sgr.ReplaceAllString(raw, "")), glyph) {
			last = pytext.Strip(strings.TrimLeft(pytext.Strip(brightText(raw)), glyph))
		}
	}
	return last
}

// brightText drops the characters drawn while SGR 2 (dim) is on; 0, 22 and an empty parameter
// switch it off again.
func brightText(raw string) string {
	var out strings.Builder
	dim, pos := false, 0
	for _, m := range sgr.FindAllStringSubmatchIndex(raw, -1) {
		if !dim {
			out.WriteString(raw[pos:m[0]])
		}
		params := raw[m[2]:m[3]]
		if params == "" {
			params = "0"
		}
		cs := strings.Split(params, ";")
		for i := 0; i < len(cs); i++ {
			switch cs[i] {
			case "2":
				dim = true
			case "0", "22", "":
				dim = false
			case "38", "48", "58":
				// An extended colour is one unit: 38;5;<n> or 38;2;<r>;<g>;<b>. Its 2 selects
				// true colour, it is not dim, and its components are no attributes.
				if i+1 < len(cs) && cs[i+1] == "5" {
					i += 2
				} else if i+1 < len(cs) && cs[i+1] == "2" {
					i += 4
				}
			}
		}
		pos = m[1]
	}
	if !dim {
		out.WriteString(raw[pos:])
	}
	return out.String()
}
