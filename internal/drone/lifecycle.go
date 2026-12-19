package drone

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/archive"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// NameRE is what a drone may be called: herdr's agent names, [a-z][a-z0-9_-]{0,31}. The drone's
// name is its herdr agent name, unique among live agents.
var NameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidName reports whether name may name a drone.
func ValidName(name string) bool { return NameRE.MatchString(name) }

// Reserved reports whether name, valid as it is, may not name a new drone: coord is the
// coordinator's mailbox, all the broadcast address, and lock would make the drone's wake-up marker
// the senders' shared flock (.wake-lock). A drone that already has such a name keeps working.
func Reserved(name string) bool { return name == "coord" || name == "all" || name == "lock" }

// Tmp is the drone's temp directory, outside its front: spawn creates it and records it in
// meta.json, so it belongs to the drone, not to its name (rename and move carry it along). ok is
// false for a name hive would not spawn, for a recorded path that is not exactly one directory
// under HIVE_DIR/tmp/, for an entry there that is not a directory, and for a path another drone
// records too: whatever a caller removes with it can never be another drone's directory or the
// whole tmp/.
func Tmp(m paths.Machine, f paths.Front, name string) (string, bool) {
	if !ValidName(name) {
		return "", false
	}
	meta, err := Load(f, name)
	if err != nil {
		return "", false
	}
	t := meta.Get("tmp")
	root := m.Dir + "/tmp/"
	rest, ok := strings.CutPrefix(t, root)
	if !ok || rest == "" || strings.Contains(t, "..") || strings.Contains(rest, "/") {
		return "", false
	}
	// Missing is fine (spawn creates it again); anything but a directory of its own is not the
	// drone's temp directory.
	if fi, err := os.Lstat(t); err == nil && !fi.IsDir() {
		return "", false
	}
	// A drone directory copied or restored from another carries that drone's temp path: then it
	// belongs to neither alone, and removing it for one would take the other's live files.
	if tmpShared(m, f, name, t) {
		return "", false
	}
	return t, true
}

// tmpShared reports whether a drone other than name of front f, in any front, records t as its
// temp directory.
func tmpShared(m paths.Machine, f paths.Front, name, t string) bool {
	self := f.DroneDir(name)
	for _, fn := range m.FrontNames() {
		of := m.Front(fn)
		for _, n := range Names(of) {
			if of.DroneDir(n) == self {
				continue
			}
			if o, err := Load(of, n); err == nil && o.Get("tmp") == t {
				return true
			}
		}
	}
	return false
}

// oneComponent reports whether name is a single path component: not empty, not . or .., no
// slash. Anything else joined under drones/ or mail/ names another directory, up to HIVE_DIR.
func oneComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsRune(name, '/')
}

// Remove deletes a drone: its temp directory (read from meta.json before the directory goes), its
// directory, its mailbox and its wake-up marker. Nothing is archived here: the caller decides
// that, before.
//
// A name hive would not spawn removes nothing: every removal is one entry of drones/, mail/ or
// tmp/ (paths.Machine.RemoveAll), never the directory itself or one above it. The error names
// every part that could not be removed; the others are gone.
func Remove(m paths.Machine, f paths.Front, name string) error {
	if !ValidName(name) {
		return fmt.Errorf("not a drone name: %q", name)
	}
	var errs []error
	if t, ok := Tmp(m, f, name); ok {
		errs = append(errs, m.RemovePath(t))
	}
	errs = append(errs, m.RemoveAll(f.Drones, name), m.RemoveAll(f.Mail, name))
	if name != "coord" { // .wake-coord is the coordinator's
		if err := os.Remove(f.WakeMarker(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Archive packs the drones' directories and mailboxes into F/archive/<label>-YYYYmmdd-HHMMSS.tar.gz
// (-2, -3, … when that name is taken: a second archive in the same second must not overwrite the
// evidence the first one rescued), paths relative to the front so it unpacks straight back over
// it. It fails when there was nothing to pack, and for a name that is not a single path component.
func Archive(f paths.Front, label string, names ...string) (string, error) {
	for _, n := range names {
		if !oneComponent(n) {
			return "", fmt.Errorf("not a drone name: %q", n)
		}
	}
	if err := os.MkdirAll(f.Archive, 0o777); err != nil {
		return "", err
	}
	base := filepath.Join(f.Archive, label+"-"+time.Now().Format("20060102-150405"))
	var rel []string
	for _, n := range names {
		if isDir(f.DroneDir(n)) {
			rel = append(rel, "drones/"+n)
		}
		if isDir(f.Mailbox(n)) {
			rel = append(rel, "mail/"+n)
		}
	}
	if len(rel) == 0 {
		return "", fmt.Errorf("nothing to archive")
	}
	return archive.TarGzUnique(base, f.Dir, rel...)
}

// --- where a drone lives in herdr ----------------------------------------------------------
// A drone opens as a tab in its coordinator's workspace, or in a workspace of its own when its
// front has no living local coordinator. The coordinator's workspace is shared: nothing may ever
// close it, or the coordinator's tab, on a drone's behalf. meta.json says what a drone owns:
// tab_id (its tab; home_workspace_id names the workspace the tab is in), workspace_id (a workspace
// of its own, the only key older versions of hive close, which is why a drone in a tab never
// carries it), or neither (an adopted agent sharing its tab: only its pane is its own). Ownership
// is checked again when closing, against herdr as it is then.

// CoordinatorPanes is the registered coordinator pane of every front.
func CoordinatorPanes(m paths.Machine) []string {
	var out []string
	for _, f := range m.FrontNames() {
		b, err := os.ReadFile(filepath.Join(m.FrontDir(f), "coord.pane"))
		if p := strings.TrimRight(string(b), "\n"); err == nil && p != "" {
			out = append(out, p)
		}
	}
	return out
}

// coordinatorHomes is the workspace (tabs=false) or tab of every front's coordinator pane, asked
// of herdr: a pane can move. A pane herdr cannot find is no home.
func coordinatorHomes(ctx context.Context, h herdr.Client, m paths.Machine, tabs bool) []string {
	var out []string
	for _, c := range CoordinatorPanes(m) {
		p, err := h.PaneGet(ctx, c)
		if err != nil {
			continue
		}
		if tabs {
			out = append(out, p.TabID)
		} else {
			out = append(out, p.WorkspaceID)
		}
	}
	return out
}

// WorkspaceExclusive reports whether herdr confirms the workspace holds one tab with one pane and
// no front's coordinator: then it is a drone's own and may be closed. Unknown means no.
func WorkspaceExclusive(ctx context.Context, h herdr.Client, m paths.Machine, ws string) bool {
	w, err := h.WorkspaceGet(ctx, ws)
	if err != nil {
		return false
	}
	tabs := w.TabCount
	if tabs == 0 {
		tabs = 1
	}
	if w.PaneCount != 1 || tabs != 1 {
		return false
	}
	return !slices.Contains(coordinatorHomes(ctx, h, m, false), ws)
}

// TabExclusive is the same for a tab: one pane, and not the tab of any front's coordinator.
func TabExclusive(ctx context.Context, h herdr.Client, m paths.Machine, tab string) bool {
	t, err := h.TabGet(ctx, tab)
	if err != nil || t.PaneCount != 1 {
		return false
	}
	return !slices.Contains(coordinatorHomes(ctx, h, m, true), tab)
}

// Close ends the drone's place in herdr: the tab or workspace it owns, when herdr confirms the
// drone's pane is still in it and alone there; else only its pane. A drone whose pane is gone has
// nothing left to close: whatever now sits in its old tab or workspace is not its. It returns what
// it closed ("tab <id>", "workspace <id>", "pane <id>"), "" when nothing was. err is set when the
// drone may still be running: herdr could not say whether its pane exists, or refused to close it.
func Close(ctx context.Context, h herdr.Client, m paths.Machine, f paths.Front, name string) (string, error) {
	meta, err := Load(f, name)
	if err != nil {
		return "", nil
	}
	tab, ws, pane := meta.Get("tab_id"), meta.Get("workspace_id"), meta.Get("pane_id")
	if pane == "" {
		return "", nil
	}
	p, err := h.PaneGet(ctx, pane)
	if err != nil {
		if herdr.HasCode(err, "pane_not_found") {
			return "", nil
		}
		return "", fmt.Errorf("cannot tell whether pane %s is still there: %w", pane, err)
	}
	closeErr := func(what, id string, err error) (string, error) {
		if err != nil {
			return "", fmt.Errorf("closing %s %s failed: %w", what, id, err)
		}
		return what + " " + id, nil
	}
	switch {
	case tab != "" && p.TabID == tab && TabExclusive(ctx, h, m, tab):
		return closeErr("tab", tab, h.TabClose(ctx, tab))
	case tab == "" && ws != "" && p.WorkspaceID == ws && WorkspaceExclusive(ctx, h, m, ws):
		return closeErr("workspace", ws, h.WorkspaceClose(ctx, ws))
	// A drone that owns a tab or a workspace owns at least the tab its pane is alone in.
	case (tab != "" || ws != "") && p.TabID != "" && TabExclusive(ctx, h, m, p.TabID):
		return closeErr("tab", p.TabID, h.TabClose(ctx, p.TabID))
	}
	return closeErr("pane", pane, h.PaneClose(ctx, pane))
}

// WriteMeta writes a new meta.json the way the bash spawn, adopt and rename wrote it: under the
// meta lock, through a temporary file renamed over it, so a reader never sees half of it and a
// concurrent SetMeta is not lost in the middle.
func WriteMeta(f paths.Front, name string, m *Meta) error {
	p := MetaPath(f, name)
	unlock, err := lockMeta(p)
	if err != nil {
		return err
	}
	defer unlock()
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(p); err == nil {
		mode = fi.Mode().Perm()
	}
	return tmpfile.Write(p, filepath.Base(p)+".", m.Python(), mode)
}

// ClearVerdicts removes the sweep's markers (.sweep-*) and, with killed, the .killed marker: a
// fresh life or a new task invalidates old verdicts.
func ClearVerdicts(f paths.Front, name string, killed bool) {
	dir := f.DroneDir(name)
	ms, _ := filepath.Glob(filepath.Join(dir, ".sweep-*"))
	for _, p := range ms {
		os.Remove(p)
	}
	if killed {
		os.Remove(filepath.Join(dir, ".killed"))
	}
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
