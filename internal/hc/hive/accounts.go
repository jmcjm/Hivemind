package hive

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/hc/core"
)

// accountsEngine is today's hive's accounts machinery on the shared files: accounts.conf, the
// usage cache and its lock, and the directory /usage is measured in. Limits belong to a Claude
// account, not to a hive, so both hives read and refresh one cache.
func (e *Env) accountsEngine() *accounts.Engine {
	acc := accounts.New(e.SharedCfg, e.Shared, "", e.Err)
	acc.Prog = "hc-hive"
	return acc
}

// Accounts is the accounts command: the table, a measurement, or the pick.
func (e *Env) Accounts(c accounts.Command) error {
	err := e.accountsEngine().Run(e.Out, c)
	if err == nil {
		return nil
	}
	if _, print := accounts.ExitCode(err); print {
		return Die("%v", err)
	}
	return &ExitError{Code: 1} // said already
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
	if err := e.bypassAccepted(label, dir, cwdOr(o.Cwd)); err != nil {
		return "", "", Die("task: %v — nothing started", err)
	}
	return label, dir, nil
}

// bypassAccepted refuses an account on which Claude Code would stop at its question about the bypass
// permissions mode before a drone's first turn. The answer is a person's: hc-hive never gives it.
func (e *Env) bypassAccepted(label, dir, cwd string) error {
	if accounts.BypassAccepted(e.Machine.Home, dir, cwd) {
		return nil
	}
	settings := cmp.Or(dir, filepath.Join(e.Machine.Home, ".claude")) + "/settings.json"
	return fmt.Errorf("nobody has accepted Claude Code's bypass permissions mode, in which drones run, on account %s: run %s --dangerously-skip-permissions once in a terminal on the drone's machine and accept it, or put \"skipDangerousModePermissionPrompt\": true into %s there", label, claudeOn(dir), settings)
}

// claudeOn is what a person types to run claude on the account with this config dir.
func claudeOn(dir string) string {
	if dir == "" {
		return "claude"
	}
	return "CLAUDE_CONFIG_DIR=" + dir + " claude"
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

// offAccount is argv without the env -u CLAUDE_CONFIG_DIR that onAccount puts before the default
// account's claude.
func offAccount(argv []string) []string {
	if len(argv) > 3 && slices.Equal(argv[:3], []string{"env", "-u", "CLAUDE_CONFIG_DIR"}) {
		return argv[3:]
	}
	return argv
}

// runsClaude reports whether a command line is a Claude Code.
func runsClaude(argv []string) bool {
	argv = offAccount(argv)
	return len(argv) > 0 && filepath.Base(argv[0]) == "claude"
}

// claudeIn reports whether a Claude Code is t's program or its foreground. A resumed Claude Code
// is the foreground of the shell a kept terminal came back as, so the terminal's own argv does
// not tell.
func claudeIn(t core.Terminal) bool {
	return runsClaude(t.Argv) || t.Foreground != nil && runsClaude(t.Foreground.Argv)
}

// bareShell reports whether t is the bare shell a kept terminal falls back to when its program
// died alone or could not be resumed: the terminal's own process sits at the front, under the
// terminal's own command line. A terminal on its way back after a core start is none: it shows no
// foreground at first, and then, for as long as the shell's rc files take, the core's resume step
// (the shell under another command line) or whatever command the rc runs (another process).
// The core takes up to half a second to name the foreground; until then the process itself tells
// the plain shell from the resume step, for a terminal of this machine.
func bareShell(t core.Terminal) bool {
	fg := t.Foreground
	if agentIn(t) || t.PID == nil {
		return false
	}
	if fg == nil {
		return t.Live() && t.Local() && slices.Equal(procWords(*t.PID, "cmdline"), t.Argv)
	}
	return fg.PID == *t.PID && slices.Equal(fg.Argv, t.Argv)
}

// busyShell reports whether t is such a fallback shell with another program at its front. The
// foreground alone does not tell it from a terminal on its way back whose rc runs a command; the
// terminal's own process does: there it is the core's resume step, here the plain shell.
func busyShell(t core.Terminal) bool {
	fg := t.Foreground
	return !coordIn(t) && fg != nil && t.PID != nil && fg.PID != *t.PID && slices.Equal(procWords(*t.PID, "cmdline"), t.Argv)
}

// procWords are the NUL-ended words of /proc/<pid>/<file> (cmdline, environ), nil when unreadable.
func procWords(pid int, file string) []string {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), file))
	if err != nil || len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
}

// children are the command lines, quoted, of the jobs of shell pid that still run, but for this
// command's own. A job has a process group of its own in the shell's session; a helper the shell's
// rc started mostly has not (bash: the shell's group, a zpty worker: another session).
func children(pid *int) (out []string) {
	if pid == nil {
		return nil
	}
	session := func(p int) uintptr {
		s, _, _ := syscall.RawSyscall(syscall.SYS_GETSID, uintptr(p), 0, 0)
		return s
	}
	group, _ := syscall.Getpgid(*pid)
	procs, _ := filepath.Glob("/proc/[0-9]*")
	for _, p := range procs {
		c, _ := strconv.Atoi(filepath.Base(p))
		if _, ppid := procStat(c); ppid != *pid {
			continue
		}
		if g, err := syscall.Getpgid(c); err != nil || g == syscall.Getpgrp() || g == group || session(c) != session(*pid) {
			continue
		}
		if words := procWords(c, "cmdline"); words != nil { // nil: a zombie
			out = append(out, "'"+strings.Join(words, " ")+"'")
		}
	}
	return out
}

// ranOn is the config dir ("" the default account) of the coordinator s, whose terminal was t.
// A record from before ConfigDir tells only the default account; a named one is in the
// environment of the shell the terminal fell back to. False when neither says.
func ranOn(s *Session, t core.Terminal) (string, bool) {
	if s.ConfigDir != nil {
		return *s.ConfigDir, true
	}
	if len(offAccount(s.Argv)) != len(s.Argv) {
		return "", true
	}
	if t.PID != nil {
		for _, kv := range procWords(*t.PID, "environ") {
			if dir, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
				return dir, true
			}
		}
	}
	return "", false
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
	if filepath.Clean(e.Classic.Dir) == filepath.Clean(e.Machine.Dir) {
		return "", false
	}
	f, ok := e.Classic.DroneFront(name)
	if !ok {
		return "", false
	}
	return filepath.Join(e.Classic.Front(f).Drones, name), true
}
