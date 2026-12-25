// Package paths names the swarm's files and resolves which front a command acts on.
//
// A front is an independent swarm with a coordinator of its own. The default front is HIVE_DIR
// itself; a named front lives in HIVE_DIR/fronts/<name>/ with the same layout. What belongs to
// the machine (gate, accounts, boundary blocks, coordinator homes) stays in HIVE_DIR for all.
package paths

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/jmcjm/Hivemind/internal/config"
)

// DefaultLabel is how the default front is named on the command line and in output.
const DefaultLabel = "default"

// HCHiveMarker is the file hc-hive keeps in its data directory. hc-hive passes that directory to its sessions as
// HIVE_DIR, and a classic hive that still is on the machine refuses to act on a directory with it.
const HCHiveMarker = ".hc-hive-dir"

// HCHiveRoleEnv is set in every session hc-hive starts (coordinator or drone).
const HCHiveRoleEnv = "HC_HIVE_ROLE"

var frontRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,15}$`)

// ValidFront reports whether name may name a front: [a-z][a-z0-9_-]{0,15}, not "default".
func ValidFront(name string) bool {
	return name != DefaultLabel && frontRE.MatchString(name)
}

// Normalize maps "default" to "", the internal name of the default front.
func Normalize(name string) string {
	if name == DefaultLabel {
		return ""
	}
	return name
}

// Label maps "" to "default"; other names pass through.
func Label(name string) string {
	if name == "" {
		return DefaultLabel
	}
	return name
}

// Machine holds the machine-wide paths, shared by every front.
type Machine struct {
	Dir          string // HIVE_DIR
	Home         string // $HOME
	Fronts       string // HIVE_DIR/fronts
	Rules        string // HIVE_RULES_DIR or HIVE_DIR/rules
	CoordHome    string // HIVE_COORD_DIR or HIVE_DIR/coord
	AccountsConf string // HIVE_DIR/accounts.conf
	UsageCache   string // HIVE_DIR/usage-cache.json
	UsageLock    string // HIVE_DIR/.usage-lock
	GateLog      string // HIVE_DIR/gate.log
	GateQueue    string // HIVE_DIR/gate.queue
	GateLock     string // HIVE_DIR/.gate-lock
	Tmp          string // HIVE_DIR/tmp
	Archive      string // HIVE_DIR/archive
}

// NewMachine derives the machine-wide paths from the configuration.
func NewMachine(cfg *config.Config) Machine {
	d := cfg.Dir
	return Machine{
		Dir:          d,
		Home:         cfg.Home,
		Fronts:       filepath.Join(d, "fronts"),
		Rules:        cfg.String("HIVE_RULES_DIR", filepath.Join(d, "rules")),
		CoordHome:    cfg.String("HIVE_COORD_DIR", filepath.Join(d, "coord")),
		AccountsConf: filepath.Join(d, "accounts.conf"),
		UsageCache:   filepath.Join(d, "usage-cache.json"),
		UsageLock:    filepath.Join(d, ".usage-lock"),
		GateLog:      filepath.Join(d, "gate.log"),
		GateQueue:    filepath.Join(d, "gate.queue"),
		GateLock:     filepath.Join(d, ".gate-lock"),
		Tmp:          filepath.Join(d, "tmp"),
		Archive:      filepath.Join(d, "archive"),
	}
}

// FrontDir is the directory of a front: HIVE_DIR for "" or "default", HIVE_DIR/fronts/<name>
// otherwise. The name is not validated.
func (m Machine) FrontDir(name string) string {
	if Normalize(name) == "" {
		return m.Dir
	}
	return filepath.Join(m.Fronts, name)
}

// FrontNames lists every front, "default" first, then the directories under fronts/ whose names
// are valid front names, sorted. A directory no front could be named is not a front.
func (m Machine) FrontNames() []string {
	names := []string{DefaultLabel}
	entries, err := os.ReadDir(m.Fronts)
	if err != nil {
		return names
	}
	var named []string
	for _, e := range entries {
		if !ValidFront(e.Name()) {
			continue
		}
		if fi, err := os.Stat(filepath.Join(m.Fronts, e.Name())); err == nil && fi.IsDir() {
			named = append(named, e.Name())
		}
	}
	sort.Strings(named)
	return append(names, named...)
}

// HasPanes reports whether a classic hive keeps a swarm here: a front with a registered coordinator
// pane or a remote coordinator, or a drone whose meta.json names its pane. hc-hive writes none.
func (m Machine) HasPanes() bool {
	for _, name := range m.FrontNames() {
		f := m.Front(name)
		for _, n := range []string{"coord.pane", "coord.remote"} {
			if _, err := os.Stat(filepath.Join(f.Dir, n)); err == nil {
				return true
			}
		}
		drones, _ := os.ReadDir(f.Drones)
		for _, d := range drones {
			var meta struct {
				PaneID string `json:"pane_id"`
			}
			b, err := os.ReadFile(filepath.Join(f.DroneDir(d.Name()), "meta.json"))
			if err == nil && json.Unmarshal(b, &meta) == nil && meta.PaneID != "" {
				return true
			}
		}
	}
	return false
}

// DroneFront returns the front a drone's directory lives in ("" for the default front). A name that
// is not one path component lives nowhere.
func (m Machine) DroneFront(drone string) (front string, ok bool) {
	if !Component(drone) {
		return "", false // "../rules" would find HIVE_DIR/rules
	}
	for _, f := range m.FrontNames() {
		if fi, err := os.Stat(filepath.Join(m.FrontDir(f), "drones", drone)); err == nil && fi.IsDir() {
			return Normalize(f), true
		}
	}
	return "", false
}

// Front holds the paths of one front.
type Front struct {
	Name string // "" for the default front
	Dir  string // HIVE_DIR, or HIVE_DIR/fronts/<name>

	Drones      string // Dir/drones
	Mail        string // Dir/mail
	MailArchive string // Dir/mail/.archive
	Description string // Dir/description
	Archive     string // Dir/archive
}

// Front returns the paths of the named front ("" or "default" for the default one).
func (m Machine) Front(name string) Front {
	name = Normalize(name)
	d := m.FrontDir(name)
	return Front{
		Name:        name,
		Dir:         d,
		Drones:      filepath.Join(d, "drones"),
		Mail:        filepath.Join(d, "mail"),
		MailArchive: filepath.Join(d, "mail", ".archive"),
		Description: filepath.Join(d, "description"),
		Archive:     filepath.Join(d, "archive"),
	}
}

// Label is the front's name as shown: "default" for the default front.
func (f Front) Label() string { return Label(f.Name) }

// DroneDir is Drones/<name>.
func (f Front) DroneDir(name string) string { return filepath.Join(f.Drones, name) }

// Mailbox is Mail/<who>.
func (f Front) Mailbox(who string) string { return filepath.Join(f.Mail, who) }
