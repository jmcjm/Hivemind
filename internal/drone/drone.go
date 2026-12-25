package drone

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jmcjm/Hivemind/internal/paths"
)

// MetaPath is F/drones/<name>/meta.json.
func MetaPath(f paths.Front, name string) string {
	return filepath.Join(f.DroneDir(name), "meta.json")
}

// Load reads the meta.json of drone name in front f.
func Load(f paths.Front, name string) (*Meta, error) { return LoadMeta(MetaPath(f, name)) }

// nameRE is what a drone may be called: [a-z][a-z0-9_-]{0,31}.
var nameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidName reports whether name may name a drone.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// Reserved reports whether name, valid as it is, may not name a drone: coord is the coordinator's mailbox,
// all the broadcast address, and lock was a file of the classic hive's.
func Reserved(name string) bool { return name == "coord" || name == "all" || name == "lock" }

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
