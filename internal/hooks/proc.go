package hooks

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The process tree, read from /proc as `ps -o comm=,ppid=` read it.

// procStat returns the command name (comm, at most 15 bytes) and the parent PID of pid.
func procStat(pid int) (comm string, ppid int, ok bool) {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return "", 0, false
	}
	s := string(b)
	// pid (comm) state ppid ...: comm may hold spaces and parentheses, so it ends at the last ')'.
	open, end := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if open < 0 || end < open {
		return "", 0, false
	}
	rest := strings.Fields(s[end+1:])
	if len(rest) < 2 {
		return "", 0, false
	}
	ppid, err = strconv.Atoi(rest[1])
	if err != nil {
		return "", 0, false
	}
	return s[open+1 : end], ppid, true
}

func parentOf(pid int) int {
	_, pp, ok := procStat(pid)
	if !ok {
		return 0
	}
	return pp
}

func isShell(comm string) bool {
	comm = strings.TrimPrefix(filepath.Base(comm), "-")
	switch comm {
	case "sh", "bash", "dash", "zsh", "ksh", "fish":
		return true
	}
	return false
}

// hookOwner is the PID of the Claude Code process a hook runs for: the first ancestor that is not
// the shell the hook command runs in. HIVE_WAKE_FOR names it instead (tests). ok is false when
// none is found.
func (e *Env) hookOwner() (string, bool) {
	if v := e.env("HIVE_WAKE_FOR"); v != "" {
		return v, true
	}
	p := os.Getppid()
	for {
		comm, pp, ok := procStat(p)
		if !ok {
			return "", false
		}
		if !isShell(comm) {
			break
		}
		p = pp
		if p <= 1 {
			return "", false
		}
	}
	return strconv.Itoa(p), true
}
