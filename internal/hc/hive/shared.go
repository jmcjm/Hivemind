package hive

import (
	"path/filepath"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/gate"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// ClassicDirName is the data directory of the classic hive under HOME.
const ClassicDirName = ".herdr-hive"

// What belongs to the machine rather than to one swarm (the gate, accounts.conf and the usage cache, the
// boundary blocks and the settings for them) lives in ~/.hc-hive, whatever HIVE_DIR says. It used to live
// in the classic hive's ~/.herdr-hive, which programs of the machine may still use, so until hc-hive install
// has taken that directory over (install.TakeOver):
//
//   - the gate is there as long as there is one, so everybody waits in one queue;
//   - a file of the owner's that ~/.hc-hive does not have is read there.
//
// HIVE_SHARED_DIR names one directory for all of it instead.

// machineDirs are the two: own is where the machine's files belong, old the classic hive's. They are the
// same when HIVE_SHARED_DIR names the place.
func machineDirs(getenv func(string) string) (own, old string) {
	if d := getenv("HIVE_SHARED_DIR"); d != "" {
		return d, d
	}
	return filepath.Join(getenv("HOME"), DirName), filepath.Join(getenv("HOME"), ClassicDirName)
}

// sharedPaths are the machine's paths, each in the directory that has it now.
func sharedPaths(cfg *config.Config, old string) paths.Machine {
	m := paths.NewMachine(cfg)
	if old == m.Dir {
		return m
	}
	m = gatePaths(m, old)
	if !exists(m.AccountsConf) && exists(filepath.Join(old, "accounts.conf")) {
		m.AccountsConf = filepath.Join(old, "accounts.conf")
		m.UsageCache, m.UsageLock = filepath.Join(old, "usage-cache.json"), filepath.Join(old, ".usage-lock")
	}
	if cfg.String("HIVE_RULES_DIR", "") == "" && !isDir(m.Rules) && isDir(filepath.Join(old, "rules")) {
		m.Rules = filepath.Join(old, "rules")
	}
	return m
}

// gatePaths is m with its gate where the machine's one is: in old while a gate is there.
func gatePaths(m paths.Machine, old string) paths.Machine {
	dir := m.Dir
	if gate.In(old) {
		dir = old
	}
	m.GateLog, m.GateQueue, m.GateLock = filepath.Join(dir, "gate.log"), filepath.Join(dir, "gate.queue"), filepath.Join(dir, ".gate-lock")
	return m
}
