package hive

import (
	"fmt"
	"path/filepath"

	"github.com/jmcjm/Hivemind/internal/accounts"
)

// accountsEngine is today's hive's accounts machinery on the shared files: accounts.conf, the
// usage cache and its lock, and the directory /usage is measured in. Limits belong to a Claude
// account, not to a hive, so both hives read and refresh one cache.
func (e *Env) accountsEngine() *accounts.Engine {
	return accounts.New(e.SharedCfg, e.Shared, "", e.Err)
}

// pickAccount resolves the account a new drone starts on and returns its label and config dir
// ("" for the default account, which runs with no CLAUDE_CONFIG_DIR at all). The rules are
// today's hive's: --account wins, then HIVE_ACCOUNT; with neither and an accounts.conf the drone
// lands on the account with room; a named account without room is refused unless forced.
func (e *Env) pickAccount(name string, o TaskOptions) (label, dir string, err error) {
	acc := e.accountsEngine()
	account := o.Account
	if account == "" {
		account = e.SharedCfg.String("HIVE_ACCOUNT", "")
	}
	picked := false
	if o.Account == "" && acc.Auto() {
		n, why, err := acc.Pick("", "")
		if err != nil {
			if _, print := accounts.ExitCode(err); print {
				fmt.Fprintf(e.Err, "hc-hive: %s\n", err)
			}
			return "", "", Die("task: no account for %s — nothing started", name)
		}
		account, picked = n, true
		fmt.Fprintf(e.Out, "task: account %s — %s\n", n, why)
	}
	label = accounts.Label(normalAccount(account))
	// A drone started on a full account takes its brief and then sits on the usage-limit screen
	// until the reset, looking alive. A broken accounts.conf says nothing about room.
	if !picked && !o.Force && acc.Exists() {
		if _, err := accounts.LoadConf(acc.Conf, acc.Example); err == nil {
			if err := acc.RefreshFor(false, accounts.EngineClaude); err != nil {
				fmt.Fprintln(e.Err, "hc-hive: accounts: checking on the measurements already stored")
			}
			if ok, why, err := acc.Room(label); err == nil && !ok {
				return "", "", Die("task: account %s has no room (%s) — nothing started. Pass --force to start it anyway", label, why)
			}
		}
	}
	dir, err = accounts.AccountDir(e.Machine.Home, normalAccount(account))
	if err != nil {
		return "", "", Die("task: %v — nothing started", err)
	}
	return label, dir, nil
}

// onAccount is the command line of a Claude Code on the account with this config dir. On the
// default account ("") it runs under env -u CLAUDE_CONFIG_DIR: a terminal gets the core's
// environment under its own, and a core started from a shell on another account (or a login
// environment that sets one) would carry that account into it. An empty value is no way out: it
// is a config dir named "".
func onAccount(argv []string, configDir string) []string {
	if configDir != "" {
		return argv
	}
	return append([]string{"env", "-u", "CLAUDE_CONFIG_DIR"}, argv...)
}

func normalAccount(a string) string {
	if accounts.IsDefault(a) {
		return ""
	}
	return a
}

// tuiDrone reports where today's hive has a drone of this name (its drone directory), so an
// hc-hive drone never shares a name with one: the shared gate log tells windows apart by name only.
func (e *Env) tuiDrone(name string) (string, bool) {
	if filepath.Clean(e.Shared.Dir) == filepath.Clean(e.Machine.Dir) {
		return "", false
	}
	f, ok := e.Shared.DroneFront(name)
	if !ok {
		return "", false
	}
	return filepath.Join(e.Shared.Front(f).Drones, name), true
}
