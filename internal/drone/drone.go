package drone

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"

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
// done, unknown), or dead when herdr cannot get the pane. A directory without a readable
// meta.json or without a pane is a ghost: dead, and herdr is not asked.
func State(ctx context.Context, h herdr.Client, f paths.Front, name string) string {
	pane, ok := PaneOf(f, name)
	if !ok || pane == "" {
		return "dead"
	}
	return herdr.Status(ctx, h, pane)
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

// PromptPending returns the text a human left in the pane's input field, "" when it is clean.
// The prompt is shared with the human: typing into it with text pending would send their words,
// or glue ours onto them. The last visible line starting with ❯ is the input field; Claude Code's
// suggested prompts are ghost text rendered dim (SGR 2), which Enter does not send, so only the
// bright characters count. A pane herdr cannot read counts as clean.
func PromptPending(ctx context.Context, h herdr.Client, pane string) string {
	screen, err := h.PaneRead(ctx, pane, herdr.ReadOpts{Lines: 60, ANSI: true})
	if err != nil {
		return ""
	}
	return PendingText(screen)
}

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
		for _, c := range strings.Split(params, ";") {
			switch c {
			case "2":
				dim = true
			case "0", "22", "":
				dim = false
			}
		}
		pos = m[1]
	}
	if !dim {
		out.WriteString(raw[pos:])
	}
	return out.String()
}
