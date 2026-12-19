package paths

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// os.RemoveAll has none of GNU rm's guards: it removes "." or ".." or a parent directory as
// readily as anything else. Every removal of the swarm's own data (clean, prune, kill, sweep)
// goes through Machine.RemoveAll, which takes the entry as a directory plus one name and refuses
// what must never go.

// ErrProtected is returned for a removal RemoveAll refuses.
var ErrProtected = errors.New("refused: not a removable entry of the swarm")

// Component reports whether name is exactly one path component: not empty, not "." or "..", and
// without a slash or a NUL.
func Component(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

// Protected reports whether p is, or holds, a directory a removal must never take: the root, HOME,
// HIVE_DIR or anything above it, the machine-wide directories under HIVE_DIR (fronts, tmp, archive,
// rules, the coordinator homes), and every front's own directory, drones/, mail/, mail/.archive,
// mail/coord (the coordinator's mailbox, never a drone's, whatever a drone is called) and archive/. Paths are compared both as written (cleaned, absolute) and with the links of their parent directories resolved.
func (m Machine) Protected(p string) bool {
	if p == "" {
		return true
	}
	guard := []string{"/", m.Home, m.Fronts, m.Tmp, m.Archive, m.Rules, m.CoordHome}
	for _, name := range m.FrontNames() {
		f := m.Front(name)
		guard = append(guard, f.Dir, f.Drones, f.Mail, f.MailArchive, f.Archive, f.Mailbox("coord"))
	}
	for _, c := range forms(p) {
		for _, d := range forms(m.Dir) {
			if c == d || within(d, c) {
				return true // HIVE_DIR itself, or a directory above it
			}
		}
		for _, g := range guard {
			if g == "" {
				continue
			}
			for _, gf := range forms(g) {
				if c == gf {
					return true
				}
			}
		}
	}
	return false
}

// RemoveAll removes dir/name and everything under it, links never followed. It refuses (with
// ErrProtected, nothing removed) a name that is not one path component and an entry that is
// Protected. A missing entry is not an error.
func (m Machine) RemoveAll(dir, name string) error {
	if !Component(name) {
		return fmt.Errorf("%w: %q is not one path component", ErrProtected, name)
	}
	p := filepath.Join(dir, name)
	if m.Protected(p) {
		return fmt.Errorf("%w: %s", ErrProtected, p)
	}
	return os.RemoveAll(p)
}

// RemovePath is RemoveAll for a full path: its last element is the name.
func (m Machine) RemovePath(p string) error {
	if p == "" {
		return fmt.Errorf("%w: empty path", ErrProtected)
	}
	return m.RemoveAll(filepath.Dir(p), filepath.Base(p))
}

// forms are p cleaned and absolute, and p with the links of its parent directories resolved. The
// last element is not followed: removing a link removes the link, never what it points to.
func forms(p string) []string {
	a, err := filepath.Abs(p)
	if err != nil {
		a = filepath.Clean(p)
	}
	out := []string{a}
	if r, err := filepath.EvalSymlinks(filepath.Dir(a)); err == nil {
		if r = filepath.Join(r, filepath.Base(a)); r != a {
			out = append(out, r)
		}
	}
	return out
}

// within reports whether child lies strictly under parent.
func within(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../")
}
