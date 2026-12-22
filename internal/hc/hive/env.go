// Package hive is hc-hive: a swarm of Claude Code agents run by a coordinator in herdr-core (hc)
// and the Herdr app.
//
// The coordinator runs in a terminal of its own; every drone runs in a terminal whose parent is
// the coordinator's, so the app and the phone show drones nested under it. Nothing is ever typed
// into a prompt: a brief reaches a new drone as the positional prompt of its command line, and
// every later message is a letter in a mailbox that the recipient's own asyncRewake hook hears
// and turns into a wake-up. The hooks ride in --settings files, never in ~/.claude/settings.json.
//
// Data lives in HIVE_DIR (default ~/.hc-hive), with the layout of today's hive where the two
// overlap (drones/<name>/, mail/<who>/, fronts/<name>/). What belongs to the machine is shared
// with today's hive by path, in HIVE_SHARED_DIR (default ~/.herdr-hive): the boundary blocks (or
// HIVE_RULES_DIR), the gate, accounts.conf and the usage cache, and the settings for them in its
// hive.conf. The blocks' vocabulary (HIVE_RULES_KEYWORDS, HIVE_RULES_FILE_PREFIXES,
// HIVE_RULES_COMMON) is read from there only while the blocks are, and hc-hive's own hive.conf wins.
package hive

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
)

// DirName is HIVE_DIR's default under HOME.
const DirName = ".hc-hive"

// Front labels and roles, as terminal labels carry them.
const (
	LabelRole    = "hive.role"
	LabelDrone   = "hive.drone"
	LabelFront   = "hive.front"
	LabelSession = "claude.session"
	// LabelStart is on a drone on another machine: Session.StartID.
	LabelStart = "hive.start"
	RoleCoord  = "coordinator"
	RoleDrone  = "drone"
	// CoordName is the coordinator's terminal name (names are unique among live terminals).
	CoordName = "hive-coord"
	// RoleEnv marks a session started by hc-hive: coordinator or drone. The hooks act only on it.
	RoleEnv = paths.HCHiveRoleEnv
)

// Env is what every command runs with.
type Env struct {
	Cfg     *config.Config
	Machine paths.Machine
	// Shared are today's hive's machine paths and settings (HIVE_SHARED_DIR): gate, accounts and
	// its drones, whose names hc-hive drones must not take.
	Shared    paths.Machine
	SharedCfg *config.Config
	Front     paths.Front
	Core      *core.Client
	Getenv    func(string) string
	// Exe is the absolute path of hc-hive, written into the hooks of the settings files.
	Exe string
	Out io.Writer
	Err io.Writer
	Now func() time.Time

	// texts are slots whose text the coordinator's side sent along (an outpost has no plugins).
	texts map[string]string
	// sent are the settings of its engine it sent along; nil on its own side.
	sent    map[string]string
	plugins *plugin.Registry
}

// Load builds the environment from the process: HIVE_DIR defaults to ~/.hc-hive, not to today's
// ~/.herdr-hive, and the boundary blocks come from the shared directory.
func Load(getenv func(string) string, out, errw io.Writer) (*Env, error) {
	e, err := LoadReadOnly(getenv, out, errw)
	if err != nil {
		return nil, err
	}
	e.markDir()
	return e, nil
}

// LoadReadOnly is Load that writes nothing, not even the marker in HIVE_DIR: what a Tab runs with.
func LoadReadOnly(getenv func(string) string, out, errw io.Writer) (*Env, error) {
	lookup := func(k string) (string, bool) {
		v := getenv(k)
		if k == "HIVE_DIR" && v == "" {
			v = filepath.Join(getenv("HOME"), DirName)
		}
		return v, v != ""
	}
	cfg, err := config.LoadEnv(lookup)
	if err != nil {
		return nil, err
	}
	cfg.Warn = errw
	m := paths.NewMachine(cfg)
	shared := getenv("HIVE_SHARED_DIR")
	if shared == "" {
		shared = filepath.Join(cfg.Home, ".herdr-hive")
	}
	sharedRules := filepath.Join(shared, "rules")
	m.Rules = cfg.String("HIVE_RULES_DIR", sharedRules)
	sharedCfg, err := config.LoadEnv(func(k string) (string, bool) {
		if k == "HIVE_DIR" {
			return shared, true
		}
		return lookup(k)
	})
	if err != nil {
		return nil, err
	}
	sharedCfg.Warn = errw
	// The vocabulary describes the files next to it: blocks kept elsewhere do not get it.
	if filepath.Clean(m.Rules) == filepath.Clean(sharedRules) {
		cfg.Inherit(sharedCfg, "HIVE_RULES_KEYWORDS", "HIVE_RULES_FILE_PREFIXES", "HIVE_RULES_COMMON")
	}
	exe, err := os.Executable()
	if err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
	}
	return &Env{
		Cfg:       cfg,
		Machine:   m,
		Shared:    paths.NewMachine(sharedCfg),
		SharedCfg: sharedCfg,
		Front:     m.Front(""),
		Core:      &core.Client{Socket: core.Locate(getenv)},
		Getenv:    getenv,
		Exe:       exe,
		Out:       out,
		Err:       errw,
		Now:       time.Now,
	}, nil
}

// ExitError ends a command with a message and an exit code.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }

// Die is an ExitError with code 1.
func Die(format string, a ...any) error { return &ExitError{Code: 1, Msg: fmt.Sprintf(format, a...)} }

// newSessionID is a random UUID (version 4): Claude Code's --session-id wants one.
func newSessionID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// passEnv are the caller's variables every hc-hive terminal gets: a core started by systemd has
// the login environment, not the caller's, and only terminal.run's env reaches the program.
// CLAUDE_CONFIG_DIR is not among them: the coordinator takes the caller's, a drone its account's.
var passEnv = []string{"PATH", "HIVE_SHARED_DIR", "HIVE_RULES_DIR"}

// resumeTokenThreshold is Claude Code's CLAUDE_CODE_RESUME_TOKEN_THRESHOLD (default 100000): a
// session at least this long, resumed after 70 idle minutes, stops at a "Resume from summary"
// dialog that nobody answers after a reboot. Out of reach, a resume always continues the full
// session; the caller's own value wins.
const resumeTokenThreshold = "1000000000"

func (e *Env) termEnv(kv ...string) map[string]string {
	env := map[string]string{"HIVE_DIR": e.Machine.Dir, "HIVE_FRONT": e.Front.Label(), "CLAUDE_CODE_RESUME_TOKEN_THRESHOLD": resumeTokenThreshold}
	for _, k := range append(passEnv, "CLAUDE_CODE_RESUME_TOKEN_THRESHOLD") {
		if v := e.Getenv(k); v != "" {
			env[k] = v
		}
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" { // an empty CLAUDE_CONFIG_DIR is a config dir named "", not the default
			env[kv[i]] = kv[i+1]
		}
	}
	return env
}

func (e *Env) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}
